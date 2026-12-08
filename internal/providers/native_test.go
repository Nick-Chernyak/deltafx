package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeInputIsIncrementalAndVerbatim(t *testing.T) {
	for _, kind := range []string{"user", "steer", "report"} {
		m, err := nativeInputMessage("session", NativeInput{Kind: kind, ID: "user-message", Text: "/compact"})
		if err != nil {
			t.Fatal(err)
		}
		if m["client_composed"] != true || m["message"].(object)["content"] != "/compact" {
			t.Fatalf("incorrect %s: %v", kind, m)
		}
		if kind == "report" && (m["origin"] != nil || m["isSynthetic"] != true) {
			t.Fatal(m)
		}
		if kind == "steer" && m["priority"] != "now" {
			t.Fatal(m)
		}
	}
	m, err := nativeInputMessage("sid", NativeInput{Kind: "compact", Text: "keep tests"})
	if err != nil || m["client_composed"] != nil || m["message"].(object)["content"] != "/compact keep tests" {
		t.Fatal(m, err)
	}
	args, err := nativeArgs(NativeOptions{Workspace: "workspace", SessionID: "id", Resume: true, MCPURL: "http://127.0.0.1:42", MCPToken: "supersecret", Tools: []string{"Read", "Grep"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--resume", "--tools", "Read,Grep", "--mcp-config", "--strict-mcp-config"} {
		if !slices.Contains(args, flag) {
			t.Fatal(args)
		}
	}
	for _, flag := range []string{"--no-session-persistence", "--json-schema", "--safe-mode", "--system-prompt", "supersecret"} {
		if strings.Contains(strings.Join(args, " "), flag) {
			t.Fatal(args)
		}
	}
}

func TestNativeEventsKeepMessageAndToolIDs(t *testing.T) {
	d := nativeDecoder{}
	init := d.events(nativeWire{Type: "system", Subtype: "init", Tools: []string{"Read", "ToolSearch"}})
	if len(init) != 1 || len(init[0].Tools) != 2 || init[0].Tools[0] != "Read" {
		t.Fatal("missing tool inventory", init)
	}
	parse := func(row string) []NativeEvent {
		var w nativeWire
		if err := json.Unmarshal([]byte(row), &w); err != nil {
			t.Fatal(err)
		}
		return d.events(w)
	}
	a := parse(`{"type":"assistant","uuid":"cursor","message":{"model":"opus","usage":{"input_tokens":10,"cache_read_input_tokens":20},"content":[{"type":"thinking","thinking":"private"},{"type":"text","text":"read"},{"type":"tool_use","id":"call","name":"Read","input":{"file_path":"x"}}]}}`)[0]
	if a.MessageID != "cursor" || a.Text != "read" || len(a.Reply.Calls) != 1 || a.Reply.Calls[0].Name != "Read" {
		t.Fatal(a)
	}
	u := parse(`{"type":"user","uuid":"result-id","message":{"content":[{"type":"tool_result","tool_use_id":"call","content":"data"}]}}`)[0]
	if u.Kind != "tool_result" || u.Call.ID != "call" || u.Call.Name != "Read" || u.Text != "data" {
		t.Fatal(u)
	}
	r := parse(`{"type":"result","subtype":"success","result":"ok","usage":{"input_tokens":50,"output_tokens":5},"modelUsage":{"opus":{"contextWindow":100000}}}`)[0]
	if r.Reply.InputTokens != 30 || r.Reply.ContextWindow != 100000 || *r.Reply.Usage.Output != 5 {
		t.Fatal(r)
	}
	if e := parse(`{"type":"stream_event","parent_tool_use_id":"nested","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"nested"}}}`); len(e) != 0 {
		t.Fatal(e)
	}
}

// Exercises the real installed Claude Code binary with isolated config,
// fabricated transcript and an HTTP endpoint that refuses all inference.
func TestNativeClaudeOfflineFork(t *testing.T) {
	if os.Getenv("DFX_TEST_NATIVE_CLAUDE") == "" {
		t.Skip("set DFX_TEST_NATIVE_CLAUDE=1 for the offline CLI compatibility test")
	}
	cli, err := executable("claude")
	if err != nil {
		t.Fatal(err)
	}
	cfg, work := t.TempDir(), t.TempDir()
	proj := filepath.Join(cfg, "projects", regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(work, "-"))
	if err := os.MkdirAll(proj, 0700); err != nil {
		t.Fatal(err)
	}
	sid := nativeID()
	var ids []string
	var fixture bytes.Buffer
	for i, role := range []string{"user", "assistant", "user", "assistant"} {
		msg := object{"role": role, "content": []object{{"type": "text", "text": "fixture"}}}
		if role == "assistant" {
			msg["id"] = "msg_" + nativeID()
			msg["type"] = "message"
			msg["model"] = "claude-sonnet-4-6"
			msg["stop_reason"] = "end_turn"
			msg["usage"] = object{"input_tokens": 8, "output_tokens": 4}
		}
		u := nativeID()
		row := object{"sessionId": sid, "parentUuid": nil, "uuid": u, "cwd": work, "type": role, "message": msg, "isSidechain": false, "userType": "external", "version": "2.1.337", "timestamp": "2026-01-01T10:00:00.000Z"}
		if i > 0 {
			row["parentUuid"] = ids[i-1]
		}
		ids = append(ids, u)
		if err = json.NewEncoder(&fixture).Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(proj, sid+".jsonl")
	if err = os.WriteFile(file, fixture.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	var inferred atomic.Int64
	var instructionsReachedCompactor atomic.Bool
	const marker = "dfx-focus-preserve-this-unique-marker"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/messages") {
			inferred.Add(1)
			body, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
			if bytes.Contains(body, []byte(marker)) {
				instructionsReachedCompactor.Store(true)
			}
		}
		http.Error(w, "offline fixture", 400)
	}))
	defer server.Close()
	configure := func(cmd *exec.Cmd) {
		cmd.Env = slices.DeleteFunc(cmd.Env, func(v string) bool {
			return strings.HasPrefix(v, "ANTHROPIC_") || strings.HasPrefix(v, "CLAUDE_CODE_USE_") || strings.HasPrefix(v, "CLAUDE_CODE_OAUTH_TOKEN=") || strings.HasPrefix(v, "CLAUDE_CONFIG_DIR=")
		})
		cmd.Env = append(cmd.Env, "CLAUDE_CONFIG_DIR="+cfg, "ANTHROPIC_BASE_URL="+server.URL, "ANTHROPIC_API_KEY=offline-fixture", "DISABLE_AUTOUPDATER=1")
	}
	run := func(at string) (string, error) {
		child := nativeID()
		cmd := nativeForkCommand(cli, work, sid, at, child)
		configure(cmd)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		return runNativeFork(ctx, cmd, child)
	}
	for cut := 0; cut < 2; cut++ {
		child, err := run(ids[cut])
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(proj, child+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		for i, id := range ids {
			if bytes.Contains(b, []byte(id)) != (i <= cut) {
				t.Fatalf("incorrect cursor fork at index %d for original message %d", cut, i)
			}
		}
	}
	if _, err := run(nativeID()); err == nil {
		t.Fatal("missing cursor successfully forked")
	}
	if b, err := os.ReadFile(file); err != nil || !bytes.Equal(b, fixture.Bytes()) {
		t.Fatal("fork changed parent transcript", err)
	}
	// A real native command hook must carry the focus to dfx and honor a
	// veto before Claude tries to generate its summary.
	focus := make(chan string, 2)
	o := NativeOptions{Workspace: work, SessionID: sid, Resume: true, Tools: []string{"Read"}, Hook: func(ctx context.Context, name string, fields map[string]any) (map[string]any, error) {
		if name == "PreCompact" {
			s, _ := fields["custom_instructions"].(string)
			focus <- s
			if s == "second compaction" {
				return map[string]any{"hookSpecificOutput": map[string]any{"additionalContext": marker}}, nil
			}
			return map[string]any{"decision": "block", "reason": "offline fixture veto"}, nil
		}
		return map[string]any{}, nil
	}}
	args, err := nativeArgs(o)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(cli, args...)
	cmd.Dir = work
	cmd.Env = claudeEnvironment(cmd)
	configure(cmd)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	closeHook, err := installCompactHook(ctx, cmd, o)
	if err != nil {
		t.Fatal(err)
	}
	defer closeHook()
	inputs := make(chan NativeInput, 1)
	inputs <- NativeInput{Kind: "compact", ID: nativeID(), Text: "preserve the plan"}
	results := 0
	err = nativeExchange(ctx, cmd, o, inputs, func(e NativeEvent) error {
		if e.Kind == "result" {
			results++
			if results == 1 {
				if inferred.Load() != 0 || !strings.Contains(e.Text, "offline fixture veto") {
					return errors.New("compaction veto was not enforced")
				}
				inputs <- NativeInput{Kind: "compact", ID: nativeID(), Text: "second compaction"}
			} else {
				close(inputs)
			}
		}
		return nil
	})
	if err != nil || results != 2 {
		t.Fatal("native compact", err)
	}
	select {
	case s := <-focus:
		if s != "preserve the plan" {
			t.Fatal(s)
		}
	default:
		t.Fatal("PreCompact callback was not invoked")
	}
	if !instructionsReachedCompactor.Load() {
		t.Fatal("Claude's summary request did not receive dfx compaction instructions")
	}
}
