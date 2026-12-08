package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestNativeMCPAdmissionAndRecovery(t *testing.T) {
	dir := testWorkspace(t)
	var c *Client
	approvals := 0
	c = openTestChat(t, dir, "", func(e Event) {
		if e.Kind == "permission" {
			approvals++
			if err := c.Answer(e.RequestID, "allow"); err != nil {
				t.Error(err)
			}
		}
	})
	s, err := startNativeTools(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	for _, name := range []string{"toolbox", "read_file", "edit_file", "write_file", "glob_files", "grep_files", "run_command", "skill_search", "web_search"} {
		if slices.Contains(s.names, name) {
			t.Errorf("unexpected alias %s exposed to Claude", name)
		}
	}
	const args = `{"action":"run","command":"Add-Content -LiteralPath file.txt -Value first"}`
	post := func(body, token string) (int, string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
		req.Header.Set("Authorization", "Bearer "+token)
		type response struct {
			code int
			text string
			err  error
		}
		result := make(chan response, 1)
		go func() {
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				result <- response{err: err}
				return
			}
			defer res.Body.Close()
			data, err := io.ReadAll(res.Body)
			result <- response{res.StatusCode, string(data), err}
		}()
		for {
			select {
			case call := <-s.calls:
				if err := s.execute(ctx, call, nil); err != nil {
					t.Fatal(err)
				}
			case r := <-result:
				if r.err != nil {
					t.Fatal(r.err)
				}
				return r.code, r.text
			}
		}
	}
	request := func(id, args string) string {
		return `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"shell","_meta":{"claudecode/toolUseId":"` + id + `"},"arguments":` + args + `}}`
	}
	if code, _ := post(request("one", args), "wrong"); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated call: %d", code)
	}
	if code, data := post(request("", args), s.token); code != 200 || !strings.Contains(data, "valid tool-use ID") {
		t.Fatalf("call missing correlation: %d %s", code, data)
	}
	for _, invalid := range []string{
		strings.Replace(request("unknown", args), `"name":"shell"`, `"name":"toolbox"`, 1),
		strings.Replace(request("unknown", args), `"name":"shell"`, `"name":"write_file"`, 1),
		strings.Replace(request("unknown", args), `"name":"shell"`, `"name":"edit_file"`, 1),
		`{"jsonrpc":"2.0","id":9,"method":"resources/read","params":{"uri":"file:///workspace"}}`,
	} {
		if _, data := post(invalid, s.token); !strings.Contains(data, `"error"`) && !strings.Contains(data, `"isError":true`) {
			t.Fatalf("unexpected success for unsupported MCP operation: %s", data)
		}
	}
	if n := len(c.j.Messages); n != 0 {
		t.Fatalf("unauthenticated or uncorrelated call reached the journal: %d", n)
	}
	s.plan = true
	if _, data := post(request("plan", args), s.token); !strings.Contains(data, "plan mode") {
		t.Fatal(data)
	}
	s.plan = false
	if _, data := post(request("one", args), s.token); strings.Contains(data, `"isError":true`) || !strings.Contains(data, `"result"`) {
		t.Fatal(data)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "file.txt")); err != nil || strings.TrimSpace(string(got)) != "first" || approvals != 1 {
		t.Fatalf("shell result: %q, approvals %d: %v", got, approvals, err)
	}
	s.close()
	c.Close()
	c = openTestChat(t, dir, c.ID, nil)
	s, err = startNativeTools(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	const reordered = `{ "command": "Add-Content -LiteralPath file.txt -Value first", "action": "run" }`
	if _, data := post(request("one", reordered), s.token); strings.Contains(data, `"isError":true`) || !strings.Contains(data, `"result"`) {
		t.Fatalf("duplicate call failed: %s", data)
	}
	if _, data := post(request("one", `{"action":"run","command":"Get-Date"}`), s.token); !strings.Contains(data, "different operation") {
		t.Fatalf("mismatched duplicate: %s", data)
	}
	if err := c.add(conversation.Message{Role: "assistant", Calls: []conversation.Call{{ID: "uncertain", Name: "shell", Arguments: json.RawMessage(args)}}}); err != nil {
		t.Fatal(err)
	}
	if _, data := post(request("uncertain", args), s.token); !strings.Contains(data, "unknown outcome") {
		t.Fatalf("pending write replay: %s", data)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "file.txt")); err != nil || strings.TrimSpace(string(got)) != "first" || len(c.j.Messages) != 5 {
		t.Fatalf("retried shell or duplicated journal records: %q, %d messages, %v", got, len(c.j.Messages), err)
	}
}

func TestNativeToolCallScopedRules(t *testing.T) {
	dir := testWorkspace(t)
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nested", "AGENTS.md"), []byte("Keep the nested rule."), 0600); err != nil {
		t.Fatal(err)
	}
	c := openTestChat(t, dir, "", nil)
	s, err := startNativeTools(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	call := conversation.Call{ID: "nested", Name: "shell", Arguments: json.RawMessage(`{"action":"run","cwd":"nested","command":"Set-Content file x"}`)}
	req := nativeToolRequest{call: call, ctx: t.Context(), result: make(chan *sdk.CallToolResult, 1)}
	if err := s.execute(t.Context(), req, nil); err != nil {
		t.Fatal(err)
	}
	result := <-req.result
	if !strings.Contains(result.Content[0].(*sdk.TextContent).Text, "Keep the nested rule.") || c.j.Messages[1].Outcome != "deferred" {
		t.Fatalf("scoped rules were lost from the native tool response: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(dir, "nested", "file")); !os.IsNotExist(err) {
		t.Fatal("effect applied before Claude received scoped rules")
	}
}

func TestNativeWriteReadsScopedInstructionsBeforeChangingAFile(t *testing.T) {
	dir := testWorkspace(t)
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	nested := filepath.Join(dir, "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "AGENTS.md"), []byte("Use the nested project convention."), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Open(t.Context(), "claude", dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	p := &nativeRuntime{tools: &nativeTools{}}
	c.native = p
	// This fixture invokes the synchronous callbacks without a CLI process.
	defer func() { c.native = nil }()
	state := &nativeTurnState{}
	input := map[string]any{"file_path": filepath.Join(nested, "file.txt"), "content": "hello"}
	calling := map[string]any{"tool_name": "Write", "tool_use_id": "scoped-write", "tool_input": input}
	out, err := c.nativeHook(t.Context(), p, state, "PreToolUse", calling)
	if err != nil {
		t.Fatal(err)
	}
	reply, _ := json.Marshal(out)
	if !strings.Contains(string(reply), "Use the nested project convention.") || !strings.Contains(string(reply), "deny") {
		t.Fatalf("Claude did not receive the scoped rule before its write: %s", reply)
	}
	call := conversation.Call{ID: "scoped-write", Name: "Write"}
	err = c.recordNativeEvent(t.Context(), state, providers.NativeEvent{Kind: "tool_result", Call: call, IsError: true}, false)
	if err != nil || len(c.j.Messages) != 1 || len(c.j.Messages[0].ScopedRules) != 1 {
		t.Fatalf("scoped rule delivery was not journaled: %v", err)
	}
}
