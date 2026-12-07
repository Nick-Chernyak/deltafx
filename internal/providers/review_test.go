package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"deltafx/internal/conversation"
	"deltafx/internal/mods"
)

func TestDecisionUsesConfiguredReviewerModel(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	t.Cleanup(mods.Close)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model      string
			ToolChoice string `json:"tool_choice"`
			Tools      []struct{ Function struct{ Name string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if body.Model != "fixture-review" || body.ToolChoice != "required" || len(body.Tools) != 1 || body.Tools[0].Function.Name != "permission_decision" {
			t.Errorf("unexpected review request: %+v", body)
		}
		if r.Header.Get("Authorization") != "" || r.URL.Path != "/chat/completions" {
			t.Error("unexpected route")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"tool_calls":[{"id":"c","function":{"name":"permission_decision","arguments":"{\"decision\":\"clear\"}"}}]}}]}`)
	}))
	defer server.Close()
	dir := t.TempDir()
	manifest := fmt.Sprintf(`{"name":"local","version":"1.0.0","providers":{"example":{"protocol":"openai-chat-completions","base_url":%q,"auth":{"type":"none"},"reviewer_model":"fixture-review","tool_choice_mode":"send","model_metadata":{"fixture":{},"fixture-review":{}}}}}`, server.URL)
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
	req := conversation.Request{Provider: opts[0].ID, Model: "fixture", Tools: []conversation.Tool{{Name: "permission_decision", InputSchema: []byte(`{"type":"object"}`)}}, Messages: []conversation.Message{{Role: "user", Text: "classify"}}}
	reply, err := ReviewStep(ctx, req)
	if err != nil || len(reply.Calls) != 1 || reply.Calls[0].Name != "permission_decision" {
		t.Fatal(reply, err)
	}
	req.Tools[0].Name = "shell"
	if _, err = ReviewStep(ctx, req); err == nil {
		t.Fatal("unrelated tool accepted by reviewer")
	}
}
