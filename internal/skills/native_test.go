package skills

import (
	"archive/zip"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNativePluginKeepsBodiesInSkillsAndPrefixStable(t *testing.T) {
	c := testCatalog(t)
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("FX_HOME", t.TempDir())
	native := filepath.Join(c.Workspace, ".claude", "skills", "inspect")
	managed := filepath.Join(c.Managed, "inspect")
	write(t, filepath.Join(native, "SKILL.md"), "NATIVE_BODY")
	write(t, filepath.Join(managed, "SKILL.md"), "MANAGED_BODY")
	write(t, filepath.Join(managed, "refs", "guide.md"), "REFERENCE_BODY")
	write(t, filepath.Join(c.Workspace, ".claude-plugin", "plugin.json"), "UNRELATED")
	dir := t.TempDir()
	first, err := c.WriteNativePlugin(dir)
	if err != nil {
		t.Fatal(err)
	}
	again, err := c.WriteNativePlugin(dir)
	if err != nil || again != first {
		t.Fatalf("identical skills produced different plugin archive: %v", err)
	}
	z, err := zip.OpenReader(first)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var names []string
	for _, file := range z.File {
		names = append(names, file.Name)
	}
	if !slices.Equal(names, []string{".claude-plugin/plugin.json", "skills/inspect/SKILL.md", "skills/inspect/refs/guide.md"}) {
		t.Fatal(names)
	}
	focus := c.NativePrompt("Please use $inspect@<" + managed + ">")
	if !strings.HasSuffix(focus, "dfx:inspect") || strings.Contains(focus, "BODY") {
		t.Fatal(focus)
	}
	if ambiguous := c.NativePrompt("$inspect"); !strings.Contains(ambiguous, "Multiple skills") {
		t.Fatal(ambiguous)
	}
	if got := c.NativePrompt("a normal follow-up"); got != "a normal follow-up" {
		t.Fatal(got)
	}
	write(t, filepath.Join(managed, "refs", "guide.md"), "UPDATED")
	if changed, err := c.WriteNativePlugin(dir); err != nil || changed == first {
		t.Fatalf("resource change lost: %v", err)
	}
}
