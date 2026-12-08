package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deltafx/internal/conversation"
	"deltafx/internal/mods"
)

func workerWriteCall(path string) conversation.Call {
	raw, _ := json.Marshal(map[string]string{"path": path, "content": "worker content"})
	return conversation.Call{ID: "same-call-id", Name: "write_file", Arguments: raw}
}

func writingProvider(_ context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
	last := r.Messages[len(r.Messages)-1]
	if last.Role == "user" {
		return conversation.Reply{Calls: []conversation.Call{workerWriteCall(last.Text)}}, nil
	}
	return conversation.Reply{Text: last.Text}, nil
}

func TestWorkerEditsUseScopedParentApprovalAndOwnUndo(t *testing.T) {
	ws := testWorkspace(t)
	requests := make(chan Event, 8)
	c := openTestChat(t, ws, "", func(e Event) {
		if e.Kind == "permission" {
			requests <- e
		}
	})
	c.complete = writingProvider
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	for _, name := range []string{"allow", "deny"} {
		if _, err := c.messageAgent(ctx, "launch-"+name, name, name+".txt"); err != nil {
			t.Fatal(err)
		}
	}
	received := map[string]Event{}
	for len(received) < 2 {
		select {
		case e := <-requests:
			name, _, ok := strings.Cut(e.RequestID, "/")
			if !ok {
				t.Fatalf("missing worker scope: %#v", e)
			}
			received[name] = e
			if !strings.Contains(e.Text, name+".txt") {
				t.Fatalf("incorrect approval details %s", e.Text)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := c.Answer(received["deny"].RequestID, "deny"); err != nil {
		t.Fatal(err)
	}
	if err := c.Answer(received["allow"].RequestID, "allow"); err != nil {
		t.Fatal(err)
	}
	if err := c.waitChildren(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Answer(received["allow"].RequestID, "allow"); err == nil {
		t.Fatal("replayed permission")
	}
	if _, err := os.Stat(filepath.Join(ws, "deny.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("denied write: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(ws, "allow.txt")); err != nil || string(b) != "worker content" {
		t.Fatalf("approved write: %q, %v", b, err)
	}
	if p, err := c.PreviewUndo(ctx); err != nil || p.ID != "" {
		t.Fatal("parent adopted child undo", p, err)
	}
	child := openTestChat(t, ws, c.j.Children["allow"], func(e Event) {
		if e.Kind == "permission" {
			requests <- e
		}
	})
	preview, err := child.PreviewUndo(ctx)
	if err != nil || preview.ID == "" {
		t.Fatal("missing worker undo", preview, err)
	}
	if _, err = child.Undo(ctx, preview.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(ws, "allow.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("worker undo failed", err)
	}
	// Change the parent mode from another attached chat while this worker awaits review.
	call := workerWriteCall("revoked.txt")
	done := make(chan error, 1)
	go func() { _, err := child.performTool(ctx, call, map[string]bool{"write_file": true}, nil); done <- err }()
	var req Event
	select {
	case req = <-requests:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err = c.Configure(ctx, "mode", "read-only"); err != nil {
		t.Fatal(err)
	}
	if err = child.Answer(req.RequestID, "allow"); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("stale worker approval: %v", err)
	}
	if _, err = os.Stat(filepath.Join(ws, "revoked.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("revoked write", err)
	}
	child.Close()
	resumed := openTestChat(t, ws, c.j.Children["allow"], nil)
	if resumed.workerAccess() != "read-only" {
		t.Fatal("parent mode lost after resume")
	}
}

func TestWorkerProfileIsCapturedAndEnforcedAfterResume(t *testing.T) {
	ws := testWorkspace(t)
	dir := filepath.Join(ws, ".fx", "agents", "reader")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const marker = "profile prompt marker"
	if err := os.WriteFile(filepath.Join(dir, "prompt.md"), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile.json"), []byte(`{"description":"read-only profile","tools":["read_file"],"effort":"low","permission_mode":"yolo","mcp_servers":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := loadWorkerProfile(ws, "reader")
	if err != nil {
		t.Fatal(err)
	}
	if p.allows("write_file") || !p.allows("read_file") || p.allowsServer("remote") {
		t.Fatal("invalid allowlist", p)
	}
	names, err := WorkerProfiles(ws)
	if err != nil || !strings.Contains(names, "reader · project") {
		t.Fatal(names, err)
	}
	c := openTestChat(t, ws, "", nil)
	c.complete = func(_ context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
		if !strings.Contains(r.System, "reader (from this repository): read-only profile") || strings.Contains(r.System, marker) {
			t.Fatal("the first parent request should show the profile description only", r.System)
		}
		for _, tool := range r.Tools {
			if tool.Name == "subagent" && strings.Contains(tool.Description, "idle worker") && strings.Contains(tool.Description, "short status") {
				return conversation.Reply{Text: "ready"}, nil
			}
		}
		t.Fatal("missing delegation tool and lifecycle guidance")
		return conversation.Reply{}, nil
	}
	if err := c.Prompt(t.Context(), "What profiles are available?", nil); err != nil {
		t.Fatal(err)
	}
	c.complete = func(_ context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
		if !strings.Contains(r.System, marker) || !strings.Contains(r.System, "one assignment") || r.Effort != "low" || strings.Contains(r.System, "Agent profiles for new subagents") {
			return conversation.Reply{}, errors.New("profile prompt/settings missing")
		}
		for _, tool := range r.Tools {
			if tool.Name != "read_file" {
				return conversation.Reply{}, errors.New("unexpected tool " + tool.Name)
			}
		}
		return conversation.Reply{Text: "applied profile"}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if _, err = c.sendWorker(ctx, "assignment", workerRequest{Agent: "one", Profile: "reader", Message: "inspect", Instructions: "one assignment"}); err != nil {
		t.Fatal(err)
	}
	if err = c.waitChildren(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	if report, err := c.WorkerSummary("one"); err != nil || !strings.Contains(report, "applied profile") {
		t.Fatal(report, err)
	}
	c.complete = func(_ context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
		if !strings.Contains(r.System, "one: idle, last work done. For: one assignment") {
			t.Fatal("missing existing worker", r.System)
		}
		return conversation.Reply{Text: "ready"}, nil
	}
	if err := c.Prompt(t.Context(), "Continue", nil); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(dir, "profile.json")); err != nil {
		t.Fatal(err)
	}
	child := openTestChat(t, ws, c.j.Children["one"], nil)
	if p := child.j.WorkerProfile; p == nil || p.allows("write_file") || p.Source != "project" || p.Text != marker {
		t.Fatal("lost worker profile", p)
	}
	known := map[string]bool{"write_file": true, "toolbox": true}
	for _, call := range []conversation.Call{workerWriteCall("hidden.txt"), {Name: "toolbox", Arguments: []byte(`{"run":"write_file","arguments":{"path":"hidden.txt","content":"bad"}}`)}} {
		if _, err = child.performTool(ctx, call, known, nil); err == nil || !strings.Contains(err.Error(), "unavailable") {
			t.Fatal("profile bypass", err)
		}
	}
}

func TestEnabledModProvidesWorkerProfile(t *testing.T) {
	ws := testWorkspace(t)
	t.Cleanup(mods.Close)
	src := t.TempDir()
	dir := filepath.Join(src, "agents", "audit")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "mod.json"), []byte(`{"name":"fixtures","version":"1.0.0"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile.json"), []byte(`{"description":"Mod audit","tools":["read_file"],"mcp_servers":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := mods.Run(context.Background(), ws, []string{"add", "--yes", src}, nil); err != nil {
		t.Fatal(err)
	}
	p, err := loadWorkerProfile(ws, "audit")
	if err != nil || p.Source != "mod fixtures" || !p.allows("read_file") || p.allows("write_file") || p.allowsServer("private") {
		t.Fatal(p, err)
	}
	if _, err = mods.Run(context.Background(), ws, []string{"disable", "fixtures"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = loadWorkerProfile(ws, "audit"); err == nil {
		t.Fatal("disabled mod still provides profile")
	}
}

func TestWorkerMessagesArriveAsToolOutput(t *testing.T) {
	ws := testWorkspace(t)
	c := openTestChat(t, ws, "", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	launch := workerCall("message", "worker", "inspect")
	if err := c.add(conversation.Message{Role: "tool", CallID: launch.ID, Name: "subagent", Text: "started"}); err != nil {
		t.Fatal(err)
	}
	c.complete = func(_ context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
		last := r.Messages[len(r.Messages)-1]
		if last.Role == "user" {
			return conversation.Reply{Calls: []conversation.Call{workerCall("message", "parent", "interim finding")}}, nil
		}
		return conversation.Reply{Text: "final finding"}, nil
	}
	if _, err := c.runSubagent(ctx, launch, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.waitChildren(ctx, "worker"); err != nil {
		t.Fatal(err)
	}
	if delivered, err := c.collectReports(ctx); !delivered || err != nil {
		t.Fatal(delivered, err)
	}
	msg := c.j.Messages[len(c.j.Messages)-1]
	if msg.Role != "tool" || !strings.Contains(msg.Text, "interim finding") || !strings.Contains(msg.Text, "final finding") {
		t.Fatal(msg)
	}
	id := c.ID
	c.Close()
	resumed := openTestChat(t, ws, id, nil)
	if delivered, err := resumed.collectReports(ctx); delivered || err != nil {
		t.Fatal("duplicate mail", err)
	}
}

func TestLiveSubagentEditsProject(t *testing.T) {
	provider := os.Getenv("DFX_LIVE_WORKER_WRITE")
	if provider == "" {
		t.Skip("set DFX_LIVE_WORKER_WRITE for a subscription turn")
	}
	t.Setenv("DFX_CLAUDE_NATIVE", "0") // The fixture expects the Go edit_file tool.
	ws := testWorkspace(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	target := filepath.Join(ws, "demo.txt")
	if err := os.WriteFile(target, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	requests := make(chan Event, 10)
	c, err := Open(ctx, provider, ws, "", func(e Event) {
		if e.Kind == "permission" {
			requests <- e
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.Configure(ctx, "mode", "ask"); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			select {
			case e := <-requests:
				answer := "deny"
				_, raw, ok := strings.Cut(e.Text, "\nedit_file ")
				var a struct{ Path string }
				if strings.HasPrefix(e.RequestID, "edit/") && ok && json.Unmarshal([]byte(raw), &a) == nil && a.Path == "demo.txt" {
					answer = "allow"
				}
				_ = c.Answer(e.RequestID, answer)
			case <-ctx.Done():
				return
			}
		}
	}()
	if err = c.Prompt(ctx, "Use the subagent tool to delegate the following assignment to a worker named edit. Have that worker read demo.txt and use edit_file with path demo.txt to replace before with after. Let the worker make the only edit, then summarize its report.", nil); err != nil {
		t.Fatal(err)
	}
	report, err := c.WorkerSummary("edit")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(target)
	if err != nil || string(b) != "after" {
		t.Fatalf("got %q (%v), worker %s", b, err, report)
	}
	child, err := readJournal(c.j.Children["edit"])
	if err != nil || len(child.Changes) != 1 || child.AgentStatus != "done" {
		t.Fatalf("worker edit missing (%v), report %s", err, report)
	}
}
