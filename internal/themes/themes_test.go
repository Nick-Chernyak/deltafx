package themes

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"deltafx/internal/mods"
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

func TestAuthorOverridesOnlyUserForeground(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DFX_HOME", home)
	// A user's existing theme may already be named after one of the new tones.
	put(t, home, "themes/rose.json", `{"colors":{"user.foreground":{"fg":"#123"},"focusBorder":"#abc","heading":"#def","success":"#987","selected_completion":{"fg":"#810","bg":"#132"}}}`)
	base, err := ResolveSelection(Selection{Theme: "rose"}, false)
	if err != nil || base.UserForeground != "#112233" || base.Accent != "#aabbcc" || base.Selection != "#113322" {
		t.Fatal(base, err)
	}
	names := []string{"frost", "sage", "bone", "lilac", "rose", "mono"}
	if !slices.Equal(UserTones(), names) {
		t.Fatalf("available user tones: %v", UserTones())
	}
	dark := []string{"#A5BCCF", "#A3BFB5", "#D1BA98", "#B9ADD3", "#CCA4A8", "#F5F5F5"}
	light := []string{"#3C5972", "#42685B", "#75562D", "#62527E", "#824D59", "#171717"}
	for i, name := range names {
		for _, onLight := range []bool{false, true} {
			got, err := ResolveSelection(Selection{Theme: "rose", UserTone: name}, onLight)
			want := base
			want.UserForeground = dark[i]
			if onLight {
				want.UserForeground = light[i]
			}
			if err != nil || got != want {
				t.Fatalf("%s light=%t: got %+v, want %+v (%v)", name, onLight, got, want, err)
			}
		}
	}
	for _, theme := range []string{"fx", "geist"} {
		p, err := ResolveSelection(Selection{Theme: theme}, false)
		if err != nil || p.UserForeground != "" {
			t.Fatalf("unexpected default author color for %s: %+v, %v", theme, p, err)
		}
	}
	p, err := ResolveSelection(Selection{Theme: "off", UserTone: "frost"}, false)
	if err != nil || p != (Palette{}) {
		t.Fatalf("terminal colors: %+v, %v", p, err)
	}
}

func TestAuthorSelectionPersistence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DFX_HOME", home)
	if got, err := ReadSelection(); err != nil || got != (Selection{Theme: "fx"}) {
		t.Fatal(got, err)
	}
	put(t, home, "theme.json", `"geist"`)
	choice := Selection{Theme: "geist"}
	if got, err := ReadSelection(); err != nil || got != choice {
		t.Fatal(got, err)
	}
	choice.UserTone = "lilac"
	if err := SaveSelection(choice); err != nil {
		t.Fatal(err)
	}
	if err := SaveSelection(Selection{Theme: "fx", UserTone: "invalid"}); err == nil {
		t.Fatal("invalid override replaced the saved selection")
	}
	if got, err := ReadSelection(); err != nil || got != choice {
		t.Fatal(got, err)
	}
	if selected, err := Selected(); err != nil || selected != "geist" {
		t.Fatal(selected, err)
	}
	choice.UserTone = ""
	if err := SaveSelection(choice); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, "theme.json"))
	if err != nil || strings.TrimSpace(string(data)) != `"geist"` {
		t.Fatalf("base theme file = %q, err=%v", data, err)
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
