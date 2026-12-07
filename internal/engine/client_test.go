package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An ACP peer in a real subprocess. It provides deterministic streaming and
// permission round-trips without contacting either subscription.
func TestPeer(t *testing.T) {
	if os.Getenv("NOOK_ENGINE_TEST_PEER") != "1" {
		return
	}
	writer := json.NewEncoder(os.Stdout)
	scanner := bufio.NewScanner(os.Stdin)
	var turnID json.RawMessage
	for scanner.Scan() {
		var m packet
		if err := json.Unmarshal(scanner.Bytes(), &m); err != nil {
			os.Exit(2)
		}
		switch m.Method {
		case "session/prompt":
			var p struct {
				Prompt []struct{ Type, Data, MimeType string }
			}
			if json.Unmarshal(m.Params, &p) != nil || len(p.Prompt) != 3 || p.Prompt[1].Data != "AQ==" || p.Prompt[2].MimeType != "image/png" {
				os.Exit(3)
			}
			turnID = m.ID
			fmt.Fprintln(os.Stdout, `{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"hello"}}}}`)
			fmt.Fprintln(os.Stdout, `{"jsonrpc":"2.0","id":"p1","method":"session/request_permission","params":{"toolCall":{"title":"Read","rawInput":{"path":"a.go"}},"options":[{"optionId":"allow_once","name":"Allow once","kind":"allow_once"}]}}`)
		case "":
			if !strings.Contains(string(m.Result), `"optionId":"allow_once"`) {
				continue
			}
			_ = writer.Encode(map[string]any{"jsonrpc": "2.0", "id": turnID, "result": map[string]string{"stopReason": "end_turn"}})
		case "session/cancel":
			_ = writer.Encode(map[string]any{"jsonrpc": "2.0", "id": turnID, "result": map[string]string{"stopReason": "cancelled"}})
		}
	}
	os.Exit(0)
}

func TestStreamingImagesApprovalAndCancel(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestPeer$")
	cmd.Env = append(os.Environ(), "NOOK_ENGINE_TEST_PEER=1")
	events := make(chan Event, 8)
	c, err := start(cmd, func(e Event) { events <- e })
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.ID = "test-chat"
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for _, mode := range []string{"allow", "cancel", "context", "allow"} {
		turn, stop := context.WithCancel(ctx)
		result := make(chan error, 1)
		go func() { result <- c.Prompt(turn, "compare", []Image{{"AQ==", "image/png"}, {"Ag==", "image/png"}}) }()
		if e := nextEvent(t, events); e.Kind != "text" || e.MessageID != "m1" || e.Text != "hello" {
			t.Fatalf("stream: %+v", e)
		}
		request := nextEvent(t, events)
		if request.Kind != "permission" || !strings.Contains(request.Text, "a.go") {
			t.Fatalf("permission: %+v", request)
		}
		if err = c.Answer(request.RequestID, "invented"); err == nil {
			t.Fatal("unexpected permission accepted")
		}
		switch mode {
		case "cancel":
			err = c.Cancel()
		case "context":
			stop()
			err = nil
		default:
			err = c.Answer(request.RequestID, request.Options[0].ID)
		}
		if err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-result:
			if mode != "allow" && err != context.Canceled || mode == "allow" && err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("turn did not finish")
		}
		stop()
		if err = c.Answer(request.RequestID, "allow_once"); err == nil {
			t.Fatal("stale permission accepted")
		}
	}
}

func nextEvent(t *testing.T, events chan Event) Event {
	t.Helper()
	select {
	case e := <-events:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for FX")
	}
	return Event{}
}

// Opt in to probing the installed FX Windows fork without a model request.
func TestInstalledHandshakeAndLoad(t *testing.T) {
	exe := os.Getenv("NOOK_TEST_FX")
	if exe == "" {
		t.Skip("set NOOK_TEST_FX to a local FX Windows executable")
	}
	root, workspace := t.TempDir(), t.TempDir()
	t.Setenv("FX_HOME", root)
	const settings = `{"providers":{"claude-code":{"protocol":"openai-chat-completions","base_url":"http://127.0.0.1:1/v1","auth":{"type":"bearer","env":"FX_LAB_CLAUDE_BRIDGE_KEY"},"model_defaults":{"context_window":200000,"max_output_tokens":16384,"supports_tool_use":true,"supports_vision":true},"model_metadata":{"claude-code":{}}}},"models":{"claude-code":"claude-code"}}`
	if err := os.WriteFile(filepath.Join(root, "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			c, err := Open(ctx, exe, provider, workspace, "", nil)
			if provider == "codex" && err != nil && strings.Contains(err.Error(), "fx login codex") {
				t.Log("isolated FX profile requires a Codex login")
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			// Until the first model turn an empty session exists only in this process.
			err = c.call(ctx, "session/load", map[string]any{"cwd": workspace, "sessionId": c.ID, "mcpServers": []any{}}, nil)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
