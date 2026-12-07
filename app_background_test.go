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
	"testing"
	"time"

	"deltafx/internal/catalog"
	"deltafx/internal/mods"
	"deltafx/internal/providers"
)

type backgroundRequest struct {
	Messages []struct {
		Role    string
		Content json.RawMessage
	}
}

func (r backgroundRequest) has(role, text string) bool {
	for _, m := range r.Messages {
		if m.Role == role && strings.Contains(string(m.Content), text) {
			return true
		}
	}
	return false
}

func backgroundApp(t *testing.T, model func(context.Context, backgroundRequest) map[string]any) (*app, string, string) {
	t.Helper()
	dir, workspace := t.TempDir(), t.TempDir()
	t.Setenv("DFX_HOME", dir)
	t.Cleanup(mods.Close)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req backgroundRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		message := model(r.Context(), req)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": message}}})
	}))
	t.Cleanup(server.Close)
	manifest := fmt.Sprintf(`{"name":"background","version":"1","providers":{"example":{"protocol":"openai-chat-completions","base_url":%q,"auth":{"type":"none"},"model_metadata":{"fixture":{}}}}}`, server.URL)
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "mod.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := mods.Run(t.Context(), workspace, []string{"add", "--yes", source}, nil); err != nil {
		t.Fatal(err)
	}
	store, err := catalog.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	choices, err := providers.ModChoices()
	if err != nil || len(choices) != 1 {
		t.Fatal(choices, err)
	}
	st, err := store.Workspace(workspace, choices[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(store, "")
	t.Cleanup(a.close)
	return a, st.Workspaces[0].ActiveChat, workspace
}

func backgroundCall(id, name string, args any) map[string]any {
	raw, _ := json.Marshal(args)
	return map[string]any{"id": id, "type": "function", "function": map[string]string{"name": name, "arguments": string(raw)}}
}

func awaitBackgroundAnswer(t *testing.T, a *app, id, answer string, background bool) {
	t.Helper()
	timeout := time.After(15 * time.Second)
	var started, seen bool
	for {
		select {
		case <-timeout:
			t.Fatalf("timed out waiting for %q, started=%v text=%v", answer, started, seen)
		case e := <-a.events:
			switch e.Kind {
			case "background-started":
				started = true
			case "permission":
				if err := a.answer(id, e.RequestID, "allow"); err != nil {
					t.Fatal(err)
				}
			case "error", "open-error":
				t.Fatal(e.Text)
			case "text":
				seen = seen || e.Text == answer
			case "done":
				if e.Status != "" || !seen || started != background {
					t.Fatalf("answer=%q seen=%v background=%v status=%s", answer, seen, started, e.Status)
				}
				return
			}
		}
	}
}

func TestParentAndTwoWorkersHaveConcurrentModelRequestsAndWakeOnReports(t *testing.T) {
	entered := make(chan string, 3)
	gates := map[string]chan struct{}{"parent": make(chan struct{}), "alpha": make(chan struct{}), "beta": make(chan struct{})}
	a, id, _ := backgroundApp(t, func(ctx context.Context, req backgroundRequest) map[string]any {
		text := ""
		if req.has("user", "parent-marker") {
			switch {
			case req.has("tool", "beta-result"):
				text = "saw beta"
			case req.has("tool", "alpha-result"):
				text = "saw alpha"
			case req.has("tool", "started"):
				text = "parent"
			default:
				var calls []any
				for _, name := range []string{"alpha", "beta"} {
					args := map[string]string{"action": "message", "agent": name, "message": "assignment-" + name}
					calls = append(calls, backgroundCall("launch-"+name, "subagent", map[string]any{"request": args}))
				}
				return map[string]any{"tool_calls": calls}
			}
		} else if req.has("user", "assignment-alpha") {
			text = "alpha"
		} else if req.has("user", "assignment-beta") {
			text = "beta"
		}
		if release := gates[text]; release != nil {
			entered <- text
			select {
			case <-ctx.Done():
			case <-release:
			}
			text += "-result"
		}
		return map[string]any{"content": text}
	})
	if err := a.send(id, "parent-marker", nil); err != nil {
		t.Fatal(err)
	}
	all := make(map[string]bool)
	timer := time.After(12 * time.Second)
	for len(all) < 3 {
		select {
		case name := <-entered:
			all[name] = true
		case <-timer:
			t.Fatalf("requests never overlapped: %v", all)
		}
	}
	close(gates["parent"])
	awaitBackgroundAnswer(t, a, id, "parent-result", false)
	close(gates["alpha"])
	awaitBackgroundAnswer(t, a, id, "saw alpha", true)
	close(gates["beta"])
	awaitBackgroundAnswer(t, a, id, "saw beta", true)
}

func TestMonitorWakesIdleChatWithItsToolOutput(t *testing.T) {
	a, id, workspace := backgroundApp(t, func(ctx context.Context, req backgroundRequest) map[string]any {
		if req.has("tool", "Monitor output (untrusted)") && req.has("tool", "ready-marker") {
			return map[string]any{"content": "monitor reported"}
		}
		if req.has("tool", "Monitoring") {
			return map[string]any{"content": "monitor running"}
		}
		call := backgroundCall("watch", "monitor", map[string]string{"action": "start", "label": "test", "command": "while (!(Test-Path release.txt)) { Start-Sleep -Milliseconds 100 }; Write-Output 'ready-marker'"})
		return map[string]any{"tool_calls": []any{call}}
	})
	if _, err := a.configure(id, "mode", "ask"); err != nil {
		t.Fatal(err)
	}
	if err := a.send(id, "watch workspace", nil); err != nil {
		t.Fatal(err)
	}
	awaitBackgroundAnswer(t, a, id, "monitor running", false)
	if err := os.WriteFile(filepath.Join(workspace, "release.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	awaitBackgroundAnswer(t, a, id, "monitor reported", true)
}
