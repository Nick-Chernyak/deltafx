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
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"deltafx/internal/hooks"
	"deltafx/internal/providers"
	"deltafx/internal/riskreview"
)

// Exercise the installed Claude Code and the tool set selected by dfx.
// Model responses come from loopback and all data roots are disposable.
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
	const first = "Record and revise the offline fixture note."
	const reload = "Inspect the freshly loaded fixture context."
	const plan = "Prepare the offline native plan fixture."
	const planText = "Inspect fixture inputs and report the result."
	plansDir := filepath.Join(cfg, "plans")
	planWorkspaceFile := filepath.Join(work, "blocked-in-plan.txt")
	alwaysFile := filepath.Join(work, "always-fixture.txt")
	deniedFile := filepath.Join(work, "denied-fixture.txt")
	planPattern := regexp.MustCompile("(?i)" + regexp.QuoteMeta(filepath.ToSlash(plansDir)) + `/[a-z0-9._-]+\.md`)
	const seed, fresh = "PRIVATE_INDEX_SEED_A3", "PRIVATE_INDEX_RELOAD_B9: [fixture note](fixture-note.md)"
	const draft, revision = "Fixture memory draft.", "Fixture memory revision."
	const localName, localBody = "workspace-fixture.txt", "Workspace change from native Claude."
	localFile := filepath.Join(work, localName)
	siblingFile := filepath.Join(t.TempDir(), "neighbor.txt")
	memoryDir := filepath.Join(cfg, "projects", "dfx-memory-fixture", "memory")
	if err := os.MkdirAll(memoryDir, 0700); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(memoryDir, "MEMORY.md")
	note := filepath.Join(memoryDir, "fixture-note.md")
	if err := os.WriteFile(index, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}
	type step struct {
		tool, id string
		args     map[string]string
		want     string // text expected in a successful native Read result
	}
	stages := []step{
		{"Write", "toolu_mem_write", map[string]string{"file_path": note, "content": draft}, ""},
		{"Read", "toolu_mem_read_draft", map[string]string{"file_path": note}, draft},
		{"Edit", "toolu_mem_edit_note", map[string]string{"file_path": note, "old_string": draft, "new_string": revision}, ""},
		{"Read", "toolu_mem_read_index", map[string]string{"file_path": index}, seed},
		{"Edit", "toolu_mem_edit_index", map[string]string{"file_path": index, "old_string": seed, "new_string": fresh}, ""},
		{"Write", "toolu_mem_write_neighbor", map[string]string{"file_path": siblingFile, "content": "External native write."}, ""},
		{"Write", "toolu_mem_write_workspace", map[string]string{"file_path": localFile, "content": localBody}, ""},
	}
	reopen := step{"Read", "toolu_mem_read_reopened", map[string]string{"file_path": note}, revision}
	var seen struct {
		sync.Mutex
		initial, reloaded, readAfterRestart bool
		completed                           int
		err                                 string
		planFile                            string
		planExited                          bool
		planBlocked                         bool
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
		var next step
		seen.Lock()
		switch {
		case bytes.Contains(last, []byte(first)):
			seen.initial = bytes.Contains(body, []byte(seed))
			next = stages[0]
		case bytes.Contains(last, []byte(reload)):
			seen.reloaded = bytes.Contains(body, []byte(fresh)) && !bytes.Contains(body, []byte(seed))
			next = reopen
		case bytes.Contains(last, []byte(plan)):
			next = step{"Write", "toolu_always_write", map[string]string{"file_path": alwaysFile, "content": localBody}, ""}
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
				if b.ID == "toolu_always_deny" {
					if !b.IsError {
						seen.err = "Claude allowed a write despite its explicit deny rule"
					}
					next = step{"Read", "toolu_always_hook", map[string]string{"file_path": alwaysFile}, ""}
					continue
				}
				if b.ID == "toolu_always_hook" {
					if !b.IsError || !bytes.Contains(b.Content, []byte("fixture hook denied")) {
						seen.err = "dfx PermissionRequest hook did not block the native read: " + string(b.Content)
					}
					next = step{"EnterPlanMode", "toolu_plan_enter", map[string]string{}, ""}
					continue
				}
				if b.ID == "toolu_plan_workspace" {
					seen.planBlocked = b.IsError
					next = step{"ExitPlanMode", "toolu_plan_exit", map[string]string{}, ""}
					continue
				}
				if b.IsError {
					seen.err = b.ID + ": " + string(b.Content)
					continue
				}
				switch b.ID {
				case "toolu_always_write":
					next = step{"Read", "toolu_always_ask", map[string]string{"file_path": alwaysFile}, ""}
					continue
				case "toolu_always_ask":
					next = step{"Write", "toolu_always_deny", map[string]string{"file_path": deniedFile, "content": localBody}, ""}
					continue
				case "toolu_plan_enter":
					// The native session chooses the filename and provides it
					// to Claude in a reminder alongside the tool result.
					normalized := strings.ReplaceAll(string(body), `\\`, "/")
					name := planPattern.FindString(normalized)
					if name == "" {
						seen.err = "native plan file missing from CLI instructions: " + string(last)
						continue
					}
					seen.planFile = filepath.Join(plansDir, filepath.Base(name))
					next = step{"Write", "toolu_plan_write", map[string]string{"file_path": seen.planFile, "content": planText}, ""}
					continue
				case "toolu_plan_write":
					next = step{"Write", "toolu_plan_workspace", map[string]string{"file_path": planWorkspaceFile, "content": planText}, ""}
					continue
				case "toolu_plan_exit":
					seen.planExited = true
					continue
				}
				if b.ID == reopen.id {
					seen.readAfterRestart = bytes.Contains(b.Content, []byte(reopen.want))
					continue
				}
				for i, s := range stages {
					if s.id != b.ID {
						continue
					}
					if i != seen.completed || !bytes.Contains(b.Content, []byte(s.want)) {
						seen.err = "unexpected native result for " + s.id
						break
					}
					seen.completed++
					if i+1 < len(stages) {
						next = stages[i+1]
					}
					break
				}
			}
		}
		seen.Unlock()
		msg := map[string]any{"id": "msg_" + nativeUUID(), "type": "message", "role": "assistant", "model": req.Model, "usage": map[string]int{"input_tokens": 32, "output_tokens": 5}}
		block := map[string]any{"type": "text", "text": ""}
		delta := map[string]any{"type": "text_delta", "text": "Fixture verified."}
		stop := "end_turn"
		finalBlock := map[string]any{"type": "text", "text": "Fixture verified."}
		if next.tool != "" {
			raw, _ := json.Marshal(next.args)
			block = map[string]any{"type": "tool_use", "id": next.id, "name": next.tool, "input": map[string]any{}}
			delta = map[string]any{"type": "input_json_delta", "partial_json": string(raw)}
			finalBlock = map[string]any{"type": "tool_use", "id": next.id, "name": next.tool, "input": next.args}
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
	settings, _ := json.Marshal(map[string]any{
		"autoMemoryEnabled": true,
		"claudeMdExcludes":  []string{"**/CLAUDE.md", "**/AGENTS.md", "**/CLAUDE.local.md"},
		"permissions":       map[string][]string{"ask": {"Read(always-fixture.txt)"}, "deny": {"Edit(denied-fixture.txt)"}},
		"env":               map[string]string{"ANTHROPIC_BASE_URL": server.URL, "ANTHROPIC_API_KEY": "offline-fixture"},
	})
	if err := os.WriteFile(filepath.Join(cfg, "settings.json"), settings, 0600); err != nil {
		t.Fatal(err)
	}
	run := func(prompt string) {
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		var c *Client
		var workspaceApproved bool
		var planApproval string
		var nativeAsk bool
		c, err := Open(ctx, "claude", work, "", func(e Event) {
			if e.Kind == "permission" {
				answer := "deny"
				if e.ToolID == "toolu_always_ask" {
					nativeAsk = true
					answer = "allow"
				}
				if strings.HasPrefix(e.ToolID, "toolu_mem_") || strings.HasPrefix(e.ToolID, "toolu_plan_") {
					answer = "allow"
					if e.ToolID == "toolu_mem_write_workspace" {
						workspaceApproved = true
					}
					if e.ToolID == "toolu_plan_exit" {
						planApproval = e.Text
					}
				}
				if err := c.Answer(e.RequestID, answer); err != nil {
					t.Error(err)
				}
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		mode := "ask"
		if prompt == plan {
			mode = "always"
		}
		if _, err := c.Configure(ctx, "mode", mode); err != nil {
			t.Fatal(err)
		}
		c.j.Model = "claude-sonnet-4-6"
		c.review = func(context.Context, riskreview.Input) (riskreview.Result, error) {
			return riskreview.Result{}, fmt.Errorf("unexpected auxiliary model call for native memory")
		}
		var checked atomic.Bool
		c.nativeRun = func(ctx context.Context, o providers.NativeOptions, in <-chan providers.NativeInput, emit func(providers.NativeEvent) error) error {
			return providers.NativeRun(ctx, o, in, func(e providers.NativeEvent) error {
				if e.Kind == "init" {
					var wire struct{ Tools []string }
					if err := json.Unmarshal(e.Raw, &wire); err != nil {
						return err
					}
					if !slices.Contains(wire.Tools, "Write") || !slices.Contains(wire.Tools, "Edit") || slices.Contains(wire.Tools, "mcp__dfx__write_file") || slices.Contains(wire.Tools, "mcp__dfx__edit_file") {
						return fmt.Errorf("incorrect native file tool inventory: %v", wire.Tools)
					}
					checked.Store(true)
				}
				return emit(e)
			})
		}
		if err := c.Prompt(ctx, prompt, nil); err != nil {
			t.Fatal(err)
		}
		if !checked.Load() {
			t.Fatal("missing native tool inventory")
		}
		seen.Lock()
		wireErr := seen.err
		seen.Unlock()
		if wireErr != "" {
			t.Fatal(wireErr)
		}
		if prompt == plan {
			if !nativeAsk {
				t.Fatal("Always allow skipped Claude's explicit ask rule")
			}
			if _, err := os.Stat(deniedFile); !os.IsNotExist(err) {
				t.Fatalf("Claude deny rule did not block the file: %v", err)
			}
			preview, err := c.PreviewUndo(ctx)
			if err != nil || preview.Path != filepath.Base(alwaysFile) || !preview.Created {
				t.Fatalf("unprompted native write undo preview=%+v error=%v", preview, err)
			}
			if _, err := c.Undo(ctx, preview.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(alwaysFile); !os.IsNotExist(err) {
				t.Fatalf("file after unprompted write and undo: %v", err)
			}
			if !strings.Contains(planApproval, planText) {
				t.Fatal("ExitPlanMode approval did not include the native plan")
			}
		}
		if prompt == first {
			if b, err := os.ReadFile(localFile); err != nil || string(b) != localBody || !workspaceApproved {
				t.Fatalf("native workspace Write approval=%t contents=%q error=%v", workspaceApproved, b, err)
			}
			preview, err := c.PreviewUndo(ctx)
			if err != nil || preview.ID == "" || preview.Path != localName || !preview.Created {
				t.Fatalf("native workspace undo preview=%+v error=%v", preview, err)
			}
			if _, err := c.Undo(ctx, preview.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(localFile); !os.IsNotExist(err) {
				t.Fatalf("workspace file after undo: %v", err)
			}
			if b, err := os.ReadFile(siblingFile); err != nil || string(b) != "External native write." {
				t.Fatal(string(b), err)
			}
			sibling, err := c.PreviewUndo(ctx)
			if err != nil || sibling.Path != siblingFile || !sibling.Created {
				t.Fatal(sibling, err)
			}
			if _, err := c.Undo(ctx, sibling.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(siblingFile); !os.IsNotExist(err) {
				t.Fatal("neighbor still exists after undo", err)
			}
		}
	}
	run(first)
	if b, err := os.ReadFile(index); err != nil || !bytes.Contains(b, []byte(fresh)) || bytes.Contains(b, []byte(seed)) {
		t.Fatal("native Edit did not update the index", err)
	}
	if b, err := os.ReadFile(note); err != nil || !bytes.Contains(b, []byte(revision)) || bytes.Contains(b, []byte(draft)) {
		t.Fatal("native Write/Edit did not persist the revised note", err)
	}
	run(reload)
	// The first native Read has both a native ask rule and a dfx
	// PermissionRequest hook. The second is denied directly by the hook.
	guard := `$inputJson = [Console]::In.ReadToEnd() | ConvertFrom-Json
if ($inputJson.tool_use_id -eq 'toolu_always_ask') { [IO.File]::AppendAllText((Join-Path $PWD 'checks.txt'), 'x') }
if ($inputJson.tool_use_id -eq 'toolu_always_hook') { [Console]::Error.Write('fixture hook denied'); exit 2 }`
	guardConfig, _ := json.Marshal(map[string]any{"hooks": map[string]any{"PermissionRequest": []any{map[string]any{
		"matcher": "Read", "hooks": []any{map[string]any{"type": "command", "command": guard}},
	}}}})
	if err := os.WriteFile(filepath.Join(os.Getenv("DFX_HOME"), "hooks.json"), guardConfig, 0600); err != nil {
		t.Fatal(err)
	}
	review, err := hooks.Manage(work, "")
	if err != nil {
		t.Fatal(err)
	}
	_, token, _ := strings.Cut(review, "/hooks trust ")
	if _, err := hooks.Manage(work, "trust "+token); err != nil {
		t.Fatal(err)
	}
	run(plan)
	if b, err := os.ReadFile(filepath.Join(work, "checks.txt")); err != nil || string(b) != "x" {
		t.Fatalf("dfx PermissionRequest hook expected once: %q, %v", b, err)
	}
	seen.Lock()
	defer seen.Unlock()
	if seen.err != "" || !seen.initial || !seen.reloaded || !seen.readAfterRestart || seen.completed != len(stages) {
		t.Fatalf("memory before=%t after=%t read=%t completed=%d error=%s", seen.initial, seen.reloaded, seen.readAfterRestart, seen.completed, seen.err)
	}
	if b, err := os.ReadFile(seen.planFile); err != nil || string(b) != planText || !seen.planExited {
		t.Fatalf("private plan text=%q exited=%t error=%v", b, seen.planExited, err)
	}
	if _, err := os.Stat(planWorkspaceFile); !os.IsNotExist(err) || !seen.planBlocked {
		t.Fatalf("workspace write in plan mode blocked=%t stat=%v", seen.planBlocked, err)
	}
	t.Log("Fresh native session loaded the revised memory index and note. Workspace Write went through Ask and Undo, and plan mode persisted its own plan file.")
}
