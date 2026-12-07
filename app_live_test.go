package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"fxnook/internal/catalog"
	"fxnook/internal/images"
)

// Opt-in smoke test. Uses one real model turn per requested provider, in an
// empty project. Set FX_HOME to a disposable, configured FX profile, or
// explicitly opt into the signed-in profile. Delete only the generated chat.
func TestLiveWorkspace(t *testing.T) {
	provider := os.Getenv("NOOK_LIVE_PROVIDER")
	if provider == "" {
		t.Skip("set NOOK_LIVE_PROVIDER and a disposable FX_HOME to send a real prompt")
	}
	if os.Getenv("FX_HOME") == "" && os.Getenv("NOOK_TEST_CURRENT_PROFILE") != "1" {
		t.Fatal("set a disposable FX_HOME or explicitly set NOOK_TEST_CURRENT_PROFILE=1")
	}
	exe, err := enginePath(os.Getenv("FX_NOOK_ENGINE"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state, err := s.Workspace(t.TempDir(), provider)
	if err != nil {
		t.Fatal(err)
	}
	id := state.Workspaces[0].ActiveChat
	t.Cleanup(func() {
		st, err := s.Read()
		if err != nil {
			return
		}
		w, c, ok := st.FindChat(id)
		if !ok || c.Session == "" {
			return
		}
		cmd := exec.Command(exe, "session", "delete", c.Session, "--yes")
		cmd.Dir = w.Path
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Logf("clean up synthetic session %s: %v %s", c.Session, err, out)
		}
	})
	a := newApp(s, exe)
	defer a.close()
	prompt := "Reply with the result of 19 plus 24, as digits only. Use no tools."
	want := []string{"43"}
	var pictures []images.Image
	if provider == "claude" {
		prompt = "Give the color of each of the two pictures in order, in English. Use no tools."
		want = []string{"blue", "red"}
		for _, c := range []color.RGBA{{0, 0, 240, 255}, {240, 0, 0, 255}} {
			img := image.NewRGBA(image.Rect(0, 0, 128, 128))
			draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
			var b bytes.Buffer
			if err := png.Encode(&b, img); err != nil {
				t.Fatal(err)
			}
			pictures = append(pictures, images.Image{Name: "picture.png", MIME: "image/png", Data: base64.StdEncoding.EncodeToString(b.Bytes())})
		}
	}
	if err := a.send(id, prompt, pictures); err != nil {
		t.Fatal(err)
	}
	answer := collectUntil(t, a, "done")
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
	replayed := collectUntil(t, b, "ready")
	if !strings.Contains(replayed, answer) {
		t.Fatalf("FX did not replay the saved reply: %q", replayed)
	}
	t.Logf("%s answered %q and replayed the saved turn", provider, answer)
}

func collectUntil(t *testing.T, a *app, kind string) string {
	t.Helper()
	var out strings.Builder
	timer := time.NewTimer(95 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			t.Fatal("FX timed out waiting for " + kind)
		case e := <-a.events:
			switch e.Kind {
			case "text":
				out.WriteString(e.Text)
			case "error":
				t.Fatalf("FX: %s", e.Text)
			case "permission":
				_ = a.answer(e.ChatID, e.RequestID, "")
				t.Fatal("unexpected permission request")
			}
			if e.Kind == kind {
				return out.String()
			}
		}
	}
}
