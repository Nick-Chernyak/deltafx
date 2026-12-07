package themes

import (
	"context"
	"deltafx/internal/mods"
	"os"
	"path/filepath"
	"testing"
)

func put(t *testing.T, root, path, body string) {
	t.Helper()
	p := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestFXThemeModAndProfilePrecedence(t *testing.T) {
	home, w := t.TempDir(), t.TempDir()
	t.Setenv("DFX_HOME", home)
	t.Cleanup(mods.Close)
	resolve := func(n string) Palette {
		t.Helper()
		p, err := Resolve(n, false)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	run := func(args ...string) {
		t.Helper()
		if _, err := mods.Run(context.Background(), w, args, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"geist", "beige", "dotmatrix", "breadbin"} {
		if resolve(n).Accent == "" {
			t.Fatal(n)
		}
	}
	for _, n := range []string{"alpha", "beta"} {
		dir := filepath.Join(w, n)
		put(t, dir, "mod.json", `{"name":"`+n+`","version":"1.0.0"}`)
		put(t, dir, "themes/ocean.json", `{"type":"dark","colors":{"inline_code":"#010203","hint":"#040506","dim":"#070809"}}`)
		run("add", dir, "--yes")
		if n == "alpha" && resolve("ocean").Code != "#010203" {
			t.Fatal("FX role unmapped")
		}
	}
	if _, err := Resolve("ocean", false); err == nil {
		t.Fatal("ambiguous mod theme")
	}
	put(t, home, "themes/ocean.json", `{"colors":{"editor.foreground":"#aabbcc","focusBorder":"#123","terminal.ansiGreen":"#456","editorError.foreground":"#987"},"tokenColors":[]}`)
	p := resolve("ocean")
	if p.Hint != "#aabbcc" || p.Accent != "#112233" || p.Success != "#445566" || p.Error != "#998877" {
		t.Fatal(p)
	}
	if err := Save("ocean"); err != nil {
		t.Fatal(err)
	}
	if n, err := Selected(); err != nil || n != "ocean" {
		t.Fatal(n, err)
	}
	if err := os.Remove(filepath.Join(home, "themes/ocean.json")); err != nil {
		t.Fatal(err)
	}
	run("disable", "alpha")
	if resolve("ocean").Dim != "#070809" {
		t.Fatal("disabled mod clash")
	}
	run("remove", "beta")
	if _, err := Resolve("ocean", false); err == nil {
		t.Fatal("removed theme")
	}
}
