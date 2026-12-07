package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"deltafx/internal/conversation"
	"deltafx/internal/hooks"
)

func TestHookRecordHelper(t *testing.T) {
	target := os.Getenv("DFX_TEST_RECORD_HOOKS")
	if target == "" {
		return
	}
	var input struct {
		Event      string `json:"hook_event_name"`
		Session    string `json:"session_id"`
		Workspace  string `json:"cwd"`
		Transcript string `json:"transcript_path"`
	}
	if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil || input.Session == "" || input.Workspace == "" || input.Transcript == "" {
		t.Fatalf("invalid input: %+v, %v", input, err)
	}
	f, err := os.OpenFile(target, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(input.Event + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestHookLifecycleSequence(t *testing.T) {
	ws := testWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte("Keep changes focused."), 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "events.log")
	t.Setenv("DFX_TEST_RECORD_HOOKS", out)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	expected := []string{"SessionStart", "UserPromptSubmit", "InstructionsLoaded", "PreModelRequest", "PostModelRequest", "PreToolUse", "PermissionRequest", "Notification", "PostToolUse", "PostToolBatch", "PreModelRequest", "PostModelRequest", "Stop", "SessionEnd"}
	spec := map[string]any{}
	for _, event := range expected {
		spec[event] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": []string{exe, "-test.run=^TestHookRecordHelper$"}, "on_failure": "block"}}}}
	}
	data, err := json.Marshal(map[string]any{"hooks": spec})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(os.Getenv("DFX_HOME"), "hooks.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	review, err := hooks.Manage(ws, "")
	if err != nil {
		t.Fatal(err)
	}
	_, token, _ := strings.Cut(review, "/hooks trust ")
	if _, err = hooks.Manage(ws, "trust "+token); err != nil {
		t.Fatal(err)
	}
	var c *Client
	c = openTestChat(t, ws, "", func(e Event) {
		if e.Kind == "permission" {
			if err := c.Answer(e.RequestID, "allow"); err != nil {
				t.Error(err)
			}
		}
	})
	c.complete = func(ctx context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
		if len(r.Messages) == 1 {
			return conversation.Reply{Calls: []conversation.Call{{ID: "write", Name: "write_file", Arguments: []byte(`{"path":"sample","content":"done"}`)}}}, nil
		}
		return conversation.Reply{Text: "Done"}, nil
	}
	if err = c.Prompt(context.Background(), "write a sample", nil); err != nil {
		t.Fatal(err)
	}
	c.Close()
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(b)); !slices.Equal(got, expected) {
		t.Fatalf("events %q; expected %q", got, expected)
	}
}

func TestHookBlocksToolboxBeforeApprovalAndSkipsWorkers(t *testing.T) {
	ws := testWorkspace(t)
	if err := os.Mkdir(filepath.Join(ws, ".fx"), 0700); err != nil {
		t.Fatal(err)
	}
	config := `{"hooks":{"PreToolUse":[{"matcher":"write_file","hooks":[{"type":"command","command":"[Console]::Error.Write('file guard'); exit 2"}]}],"UserPromptSubmit":[{"hooks":[{"type":"command","command":"[IO.File]::AppendAllText((Join-Path $PWD 'hooks.log'),'parent')"}]}]}}`
	if err := os.WriteFile(filepath.Join(ws, ".fx", "hooks.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	review, err := hooks.Manage(ws, "")
	if err != nil {
		t.Fatal(err)
	}
	_, token, _ := strings.Cut(review, "/hooks trust ")
	if _, err = hooks.Manage(ws, "trust "+token); err != nil {
		t.Fatal(err)
	}
	asked := false
	c := openTestChat(t, ws, "", func(e Event) {
		if e.Kind == "permission" {
			asked = true
		}
	})
	c.complete = func(ctx context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
		if len(r.Messages) == 1 {
			return conversation.Reply{Calls: []conversation.Call{{ID: "write", Name: "toolbox", Arguments: []byte(`{"run":"write_file","arguments":{"path":"forbidden","content":"bad"}}`)}}}, nil
		}
		m := r.Messages[len(r.Messages)-1]
		if !strings.Contains(m.Text, "file guard") || m.Outcome != "failed" {
			return conversation.Reply{}, errors.New("guard missing from tool result")
		}
		return conversation.Reply{Text: "Changed nothing"}, nil
	}
	if err := c.Prompt(context.Background(), "test", nil); err != nil {
		t.Fatal(err)
	}
	if asked {
		t.Fatal("a denied tool reached the approval dialog")
	}
	if _, err := os.Stat(filepath.Join(ws, "forbidden")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("tool wrote")
	}
	for _, mutate := range []func(){func() { c.j.Mode = "read-only" }, func() { c.j.Mode = "ask"; c.j.ParentID = makeID() }} {
		mutate()
		if err := c.runHook(context.Background(), "UserPromptSubmit", nil); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(ws, "hooks.log"))
	if err != nil || string(b) != "parent" {
		t.Fatalf("unexpected hook runs: %q, %v", b, err)
	}
}

func TestDeleteParentRemovesOwnedWorkersAndKeepsForks(t *testing.T) {
	ws := testWorkspace(t)
	c := openTestChat(t, ws, "", nil)
	fork, err := c.Fork()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, name := range []string{"attached", "alreadyclosed"} {
		j := journal{Version: 1, Summary: Summary{ID: makeID(), Workspace: ws, Provider: "codex", ParentID: c.ID, Title: name}, AgentName: name, Mode: "read-only"}
		if err := saveJournal(&j); err != nil {
			t.Fatal(err)
		}
		if name == "attached" {
			if err = c.childRefs(name, j.ID); err != nil {
				t.Fatal(err)
			}
		}
		ids = append(ids, j.ID)
	}
	c.Close()
	busy := openTestChat(t, ws, ids[0], nil)
	if err := DeleteSession(c.ID, ws); err == nil {
		t.Fatal("deleted an open worker")
	}
	for _, id := range append(ids, c.ID) {
		if _, err := readJournal(id); err != nil {
			t.Fatal("partial deletion", err)
		}
	}
	busy.Close()
	if err := DeleteSession(c.ID, ws); err != nil {
		t.Fatal(err)
	}
	for _, id := range append(ids, c.ID) {
		if _, err := readJournal(id); !errors.Is(err, ErrSessionMissing) {
			t.Fatalf("left journal %s: %v", id, err)
		}
	}
	if _, err := readJournal(fork.ID); err != nil {
		t.Fatal("unrelated fork deleted", err)
	}
}
