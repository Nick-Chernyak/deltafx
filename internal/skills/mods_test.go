package skills

import (
	"context"
	"deltafx/internal/mods"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadSkillFromReviewedFXMod(t *testing.T) {
	home, w, src := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("DFX_HOME", home)
	t.Cleanup(mods.Close)
	c := Catalog{Workspace: w, Home: home, Managed: filepath.Join(home, "skills")}
	for path, data := range map[string]string{"mod.json": `{"name":"audit","version":"1"}`, "skills/inspect/SKILL.md": "---\nname: inspect\ndescription: Check the widget.\n---\nRead reference.txt.", "skills/inspect/reference.txt": "red widget"} {
		p := filepath.Join(src, path)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) {
		t.Helper()
		if _, err := mods.Run(context.Background(), w, args, nil); err != nil {
			t.Fatal(err)
		}
	}
	run("add", src, "--yes")
	items, err := c.Search("inspect", 10)
	if err != nil || len(items) != 1 || items[0].Source != "mod audit" {
		t.Fatal(items, err)
	}
	r, err := c.Read("inspect", items[0].Path, "reference.txt", 0)
	if err != nil || r.Text != "red widget" {
		t.Fatal(r, err)
	}
	p, _, err := c.PromptContext("$inspect")
	if err != nil || !strings.Contains(p, "inspect") {
		t.Fatal(p, err)
	}
	run("disable", "audit")
	if _, err := c.Read("inspect", items[0].Path, "reference.txt", 0); err == nil {
		t.Fatal("disabled mod resource still readable")
	}
}
