package main

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deltafx/internal/catalog"
)

// Run against a signed-in provider with a disposable project. The file and the
// live update supply independent markers, so the final reply must use both.
func TestLiveSteering(t *testing.T) {
	provider := os.Getenv("DFX_LIVE_STEERING")
	if provider == "" {
		t.Skip("set DFX_LIVE_STEERING to codex or claude")
	}
	if provider != "codex" && provider != "claude" {
		t.Fatal("unknown live provider")
	}
	// Inject steering at the Go loop's "Waiting for model" boundary.
	t.Setenv("DFX_CLAUDE_NATIVE", "0")
	t.Setenv("DFX_HOME", t.TempDir())
	project := t.TempDir()
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	name, suffix := hex.EncodeToString(nonce[:6]), hex.EncodeToString(nonce[6:])
	if err := os.WriteFile(filepath.Join(project, "name.txt"), []byte(name), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.Workspace(project, provider)
	if err != nil {
		t.Fatal(err)
	}
	id := state.Workspaces[0].ActiveChat
	a := newApp(store, "")
	defer a.close()
	if err := a.send(id, "Read name.txt with read_file and reply with its contents.", nil); err != nil {
		t.Fatal(err)
	}
	update := "Keep the original file-reading task. Append a space and the literal suffix " + suffix + " to your final answer."
	var sent bool
	var applied int
	var answer, responseID string
	timeout := time.After(90 * time.Second)
	for {
		select {
		case <-timeout:
			t.Fatal("live steering timed out")
		case e := <-a.events:
			switch e.Kind {
			case "phase":
				if !sent && e.Text == "Waiting for model" {
					time.Sleep(120 * time.Millisecond)
					if err := a.steer(id, update, nil); err != nil {
						t.Fatal(err)
					}
					sent = true
				}
			case "steer-applied":
				if e.Text != update {
					t.Fatal("wrong update text")
				}
				applied++
			case "text":
				if e.MessageID != responseID {
					answer, responseID = "", e.MessageID
				}
				answer += e.Text
			case "steer-returned", "error":
				t.Fatal(e.Kind, e.Text)
			case "permission":
				_ = a.answer(id, e.RequestID, "deny")
				t.Fatal("unexpected permission request")
			case "done":
				if e.Status != "" || !sent || applied != 1 || !strings.Contains(answer, name) || !strings.Contains(answer, suffix) {
					t.Fatalf("sent=%v applied=%d status=%q answer=%q", sent, applied, e.Status, answer)
				}
				t.Logf("%s included both the file value and the live update in its final answer", provider)
				return
			}
		}
	}
}
