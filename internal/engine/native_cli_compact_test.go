package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"deltafx/internal/conversation"
	"deltafx/internal/hooks"
	"deltafx/internal/providers"
)

// Use the installed Claude Code process. Its API endpoint and config are
// isolated from subscriptions. The loopback server supplies replies and usage.
func TestNativeClaudeOfflineAutomaticCompact(t *testing.T) {
	if os.Getenv("DFX_TEST_NATIVE_CLAUDE") == "" {
		t.Skip("set DFX_TEST_NATIVE_CLAUDE=1 for the offline CLI compatibility test")
	}
	work, cfg := testWorkspace(t), t.TempDir()
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	t.Setenv("CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL", "1")
	t.Setenv("DISABLE_AUTOUPDATER", "1")
	t.Setenv("CLAUDE_CODE_DISABLE_1M_CONTEXT", "1")
	t.Setenv("CLAUDE_CODE_DISABLE_AUTO_MEMORY", "1")
	const first, second, third = "fixture first input", "fixture second input", "fixture after compaction"
	const focus, summary = "OFFLINE_DFX_FOCUS", "<summary>OFFLINE_NATIVE_SUMMARY</summary>"
	var summaries, requests atomic.Int32
	var continuedWithSummary, together, background atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			http.NotFound(w, r)
			return
		}
		var request struct {
			Model    string
			Stream   bool
			Messages []struct{ Content json.RawMessage }
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) == 0 {
			http.Error(w, "bad fixture request", http.StatusBadRequest)
			return
		}
		last := string(request.Messages[len(request.Messages)-1].Content)
		requests.Add(1)
		text, tokens := "Fixture answer.", 32
		switch {
		case strings.Contains(last, focus):
			summaries.Add(1)
			text = summary
		case strings.Contains(last, first):
			// The next turn sees real Claude Code's context counter near full.
			tokens = 196000
		case strings.Contains(last, third):
			together.Store(strings.Contains(last, "UNDO_CONTEXT_FIXTURE") && strings.Contains(last, "WORKER_CONTEXT_FIXTURE"))
			for _, m := range request.Messages {
				if strings.Contains(string(m.Content), "OFFLINE_NATIVE_SUMMARY") {
					continuedWithSummary.Store(true)
				}
			}
		case strings.Contains(last, "IDLE_REPORT_A"):
			background.Store(strings.Contains(last, "IDLE_REPORT_B"))
		}
		message := map[string]any{"id": "msg_" + nativeUUID(), "type": "message", "role": "assistant", "model": request.Model, "usage": map[string]int{"input_tokens": tokens, "output_tokens": 4}}
		if !request.Stream {
			message["content"] = []map[string]string{{"type": "text", "text": text}}
			message["stop_reason"] = "end_turn"
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(message)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		message["content"] = []any{}
		event := func(name string, data map[string]any) {
			data["type"] = name
			line, _ := json.Marshal(data)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, line)
		}
		event("message_start", map[string]any{"message": message})
		event("content_block_start", map[string]any{"index": 0, "content_block": map[string]string{"type": "text", "text": ""}})
		event("content_block_delta", map[string]any{"index": 0, "delta": map[string]string{"type": "text_delta", "text": text}})
		event("content_block_stop", map[string]any{"index": 0})
		event("message_delta", map[string]any{"delta": map[string]string{"stop_reason": "end_turn"}, "usage": map[string]int{"output_tokens": 4}})
		event("message_stop", map[string]any{})
	}))
	defer server.Close()
	settings, err := json.Marshal(map[string]any{"env": map[string]string{"ANTHROPIC_API_KEY": "offline-fixture", "ANTHROPIC_BASE_URL": server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "settings.json"), settings, 0600); err != nil {
		t.Fatal(err)
	}
	// Match the native 'auto' trigger in real trusted project hooks. The
	// command's plain stdout becomes part of Claude's summary instructions.
	config := filepath.Join(work, ".dfx")
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	hookBody := `{"hooks":{"PreCompact":[{"matcher":"auto","hooks":[{"type":"command","command":"Add-Content compact.log pre; Write-Output OFFLINE_DFX_FOCUS"}]}],"PostCompact":[{"matcher":"auto","hooks":[{"type":"command","command":"Add-Content compact.log post"}]}]}}`
	if err := os.WriteFile(filepath.Join(config, "hooks.json"), []byte(hookBody), 0600); err != nil {
		t.Fatal(err)
	}
	list, err := hooks.Manage(work, "")
	_, token, ok := strings.Cut(list, "/hooks trust ")
	if err != nil || !ok {
		t.Fatal("missing hook approval", list, err)
	}
	if _, err := hooks.Manage(work, "trust "+token); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	c, err := Open(ctx, "claude", work, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.j.Model = "claude-sonnet-4-6"
	c.complete = func(context.Context, conversation.Request, func(string)) (conversation.Reply, error) {
		return conversation.Reply{}, fmt.Errorf("dfx launched another model request")
	}
	var sent atomic.Int32
	var lastInput atomic.Value
	c.nativeRun = func(ctx context.Context, o providers.NativeOptions, in <-chan providers.NativeInput, emit func(providers.NativeEvent) error) error {
		observed := make(chan providers.NativeInput)
		go func() {
			defer close(observed)
			for {
				select {
				case <-ctx.Done():
					return
				case n, ok := <-in:
					if !ok {
						return
					}
					if n.Kind == "user" {
						i := sent.Add(1)
						if i > 3 || n.Text != []string{first, second, third}[i-1] {
							t.Error("dfx sent input other than the next user delta")
						}
					}
					lastInput.Store(n.ID)
					select {
					case observed <- n:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
		return providers.NativeRun(ctx, o, observed, func(e providers.NativeEvent) error {
			if e.Kind == "result" {
				ids := nativeResultUsers(e.Raw)
				if len(ids) != 1 || ids[0] != lastInput.Load() {
					return fmt.Errorf("generation did not finish its triggering message")
				}
			}
			return emit(e)
		})
	}
	for _, text := range []string{first, second, third} {
		if text == third {
			if err := c.add(conversation.Message{Role: "user", Recovery: true, Name: nativeContext, Text: "UNDO_CONTEXT_FIXTURE", Outcome: "queued", NativeMessageID: nativeUUID()}); err != nil {
				t.Fatal(err)
			}
			c.j.queueNativeReport("offline-worker/finished", "WORKER_CONTEXT_FIXTURE")
			if err := saveJournal(&c.j); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.Prompt(ctx, text, nil); err != nil {
			t.Fatal(err)
		}
	}
	log, err := os.ReadFile(filepath.Join(work, "compact.log"))
	if err != nil || strings.Join(strings.Fields(string(log)), " ") != "pre post" {
		t.Fatal("automatic compaction did not run both dfx hooks exactly once", string(log), err)
	}
	if !together.Load() || summaries.Load() != 1 || sent.Load() != 3 || requests.Load() != 4 || !continuedWithSummary.Load() || c.j.Checkpoint != nil || c.j.Native.CompactedThrough == 0 {
		t.Fatalf("native summaries=%d dfx inputs=%d API requests=%d boundary=%d summary retained=%t", summaries.Load(), sent.Load(), requests.Load(), c.j.Native.CompactedThrough, continuedWithSummary.Load())
	}
	saved, err := readJournal(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range saved.Messages {
		if m.Name == nativeContext || m.Name == nativeReport {
			if m.Outcome != "submitted" || m.NativeMessageID != lastInput.Load() {
				t.Fatal("missing durable context delivery receipt")
			}
		}
	}
	c.j.queueNativeReport("idle-worker/mail/0", "IDLE_REPORT_A")
	c.j.queueNativeReport("idle-worker/finished", "IDLE_REPORT_B")
	if err := saveJournal(&c.j); err != nil {
		t.Fatal(err)
	}
	c.nativeMail.Store(true)
	if err := c.RunInput(ctx, Followup{background: true}, nil); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 5 || !background.Load() || c.HasPendingReports() || len(c.j.Native.PendingInputs) != 0 {
		t.Fatal("idle background delivery did not produce exactly one acknowledged generation")
	}
}
