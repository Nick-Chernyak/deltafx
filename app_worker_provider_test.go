package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"deltafx/internal/mods"
	"deltafx/internal/providers"
)

func TestOpenCrossProviderWorkerInOwnTab(t *testing.T) {
	var workerProvider string
	ready := make(chan struct{})
	a, parent, ws := backgroundApp(t, func(_ context.Context, req backgroundRequest) map[string]any {
		<-ready
		if req.has("tool", "worker completed") {
			return map[string]any{"content": "report received"}
		}
		if req.has("tool", "started") {
			return map[string]any{"content": "worker dispatched"}
		}
		args := map[string]string{"action": "message", "agent": "alternate", "message": "worker assignment", "provider": workerProvider}
		return map[string]any{"tool_calls": []any{backgroundCall("launch-alternate", "subagent", args)}}
	})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req backgroundRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if !req.has("user", "worker assignment") || req.has("user", "parent prompt") {
			t.Error("cross-provider request did not contain just the worker's own assignment")
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "worker completed"}}}})
	}))
	defer server.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	source := t.TempDir()
	data := fmt.Sprintf(`{"name":"worker-route","version":"1","providers":{"other":{"protocol":"openai-chat-completions","base_url":%q,"auth":{"type":"none"},"model_metadata":{"fixture":{}}}}}`, server.URL)
	if err := os.WriteFile(filepath.Join(source, "mod.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := mods.Run(t.Context(), ws, []string{"add", "--yes", source}, nil); err != nil {
		t.Fatal(err)
	}
	choices, err := providers.ModChoices()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range choices {
		if strings.HasPrefix(p.ID, "mod/worker-route/") {
			workerProvider = p.ID
		}
	}
	if workerProvider == "" {
		t.Fatal("no worker route")
	}
	close(ready)
	if err := a.send(parent, "parent prompt", nil); err != nil {
		t.Fatal(err)
	}
	awaitBackgroundAnswer(t, a, parent, "worker dispatched", false)
	unblock()
	awaitBackgroundAnswer(t, a, parent, "report received", true)
	if _, err := a.agentCommand(parent, "open alternate"); err != nil {
		t.Fatal(err)
	}
	state, err := a.store.Read()
	if err != nil {
		t.Fatal(err)
	}
	w := state.Workspaces[0]
	for _, c := range w.Chats {
		if c.ID == w.ActiveChat && c.ID != parent && c.Provider == workerProvider {
			return
		}
	}
	t.Fatal("opening the worker selected the wrong provider or chat")
}
