package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"deltafx/internal/catalog"
	"deltafx/internal/images"
	"deltafx/internal/mods"
	"deltafx/internal/providers"
	"deltafx/internal/ui"
)

func TestCancelPreservesQueuedPromptsAcrossTurns(t *testing.T) {
	dir, workspace := t.TempDir(), t.TempDir()
	t.Setenv("DFX_HOME", dir)
	t.Cleanup(mods.Close)
	requests := make(chan string, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		requests <- string(body)
		fmt.Fprint(w, `{"choices":[{"message":{"content":"finished"}}]}`)
	}))
	defer server.Close()
	manifest := fmt.Sprintf(`{"name":"local","version":"1","providers":{"example":{"protocol":"openai-chat-completions","base_url":%q,"auth":{"type":"none"},"model_metadata":{"fixture":{}}}}}`, server.URL)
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
	id := st.Workspaces[0].ActiveChat
	a := newApp(store, "")
	defer a.close()
	// Stop the initial prompt before it can consume its updates: opening
	// the chat cannot pass the mode event until this test reads it below.
	a.events = make(chan ui.Event)
	if err := a.send(id, "initial", nil); err != nil {
		t.Fatal(err)
	}
	if err := a.steer(id, "first follow-up", nil); err != nil {
		t.Fatal(err)
	}
	pic := []images.Image{{MIME: "image/png", Data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aGUcAAAAASUVORK5CYII=", Name: "screen.png"}}
	if err := a.steer(id, "image follow-up", pic); err != nil {
		t.Fatal(err)
	}
	if err := a.steer(id, "final follow-up", nil); err != nil {
		t.Fatal(err)
	}
	if err := a.cancelTurn(id); err != nil {
		t.Fatal(err)
	}
	var starts, updates []string
	timeout := time.After(8 * time.Second)
	for {
		select {
		case <-timeout:
			t.Fatal("no final answer after cancellation", starts, updates)
		case ev := <-a.events:
			switch ev.Kind {
			case "steer-started":
				starts = append(starts, ev.Text)
			case "steer-applied":
				updates = append(updates, ev.Text)
			case "steer-returned", "error", "open-error":
				t.Fatal(ev.Kind, ev.Text)
			case "done":
				if ev.Status != "" || !slices.Equal(starts, []string{"first follow-up", "image follow-up"}) || !slices.Equal(updates, []string{"final follow-up"}) {
					t.Fatal(ev.Status, starts, updates)
				}
				select {
				case body := <-requests:
					first := strings.Index(body, "first follow-up")
					image := strings.Index(body, "image follow-up")
					last := strings.Index(body, "final follow-up")
					if first < 0 || first >= image || image >= last || !strings.Contains(body, pic[0].Data) {
						t.Fatal("wire request missing ordered messages or the original image")
					}
				default:
					t.Fatal("no model request")
				}
				return
			}
		}
	}
}
