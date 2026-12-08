package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
	"deltafx/internal/hooks"
	"deltafx/internal/riskreview"
)

func autoChat(t *testing.T, emit func(Event)) *Client {
	t.Helper()
	workspace := testWorkspace(t)
	c, err := Open(t.Context(), "codex", workspace, "", emit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestAlwaysRunsToolsWithoutSideRequestsAndKeepsUndo(t *testing.T) {
	var c *Client
	prompts := 0
	c = autoChat(t, func(e Event) {
		if e.Kind == "permission" {
			prompts++
			if err := c.Answer(e.RequestID, "allow"); err != nil {
				t.Fatal(err)
			}
		}
	})
	c.j.Mode = "always"
	c.review = func(context.Context, riskreview.Input) (riskreview.Result, error) {
		t.Fatal("always mode called the reviewer")
		return riskreview.Result{}, nil
	}
	ctx := t.Context()
	call := conversation.Call{ID: "command", Name: "shell", Arguments: json.RawMessage(`{"command":"Write-Output 'dfx-always-ok'"}`)}
	out, err := c.performTool(ctx, call, map[string]bool{"shell": true}, nil)
	if err != nil || !strings.Contains(out.text, "dfx-always-ok") || out.review != nil {
		t.Fatal(out, err)
	}
	call = conversation.Call{ID: "write", Name: "write_file", Arguments: json.RawMessage(`{"path":"AGENTS.md","content":"Test instructions."}`)}
	out, err = c.performTool(ctx, call, map[string]bool{"write_file": true}, nil)
	if err != nil || out.review != nil || len(c.j.Changes) != 1 {
		t.Fatal(out, c.j.Changes, err)
	}
	if _, err := c.Undo(ctx, c.j.Changes[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(c.j.Workspace, "AGENTS.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("undo did not remove the file", err)
	}
	call = conversation.Call{ID: "mcp", Name: "mcp__test__tickets", Arguments: json.RawMessage(`{}`)}
	if err := c.approveTool(ctx, call, hooks.Proceed, true, &callAdmission{}); err != nil || prompts != 0 {
		t.Fatal("unexpected permission prompt", prompts, err)
	}
	if err := c.approveTool(ctx, call, hooks.Ask, true, &callAdmission{}); err != nil || prompts != 1 {
		t.Fatal("explicit hook ask", prompts, err)
	}
}

func TestAutoAdmissionEvidenceAndUndo(t *testing.T) {
	c := autoChat(t, func(e Event) {
		if e.Kind == "permission" {
			t.Fatal("unexpected human decision")
		}
	})
	ctx := c.startReviewTurn(t.Context(), "Update the docs")
	known := map[string]bool{"write_file": true}
	var inspected int
	c.review = func(_ context.Context, input riskreview.Input) (riskreview.Result, error) {
		inspected++
		if input.UserRequest != "Update the docs" || !strings.Contains(input.FileEvidence, "old instructions") || strings.Contains(input.FileEvidence, "unchanged context") || !strings.Contains(input.FileEvidence, "AGENTS.md") {
			t.Fatalf("incorrect file evidence %#v", input)
		}
		return riskreview.Result{Decision: "clear", Risk: "low", Rationale: "specific doc change"}, nil
	}
	action := func(id, path, content string) (toolOutput, error) {
		args, _ := json.Marshal(map[string]string{"path": path, "content": content})
		return c.performTool(ctx, conversation.Call{ID: id, Name: "write_file", Arguments: args}, known, nil)
	}
	if out, err := action("a", filepath.Join("src", "docs.txt"), "text"); err != nil || out.review == nil || out.review.Status != "direct" {
		t.Fatal(out.review, err)
	}
	if inspected != 0 || len(c.j.Changes) != 1 {
		t.Fatal("ordinary edits require only the undo journal")
	}
	sensitive := filepath.Join(c.j.Workspace, "AGENTS.md")
	if err := os.WriteFile(sensitive, []byte("unchanged context\nold instructions\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := action("b", "AGENTS.md", "unchanged context\nnew instructions\n"); err != nil || out.review == nil || out.review.Status != "clear" {
		t.Fatal(out.review, err)
	}
	if inspected != 1 || len(c.j.Changes) != 2 {
		t.Fatal("sensitive change missing review or undo")
	}
	c.review = func(context.Context, riskreview.Input) (riskreview.Result, error) {
		if err := os.WriteFile(sensitive, []byte("concurrent change"), 0600); err != nil {
			t.Fatal(err)
		}
		return riskreview.Result{Decision: "clear"}, nil
	}
	if _, err := action("c", "AGENTS.md", "later text"); err == nil || !strings.Contains(err.Error(), "changed after admission") {
		t.Fatal("review must bind file preimage", err)
	}
	if b, err := os.ReadFile(sensitive); err != nil || string(b) != "concurrent change" {
		t.Fatal(string(b), err)
	}
	c.review = func(context.Context, riskreview.Input) (riskreview.Result, error) {
		t.Fatal("credential data entered reviewer")
		return riskreview.Result{}, nil
	}
	if out, err := action("d", ".env", "some value"); err == nil || out.review == nil || out.review.Status != "held" {
		t.Fatal(out.review, err)
	}
	if _, err := os.Stat(filepath.Join(c.j.Workspace, ".env")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestAutoAdmissionTurnHoldsAndOutageBudget(t *testing.T) {
	c := autoChat(t, nil)
	ctx := c.startReviewTurn(t.Context(), "Check the action")
	call := conversation.Call{ID: "first", Name: "shell", Arguments: json.RawMessage(`{"command":"Get-Date"}`)}
	ask := func(ctx context.Context) (string, error) {
		a := &callAdmission{}
		err := c.approveTool(ctx, call, hooks.Proceed, false, a)
		if a.review == nil {
			t.Fatal("missing audit")
		}
		return a.review.Status, err
	}
	attempts := 0
	c.review = func(context.Context, riskreview.Input) (riskreview.Result, error) {
		attempts++
		return riskreview.Result{Decision: "caution", Risk: "high", Rationale: "risk evidence"}, nil
	}
	if status, err := ask(ctx); status != "held" || err == nil {
		t.Fatal(status, err)
	}
	call.ID = "different-id"
	if status, err := ask(ctx); status != "cached" || err == nil || attempts != 1 {
		t.Fatal(status, err, attempts)
	}
	call.Arguments = json.RawMessage(`{"command":"Get-Location"}`)
	c.review = func(context.Context, riskreview.Input) (riskreview.Result, error) {
		attempts++
		return riskreview.Result{}, riskreview.ErrIncomplete
	}
	if status, err := ask(ctx); status != "held" || err == nil || attempts != 2 {
		t.Fatal(status, err, attempts)
	}
	if status, err := ask(ctx); status != "cached" || err == nil || attempts != 2 {
		t.Fatal(status, err, attempts)
	}
	fresh := c.startReviewTurn(t.Context(), "New turn")
	attempts = 0
	c.review = func(context.Context, riskreview.Input) (riskreview.Result, error) {
		attempts++
		return riskreview.Result{}, errors.New("offline")
	}
	for i := 0; i <= maxTurnUnavailableReviews; i++ {
		if status, err := ask(fresh); status != "unavailable" || err == nil {
			t.Fatal(i, status, err)
		}
	}
	if attempts != maxTurnUnavailableReviews {
		t.Fatal("unavailable attempts", attempts)
	}
	c.review = func(context.Context, riskreview.Input) (riskreview.Result, error) {
		return riskreview.Result{Decision: "clear"}, nil
	}
	if status, err := ask(c.startReviewTurn(t.Context(), "Retry after recovery")); status != "clear" || err != nil {
		t.Fatal(status, err)
	}
}

func TestAutoApprovalHookBoundaryAndInteractiveFallback(t *testing.T) {
	var c *Client
	var prompts int
	c = autoChat(t, func(e Event) {
		if e.Kind == "permission" {
			prompts++
			if err := c.Answer(e.RequestID, "allow"); err != nil {
				t.Fatal(err)
			}
		}
	})
	ctx := c.startReviewTurn(t.Context(), "read directory information")
	call := conversation.Call{ID: "shell", Name: "shell", Arguments: json.RawMessage(`{"command":"Get-Location"}`)}
	var sends int
	c.review = func(context.Context, riskreview.Input) (riskreview.Result, error) {
		sends++
		return riskreview.Result{}, errors.New("offline")
	}
	a := &callAdmission{}
	if err := c.approveTool(ctx, call, hooks.Ask, false, a); err != nil || prompts != 1 || sends != 0 {
		t.Fatal("explicit ask", prompts, sends, err)
	}
	if err := c.approveTool(ctx, call, hooks.Proceed, false, a); err != nil || prompts != 2 || sends != 1 || a.review.Status != "manual" {
		t.Fatal("outage fallback", prompts, sends, a.review, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	c.review = func(context.Context, riskreview.Input) (riskreview.Result, error) {
		cancel()
		return riskreview.Result{}, context.Canceled
	}
	if err := c.approveTool(cancelled, call, hooks.Proceed, false, a); !errors.Is(err, context.Canceled) || a.review.Status != "held" || prompts != 2 {
		t.Fatal("cancellation", a.review, err, prompts)
	}
}

func TestAutoToolboxMCPAndWorkerEvidence(t *testing.T) {
	c := autoChat(t, nil)
	ctx := c.startReviewTurn(t.Context(), "List my project tickets")
	known := map[string]bool{"toolbox": true, "mcp__test__tickets": true}
	tools := []conversation.Tool{{Name: "mcp__test__tickets", Description: "test ticket lookup", InputSchema: json.RawMessage(`{"type":"object"}`)}}
	c.review = func(_ context.Context, in riskreview.Input) (riskreview.Result, error) {
		if in.Call.ID != "wrapped" || in.Call.Name != "mcp__test__tickets" || !strings.Contains(string(in.Schema), "test ticket lookup") {
			t.Fatalf("review evidence %+v", in)
		}
		return riskreview.Result{Decision: "caution", Rationale: "fixture hold"}, nil
	}
	out, err := c.performTool(ctx, conversation.Call{ID: "wrapped", Name: "toolbox", Arguments: json.RawMessage(`{"run":"mcp__test__tickets","arguments":{}}`)}, known, tools)
	if err == nil || out.review == nil || out.review.Status != "held" {
		t.Fatal(out.review, err)
	}
	child := &Client{owner: c}
	inherited := child.reviewTurn(child.startReviewTurn(ctx, "untrusted worker task"))
	if inherited.user != "List my project tickets" || inherited.worker != "untrusted worker task" || len(inherited.holds) != 0 {
		t.Fatalf("worker review origin or cache: %+v", inherited)
	}
}
