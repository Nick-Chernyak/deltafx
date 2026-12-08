package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"deltafx/internal/riskreview"
)

// Exercise the installed Claude Code and dfx's actual MCP write tool. The
// model responses come from loopback and all three data roots are disposable.
func TestNativeClaudeOfflineAutoMemory(t *testing.T) {
	if os.Getenv("DFX_TEST_NATIVE_CLAUDE") == "" {
		t.Skip("set DFX_TEST_NATIVE_CLAUDE=1 for the offline CLI compatibility test")
	}
	work, cfg := testWorkspace(t), t.TempDir()
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "dfx-memory-fixture")
	t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	t.Setenv("CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL", "1")
	t.Setenv("DISABLE_AUTOUPDATER", "1")
	t.Setenv("CLAUDE_CODE_DISABLE_AUTO_MEMORY", "0")
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		t.Setenv(name, "http://127.0.0.1:1")
	}
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const first = "Attempt to record the offline fixture note."
	const reload = "Inspect the freshly loaded fixture context."
	const seed, fresh, rejected = "PRIVATE_INDEX_SEED_A3", "PRIVATE_INDEX_RELOAD_B9", "UNPERSISTED_MEMORY_WRITE"
	memoryDir := filepath.Join(cfg, "projects", "dfx-memory-fixture", "memory")
	if err := os.MkdirAll(memoryDir, 0700); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(memoryDir, "MEMORY.md")
	note := filepath.Join(memoryDir, "fixture-note.md")
	if err := os.WriteFile(index, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}
	var seen struct {
		sync.Mutex
		initial, reloaded     bool
		nativeError, dfxError string
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
		if err != nil {
			http.Error(w, "cannot read fixture request", 400)
			return
		}
		var req struct {
			Model    string
			Stream   bool
			Messages []struct{ Content json.RawMessage }
		}
		if err := json.Unmarshal(body, &req); err != nil || len(req.Messages) == 0 {
			http.Error(w, "bad fixture request", 400)
			return
		}
		last := req.Messages[len(req.Messages)-1].Content
		tool, id := "", ""
		seen.Lock()
		switch {
		case bytes.Contains(last, []byte(first)):
			seen.initial = bytes.Contains(body, []byte(seed))
			tool, id = "Write", "toolu_memory_native"
		case bytes.Contains(last, []byte(reload)):
			seen.reloaded = bytes.Contains(body, []byte(fresh)) && !bytes.Contains(body, []byte(seed)) && !bytes.Contains(body, []byte(rejected))
		default:
			var blocks []struct {
				Type    string
				ID      string `json:"tool_use_id"`
				IsError bool   `json:"is_error"`
				Content json.RawMessage
			}
			_ = json.Unmarshal(last, &blocks)
			for _, b := range blocks {
				if b.Type != "tool_result" {
					continue
				}
				switch b.ID {
				case "toolu_memory_native":
					if b.IsError {
						seen.nativeError = string(b.Content)
					}
					tool, id = "mcp__dfx__write_file", "toolu_memory_dfx"
				case "toolu_memory_dfx":
					if b.IsError {
						seen.dfxError = string(b.Content)
					}
				}
			}
		}
		seen.Unlock()
		msg := map[string]any{"id": "msg_" + nativeUUID(), "type": "message", "role": "assistant", "model": req.Model, "usage": map[string]int{"input_tokens": 32, "output_tokens": 5}}
		block := map[string]any{"type": "text", "text": ""}
		delta := map[string]any{"type": "text_delta", "text": "Fixture verified."}
		stop := "end_turn"
		finalBlock := map[string]any{"type": "text", "text": "Fixture verified."}
		if tool != "" {
			key := "path"
			if tool == "Write" {
				key = "file_path"
			}
			args := map[string]string{key: note, "content": rejected}
			raw, _ := json.Marshal(args)
			block = map[string]any{"type": "tool_use", "id": id, "name": tool, "input": map[string]any{}}
			delta = map[string]any{"type": "input_json_delta", "partial_json": string(raw)}
			finalBlock = map[string]any{"type": "tool_use", "id": id, "name": tool, "input": args}
			stop = "tool_use"
		}
		if !req.Stream {
			msg["content"], msg["stop_reason"] = []any{finalBlock}, stop
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(msg)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		msg["content"] = []any{}
		event := func(kind string, obj map[string]any) {
			obj["type"] = kind
			line, _ := json.Marshal(obj)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, line)
		}
		event("message_start", map[string]any{"message": msg})
		event("content_block_start", map[string]any{"index": 0, "content_block": block})
		event("content_block_delta", map[string]any{"index": 0, "delta": delta})
		event("content_block_stop", map[string]any{"index": 0})
		event("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop}, "usage": map[string]int{"output_tokens": 5}})
		event("message_stop", map[string]any{})
	}))
	defer server.Close()
	settings, _ := json.Marshal(map[string]any{"autoMemoryEnabled": true, "claudeMdExcludes": []string{"**/CLAUDE.md", "**/AGENTS.md", "**/CLAUDE.local.md"}, "env": map[string]string{"ANTHROPIC_BASE_URL": server.URL, "ANTHROPIC_API_KEY": "offline-fixture"}})
	if err := os.WriteFile(filepath.Join(cfg, "settings.json"), settings, 0600); err != nil {
		t.Fatal(err)
	}
	run := func(prompt string) {
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		c, err := Open(ctx, "claude", work, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.j.Model = "claude-sonnet-4-6"
		// A workspace-boundary rejection should precede model-based review.
		c.review = func(context.Context, riskreview.Input) (riskreview.Result, error) {
			return riskreview.Result{}, fmt.Errorf("unexpected reviewer call for an outside-workspace write")
		}
		if err := c.Prompt(ctx, prompt, nil); err != nil {
			t.Fatal(err)
		}
	}
	run(first)
	if b, err := os.ReadFile(index); err != nil || string(b) != seed {
		t.Fatal("the native index changed", err)
	}
	if _, err := os.Stat(note); !os.IsNotExist(err) {
		t.Fatal("out-of-workspace note was created", err)
	}
	// Change only the seed on disk. A fresh chat has no prior transcript from
	// which to recover this value, so its presence proves an actual reload.
	if err := os.WriteFile(index, []byte(fresh), 0600); err != nil {
		t.Fatal(err)
	}
	run(reload)
	seen.Lock()
	defer seen.Unlock()
	if !seen.initial || !seen.reloaded || !strings.Contains(seen.nativeError, "No such tool available: Write") || !strings.Contains(seen.dfxError, "workspace-relative") {
		t.Fatalf("memory before=%t after=%t native=%s dfx=%s", seen.initial, seen.reloaded, seen.nativeError, seen.dfxError)
	}
	t.Log("Both native processes loaded the current index from disk. Claude disabled Write and dfx required a workspace-relative path.")
}
