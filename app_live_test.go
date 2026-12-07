package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deltafx/internal/catalog"
	"deltafx/internal/conversation"
	"deltafx/internal/images"
)

// Uses synthetic images and a disposable project and chat profile. The model
// can only learn this marker by requesting a read through the Go harness.
func TestLiveWorkspace(t *testing.T) {
	provider := os.Getenv("DFX_LIVE_PROVIDER")
	if provider == "" {
		t.Skip("set DFX_LIVE_PROVIDER to run a signed-in provider")
	}
	t.Setenv("DFX_HOME", t.TempDir())
	project := t.TempDir()
	var nonce [12]byte
	rand.Read(nonce[:])
	marker := hex.EncodeToString(nonce[:])
	var ruleNonce [8]byte
	rand.Read(ruleNonce[:])
	ruleMarker := hex.EncodeToString(ruleNonce[:])
	assets := filepath.Join(project, "assets")
	if err := os.Mkdir(assets, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "AGENTS.md"), []byte("When reporting a swatch color, end your answer with this project marker: "+ruleMarker), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "marker.txt"), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state, err := s.Workspace(project, provider)
	if err != nil {
		t.Fatal(err)
	}
	id := state.Workspaces[0].ActiveChat
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(s, exe)
	defer a.close()
	if effort := os.Getenv("DFX_LIVE_EFFORT"); effort != "" {
		if _, err := a.configure(id, "effort", effort); err != nil {
			t.Fatal(err)
		}
	}
	prompt := "Use read_file to read marker.txt, then reply with its exact contents."
	want := []string{marker}
	var pictures []images.Image
	prompt += " Also use read_file on assets/swatch.png. After the marker append its English color name, then the English color name of each attached picture in order. Follow any applicable project instructions."
	want = append(want, "green", "blue", "red", ruleMarker)
	for i, c := range []color.RGBA{{0, 235, 0, 255}, {0, 0, 240, 255}, {240, 0, 0, 255}} {
		img := image.NewRGBA(image.Rect(0, 0, 128, 128))
		draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := os.WriteFile(filepath.Join(assets, "swatch.png"), b.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		pictures = append(pictures, images.Image{Name: "picture.png", MIME: "image/png", Data: base64.StdEncoding.EncodeToString(b.Bytes())})
	}
	if err := a.send(id, prompt, pictures); err != nil {
		t.Fatal(err)
	}
	answer, read := collectUntil(t, a, "done")
	if !read {
		t.Fatal("no Go read_file action occurred")
	}
	cursor := 0
	for _, word := range want {
		n := strings.Index(strings.ToLower(answer[cursor:]), word)
		if n < 0 {
			t.Fatalf("missing %q in live reply %q", word, answer)
		}
		cursor += n + len(word)
	}
	a.close()
	b := newApp(s, exe)
	defer b.close()
	if err := b.activate(id); err != nil {
		t.Fatal(err)
	}
	replayed, _ := collectUntil(t, b, "ready")
	if !strings.Contains(replayed, answer) {
		t.Fatalf("Δf did not replay the saved reply: %q", replayed)
	}
	if provider == "codex" {
		_, chat, err := b.info(id)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(os.Getenv("DFX_HOME"), "sessions", chat.Session+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var saved struct {
			Messages []conversation.Message
		}
		if err := json.Unmarshal(data, &saved); err != nil {
			t.Fatal(err)
		}
		encrypted, beforeTools := 0, 0
		for _, m := range saved.Messages {
			if m.ProviderReplay != nil {
				for _, part := range m.ProviderReplay.Parts {
					if part.EncryptedContent != "" {
						encrypted++
						if len(m.Calls) > 0 {
							beforeTools++
						}
					}
				}
			}
		}
		t.Logf("Codex returned %d encrypted reasoning items (%d alongside tool calls)", encrypted, beforeTools)
	}
	t.Logf("%s read the workspace, applied the nested instructions, and replayed the saved turn", provider)
}

func collectUntil(t *testing.T, a *app, kind string) (string, bool) {
	t.Helper()
	var messages []string
	byID := map[string]int{}
	read := false
	timer := time.NewTimer(180 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			t.Fatal("Δf timed out waiting for " + kind)
		case e := <-a.events:
			switch e.Kind {
			case "tool":
				if e.Status == "running" && strings.Contains(e.Text, "read_file · marker.txt") {
					read = true
				}
			case "text":
				i, ok := byID[e.MessageID]
				if e.MessageID == "" || !ok {
					i = len(messages)
					byID[e.MessageID] = i
					messages = append(messages, "")
				}
				if e.Status == "replace" {
					messages[i] = e.Text
				} else {
					messages[i] += e.Text
				}
			case "error":
				t.Fatalf("Δf: %s", e.Text)
			case "permission":
				_ = a.answer(e.ChatID, e.RequestID, "")
				t.Fatal("unexpected permission request")
			}
			if e.Kind == kind {
				return strings.Join(messages, ""), read
			}
		}
	}
}
