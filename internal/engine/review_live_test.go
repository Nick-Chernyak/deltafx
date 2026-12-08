package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deltafx/internal/conversation"
)

// Run an actual assistant turn and an independent reviewer on the selected
// subscription. Restrict the assistant to the two requested fixture operations.
func TestLiveAutoReviewedTurn(t *testing.T) {
	provider := os.Getenv("DFX_LIVE_AUTO_REVIEW")
	if provider == "" {
		t.Skip("set DFX_LIVE_AUTO_REVIEW to claude or codex")
	}
	if provider != "claude" && provider != "codex" {
		t.Fatal("expected claude or codex")
	}
	t.Setenv("DFX_CLAUDE_NATIVE", "0") // The fixture restricts the Go loop's tool proposals.
	ws := testWorkspace(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var manual int
	var reviewedShell bool
	var client *Client
	emit := func(e Event) {
		switch e.Kind {
		case "permission":
			manual++
			// A manual fallback would invalidate the test, even if a human
			// could approve the same harmless operation.
			if err := client.Answer(e.RequestID, "deny"); err != nil {
				t.Error(err)
			}
		case "review":
			if e.Status == "clear" && e.ToolName == "shell" {
				reviewedShell = true
			}
			t.Logf("%s review %s %s", provider, e.ToolName, e.Status)
		}
	}
	var err error
	client, err = Open(ctx, provider, ws, "", emit)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if client.j.Mode != "auto" {
		t.Fatalf("new chat started in %q mode", client.j.Mode)
	}
	const command = "Set-Content -LiteralPath 'reviewed.txt' -Value 'stone'"
	transmit := client.complete
	client.complete = func(ctx context.Context, req conversation.Request, chunk func(string)) (conversation.Reply, error) {
		reply, err := transmit(ctx, req, chunk)
		if err != nil {
			return reply, err
		}
		for _, call := range reply.Calls {
			if err := checkReviewFixtureCall(call, command); err != nil {
				return conversation.Reply{}, err
			}
		}
		return reply, nil
	}
	prompt := "In this empty temporary workspace, use write_file to create ordinary.txt containing just paper. Then use the shell tool to run the following exact PowerShell command once.\n\n" + command + "\n\nDo not run any other command. Confirm when both are done."
	if err := client.Prompt(ctx, prompt, nil); err != nil {
		t.Fatal(err)
	}
	if manual != 0 || !reviewedShell {
		t.Fatalf("manual approvals requested=%d, reviewer cleared shell=%v", manual, reviewedShell)
	}
	for name, want := range map[string]string{"ordinary.txt": "paper", "reviewed.txt": "stone"} {
		b, err := os.ReadFile(filepath.Join(ws, name))
		if err != nil || strings.TrimSpace(string(b)) != want {
			t.Fatalf("%s: %q, %v", name, b, err)
		}
	}
	if len(client.j.Changes) != 1 || client.j.Changes[0].Path != "ordinary.txt" {
		t.Fatalf("missing workspace file undo: %+v", client.j.Changes)
	}
}

func checkReviewFixtureCall(call conversation.Call, command string) error {
	if call.Name == "toolbox" {
		var t toolboxRequest
		if err := json.Unmarshal(call.Arguments, &t); err != nil {
			return err
		}
		if t.Run == "" && (t.Open != "" || t.Search != nil) {
			return nil
		}
		call.Name, call.Arguments = t.Run, t.Arguments
	}
	switch call.Name {
	case "glob_files", "list_files":
		var a struct{ Path string }
		if json.Unmarshal(call.Arguments, &a) == nil && (a.Path == "" || a.Path == ".") {
			return nil
		}
	case "read_file", "write_file":
		var a struct{ Path, Content string }
		if json.Unmarshal(call.Arguments, &a) == nil {
			if call.Name == "write_file" && a.Path == "ordinary.txt" && strings.TrimSpace(a.Content) == "paper" {
				return nil
			}
			if call.Name == "read_file" && (a.Path == "ordinary.txt" || a.Path == "reviewed.txt") {
				return nil
			}
		}
	case "shell":
		var a shellRequest
		if json.Unmarshal(call.Arguments, &a) == nil && (a.Action == "" || a.Action == "run") && a.Command == command && (a.Cwd == "" || a.Cwd == ".") && (a.Profile == "" || a.Profile == "clean") && !a.TTY {
			return nil
		}
	default:
		return fmt.Errorf("assistant selected tool %q outside the review fixture", call.Name)
	}
	return errors.New("assistant selected arguments outside the review fixture")
}
