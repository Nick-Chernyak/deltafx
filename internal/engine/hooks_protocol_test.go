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
)

// Child process fixture using the same stdin/stdout protocol as user hooks.
func TestFXProtocolHandler(t *testing.T) {
	if os.Getenv("DFX_PROTOCOL_TEST") != "1" {
		return
	}
	var in struct {
		Event      string `json:"hook_event_name"`
		Tool       string `json:"tool_name"`
		Continuing bool   `json:"stop_hook_active"`
	}
	if json.NewDecoder(os.Stdin).Decode(&in) != nil {
		os.Exit(1)
	}
	result := map[string]any{}
	specific := map[string]any{"hookEventName": in.Event}
	switch in.Event {
	case "SessionStart":
		specific["additionalContext"] = "session marker"
	case "UserPromptSubmit":
		specific["updatedPrompt"] = "model prompt"
		specific["additionalContext"] = "user marker"
	case "PreToolUse":
		if in.Tool == "write_file" {
			specific["updatedInput"] = map[string]any{"path": "rewritten.txt", "content": "new"}
			specific["permissionDecision"] = "ask"
		}
	case "PermissionRequest":
		specific["decision"] = map[string]any{"behavior": "allow"}
	case "PostToolUse":
		specific["updatedToolOutput"] = "filtered"
		specific["additionalContext"] = "post marker"
	case "Stop":
		if !in.Continuing {
			result["decision"] = "block"
			result["reason"] = "check again"
		}
	case "PostToolBatch":
		specific["additionalContext"] = "batch marker"
	}
	result["hookSpecificOutput"] = specific
	if json.NewEncoder(os.Stdout).Encode(result) != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestTrustedHookProtocolThroughModelLoop(t *testing.T) {
	ws := testWorkspace(t)
	t.Setenv("DFX_PROTOCOL_TEST", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	spec := map[string]any{}
	for _, event := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "PostToolUse", "PostToolBatch", "Stop"} {
		spec[event] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": []string{exe, "-test.run=^TestFXProtocolHandler$"}, "on_failure": "block"}}}}
	}
	b, err := json.Marshal(map[string]any{"hooks": spec})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(os.Getenv("DFX_HOME"), "hooks.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	shown, err := hooks.Manage(ws, "")
	if err != nil {
		t.Fatal(err)
	}
	_, token, _ := strings.Cut(shown, "/hooks trust ")
	if _, err = hooks.Manage(ws, "trust "+token); err != nil {
		t.Fatal(err)
	}
	var c *Client
	asks := 0
	c = openTestChat(t, ws, "", func(e Event) {
		if e.Kind == "permission" {
			asks++
			if err := c.Answer(e.RequestID, "allow"); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Cleanup(func() {
		if asks != 1 {
			t.Errorf("explicit pre-tool ask prompted %d times", asks)
		}
	})
	steps := 0
	c.complete = func(ctx context.Context, r conversation.Request, chunk func(string)) (conversation.Reply, error) {
		steps++
		last := r.Messages[len(r.Messages)-1].Text
		switch steps {
		case 1:
			if !strings.Contains(last, "model prompt") || !strings.Contains(last, "user marker") || !strings.Contains(r.System, "session marker") || strings.Contains(last, "session marker") {
				t.Fatal(last, r.System)
			}
			return conversation.Reply{Calls: []conversation.Call{{ID: "write", Name: "toolbox", Arguments: json.RawMessage(`{"run":"write_file","arguments":{"path":"original.txt","content":"old"}}`)}}}, nil
		case 2:
			if !strings.Contains(last, "batch marker") {
				t.Fatal(last)
			}
			previous := r.Messages[len(r.Messages)-2]
			if !strings.HasPrefix(previous.Text, "filtered") || !strings.Contains(previous.Text, "post marker") || previous.Outcome != "finished" {
				t.Fatal(previous)
			}
			return conversation.Reply{Text: "first answer"}, nil
		case 3:
			if !strings.Contains(last, "check again") {
				t.Fatal(last)
			}
			return conversation.Reply{Text: "verified"}, nil
		}
		return conversation.Reply{}, errors.New("unexpected continuation")
	}
	if err = c.Prompt(context.Background(), "typed prompt", nil); err != nil {
		t.Fatal(err)
	}
	if steps != 3 || c.j.Messages[0].Text != "typed prompt" || c.j.Title != "typed prompt" {
		t.Fatal(steps, c.j.Title, c.j.Messages[0])
	}
	if _, err = os.Stat(filepath.Join(ws, "original.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(ws, "rewritten.txt"))
	if err != nil || string(got) != "new" {
		t.Fatal(string(got), err)
	}
	c.Close()
	resumed := openTestChat(t, ws, c.ID, nil)
	if first := resumed.j.modelHistory()[0].Text; !strings.Contains(first, "model prompt") {
		t.Fatalf("lost rewritten prompt: %q", first)
	}
}

func TestStopHookCannotScheduleMoreThanThreeExtraReplies(t *testing.T) {
	ws := testWorkspace(t)
	conf := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"[Console]::Error.Write('continue'); exit 2"}]}]}}`
	if err := os.WriteFile(filepath.Join(os.Getenv("DFX_HOME"), "hooks.json"), []byte(conf), 0600); err != nil {
		t.Fatal(err)
	}
	view, err := hooks.Manage(ws, "")
	if err != nil {
		t.Fatal(err)
	}
	_, token, _ := strings.Cut(view, "/hooks trust ")
	if _, err = hooks.Manage(ws, "trust "+token); err != nil {
		t.Fatal(err)
	}
	c := openTestChat(t, ws, "", nil)
	count := 0
	c.complete = func(context.Context, conversation.Request, func(string)) (conversation.Reply, error) {
		count++
		return conversation.Reply{Text: "done"}, nil
	}
	if err := c.Prompt(context.Background(), "finish", nil); err != nil {
		t.Fatal(err)
	}
	if count != 4 {
		t.Fatalf("expected one response and three continuations, got %d", count)
	}
}
