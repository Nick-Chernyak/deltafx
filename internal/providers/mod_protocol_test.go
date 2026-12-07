package providers

import (
	"context"
	"deltafx/internal/conversation"
	"deltafx/internal/mods"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestModProviderToolRoundTrip(t *testing.T) {
	for _, protocol := range []string{"openai-chat-completions", "openai-responses", "anthropic-messages"} {
		t.Run(protocol, func(t *testing.T) {
			t.Setenv("DFX_HOME", t.TempDir())
			t.Setenv("DFX_FIXTURE_KEY", "local-test")
			dir := t.TempDir()
			t.Cleanup(mods.Close)
			resultPath := map[string]string{"openai-chat-completions": "/chat/completions", "openai-responses": "/responses", "anthropic-messages": "/messages"}[protocol]
			resultCalls := map[string]string{
				"openai-chat-completions": `{"choices":[{"message":{"tool_calls":[{"id":"c","function":{"name":"read_file","arguments":"{}"}}]}}]}`,
				"openai-responses":        `{"status":"completed","output":[{"type":"function_call","call_id":"c","name":"read_file","arguments":"{}"}]}`,
				"anthropic-messages":      `{"content":[{"type":"tool_use","id":"c","name":"read_file","input":{}}]}`,
			}
			answers := map[string]string{"openai-chat-completions": `{"choices":[{"message":{"content":"done"}}]}`, "openai-responses": `{"output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}]}`, "anthropic-messages": `{"content":[{"type":"text","text":"done"}]}`}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer local-test" || r.URL.Path != resultPath {
					t.Errorf("wrong auth/endpoint")
					w.WriteHeader(400)
					return
				}
				var b json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
					t.Error(err)
					return
				}
				if !strings.Contains(string(b), "test-image") || !strings.Contains(string(b), "read_file") {
					t.Error("missing attachment or tool")
				}
				w.Header().Set("Content-Type", "application/json")
				if strings.Contains(string(b), "fixture-contents") {
					fmt.Fprint(w, answers[protocol])
				} else {
					fmt.Fprint(w, resultCalls[protocol])
				}
			}))
			defer server.Close()
			manifest := fmt.Sprintf(`{"name":"local","version":"1.0.0","providers":{"example":{"protocol":%q,"base_url":%q,"auth":{"type":"bearer","env":"DFX_FIXTURE_KEY"},"model_metadata":{"fixture":{"reasoning_efforts":{"high":{"temperature":0.3}}}}}}}`, protocol, server.URL)
			if err := os.WriteFile(filepath.Join(dir, "mod.json"), []byte(manifest), 0600); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if _, err := mods.Run(ctx, dir, []string{"add", "--yes", dir}, nil); err != nil {
				t.Fatal(err)
			}
			opts, err := ModChoices()
			if err != nil || len(opts) != 1 {
				t.Fatal(opts, err)
			}
			ref := opts[0].ID
			if !IsProviderRef(ref) {
				t.Fatal(ref)
			}
			catalog, err := Discover(ctx, ref, "")
			if err != nil || catalog.Model != "fixture" || len(catalog.Efforts) != 1 {
				t.Fatal(catalog, err)
			}
			req := conversation.Request{Provider: ref, Model: "fixture", Effort: "high", System: "Test", Tools: []conversation.Tool{{Name: "read_file", InputSchema: json.RawMessage(`{"type":"object"}`)}}, Messages: []conversation.Message{{Role: "user", Text: "test", Images: []conversation.Image{{MIME: "image/png", Data: "test-image"}}}}}
			reply, err := Complete(ctx, req, nil)
			if err != nil || len(reply.Calls) != 1 || reply.Calls[0].Name != "read_file" {
				t.Fatal(reply, err)
			}
			req.Messages = append(req.Messages, conversation.Message{Role: "assistant", Calls: reply.Calls}, conversation.Message{Role: "tool", CallID: "c", Text: "fixture-contents", Outcome: "finished"})
			reply, err = Complete(ctx, req, nil)
			if err != nil || reply.Text != "done" {
				t.Fatal(reply, err)
			}
			if _, err = mods.Run(ctx, dir, []string{"disable", "local"}, nil); err != nil {
				t.Fatal(err)
			}
			if _, err = Complete(ctx, req, nil); err == nil {
				t.Fatal("disabled route still used for existing transcript")
			}
		})
	}
}
