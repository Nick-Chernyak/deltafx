package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"
)

func TestWorkerProviderKeepsItsOwnConversationAndParentPermissions(t *testing.T) {
	t.Setenv("DFX_CLAUDE_NATIVE", "0")
	ws := testWorkspace(t)
	parent := openTestChat(t, ws, "", nil)
	parent.j.Model, parent.j.Effort = "parent-model", "high"
	dir := filepath.Join(ws, ".fx", "agents", "analyst")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile.json"), []byte(`{"description":"Review work","provider":"claude"}`), 0600); err != nil {
		t.Fatal(err)
	}
	requests := make(chan conversation.Request, 2)
	respond := func(_ context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
		requests <- req
		return conversation.Reply{Text: "completed fixture"}, nil
	}
	parent.complete = respond
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := parent.sendWorker(ctx, "launch", workerRequest{Agent: "one", Message: "only this assignment", Profile: "analyst"}); err != nil {
		t.Fatal(err)
	}
	if err := parent.waitChildren(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	receive := func() conversation.Request {
		t.Helper()
		select {
		case req := <-requests:
			return req
		default:
			t.Fatal("worker completed without a model request")
			return conversation.Request{}
		}
	}
	first := receive()
	if first.Provider != "claude" || first.Model != "" || first.Effort != "" || len(first.Messages) != 1 || first.Messages[0].Text != "only this assignment" {
		t.Fatal("foreign provider inherited the parent model, effort or transcript")
	}
	workerID := parent.j.Children["one"]
	parent.Close()
	t.Setenv("DFX_CLAUDE_NATIVE", "")
	parent = openTestChat(t, ws, parent.ID, nil)
	parent.complete = respond
	if _, err := parent.sendWorker(ctx, "switch", workerRequest{Agent: "one", Message: "continue", Provider: "codex"}); err == nil {
		t.Fatal("an existing worker changed provider")
	}
	if _, err := parent.messageAgent(ctx, "next", "one", "continue"); err != nil {
		t.Fatal(err)
	}
	if err := parent.waitChildren(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	second := receive()
	if second.Provider != "claude" || len(second.Messages) != 3 || second.Messages[0].Text != "only this assignment" {
		t.Fatal("worker resumed on the wrong backend or lost its own prior turn")
	}
	child, err := Open(ctx, "claude", ws, workerID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	if child.workerAccess() != "ask" {
		t.Fatal("cross-provider worker did not inherit its parent's grant")
	}
	if _, err := parent.Configure(ctx, "mode", "always"); err != nil {
		t.Fatal(err)
	}
	if child.workerAccess() != "always" {
		t.Fatal("cross-provider worker did not inherit always allow")
	}
	if _, err := parent.Configure(ctx, "mode", "read-only"); err != nil {
		t.Fatal(err)
	}
	if child.workerAccess() != "read-only" {
		t.Fatal("cross-provider worker retained revoked access")
	}
	if text, err := parent.WorkerSummary("one"); err != nil || !strings.Contains(text, "claude") {
		t.Fatal(text, err)
	}
}

func TestClaudeWorkerGetsFreshNativeSession(t *testing.T) {
	t.Setenv("DFX_CLAUDE_NATIVE", "")
	parent := openTestChat(t, testWorkspace(t), "", nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	started := make(chan string, 1)
	parent.nativeRun = func(_ context.Context, options providers.NativeOptions, _ <-chan providers.NativeInput, _ func(providers.NativeEvent) error) error {
		started <- options.SessionID
		return errors.New("fixture stopped")
	}
	if _, err := parent.sendWorker(ctx, "launch", workerRequest{Agent: "native", Message: "inspect", Provider: "claude"}); err != nil {
		t.Fatal(err)
	}
	if err := parent.waitChildren(ctx, "native"); err != nil {
		t.Fatal(err)
	}
	j, err := readJournal(parent.j.Children["native"])
	if err != nil || j.Native == nil || j.Native.SessionID == "" || j.Provider != "claude" {
		t.Fatal("unbound native worker", err)
	}
	select {
	case id := <-started:
		if id != j.Native.SessionID {
			t.Fatal("native transport used another session")
		}
	default:
		t.Fatal("worker bypassed the native runner")
	}
}

func TestClaudeForkAndWorkerFollowSavedRuntime(t *testing.T) {
	for _, tt := range []struct {
		name, launch, reopen string
		native               bool
	}{
		{"default", "", "0", true},
		{"legacy", "0", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ws := testWorkspace(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			open := func(id string) *Client {
				t.Helper()
				c, err := Open(ctx, "claude", ws, id, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(c.Close)
				if (c.j.Native != nil) != tt.native {
					t.Fatalf("unexpected runtime for chat %s after launch with %q", c.ID, os.Getenv("DFX_CLAUDE_NATIVE"))
				}
				return c
			}
			t.Setenv("DFX_CLAUDE_NATIVE", tt.launch)
			parent := open("")
			parent.Close()
			t.Setenv("DFX_CLAUDE_NATIVE", tt.reopen)
			parent = open(parent.ID)
			fork, err := parent.Fork()
			if err != nil {
				t.Fatal(err)
			}
			branch := open(fork.ID)
			parent.complete = func(context.Context, conversation.Request, func(string)) (conversation.Reply, error) {
				return conversation.Reply{Text: "done"}, nil
			}
			parent.nativeRun = func(context.Context, providers.NativeOptions, <-chan providers.NativeInput, func(providers.NativeEvent) error) error {
				return errors.New("fixture stopped")
			}
			if _, err := parent.messageAgent(ctx, "launch", "child", "fixture"); err != nil {
				t.Fatal(err)
			}
			if err := parent.waitChildren(ctx, "child"); err != nil {
				t.Fatal(err)
			}
			child := open(parent.j.Children["child"])
			if tt.native && (child.j.Native.SessionID == parent.j.Native.SessionID || branch.j.Native.SessionID == parent.j.Native.SessionID) {
				t.Fatal("child or fork reused the parent's Claude Code session")
			}
		})
	}
}
