package skills

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testCatalog(t *testing.T) Catalog {
	t.Helper()
	root := t.TempDir()
	c := Catalog{Workspace: filepath.Join(root, "project"), Home: filepath.Join(root, "home"), Managed: filepath.Join(root, "profile", "skills")}
	if err := os.MkdirAll(c.Workspace, 0700); err != nil {
		t.Fatal(err)
	}
	return c
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceInstructionsAndContainedResources(t *testing.T) {
	c := testCatalog(t)
	d := filepath.Join(c.Workspace, ".claude", "skills", "one")
	write(t, filepath.Join(d, "SKILL.md"), "---\r\nname: alpha\r\ndescription: >-\r\n  helpful workflow\r\n  for tests\r\n---\r\nMARKER_WORKFLOW")
	write(t, filepath.Join(d, "refs", "guide.md"), strings.Repeat("ж", chunkBytes))
	write(t, filepath.Join(c.Home, ".codex", "skills", "note", "SKILL.md"), "SECRET_UNSELECTED_BODY")
	write(t, filepath.Join(c.Workspace, ".fx", "skills", "bad", "SKILL.md"), "---\nname: broken\n")
	list, err := c.Search("helpful tests", 20)
	if err != nil || len(list) != 1 || list[0].Name != "alpha" {
		t.Fatal(list, err)
	}
	plain, notes, err := c.PromptContext("example `$alpha` and \"$alpha\"; do not use $alpha")
	if err != nil || len(notes) != 0 || strings.Contains(plain, "MARKER_WORKFLOW") || strings.Contains(plain, "SECRET_UNSELECTED_BODY") {
		t.Fatal(plain, notes, err)
	}
	text, notes, err := c.PromptContext("apply $alpha twice $alpha")
	if err != nil || len(notes) != 1 || !strings.Contains(text, "MARKER_WORKFLOW") || strings.Contains(text, "SECRET_UNSELECTED_BODY") {
		t.Fatal(text, notes, err)
	}
	first, err := c.Read("alpha", d, "refs/guide.md", 0)
	if err != nil || first.Complete || first.NextOffset == nil {
		t.Fatal(first.NextOffset, err)
	}
	second, err := c.Read("alpha", d, "refs/guide.md", *first.NextOffset)
	if err != nil || !second.Complete || len(first.Text+second.Text) != 2*chunkBytes {
		t.Fatal(err)
	}
	for _, bad := range []string{"../SKILL.md", "refs/../../tmp", d, "C:\\secret", "x:stream"} {
		if _, err := c.Read("alpha", d, bad, 0); err == nil {
			t.Fatal("escaped", bad)
		}
	}
	write(t, filepath.Join(c.Managed, "other", "SKILL.md"), "---\nname: alpha\n---\nSECOND")
	if _, err = c.Read("alpha", "", "", 0); err == nil {
		t.Fatal("ambiguous skill picked silently")
	}
	text, notes, err = c.PromptContext("$alpha")
	if err != nil || len(notes) != 1 || strings.Contains(text, "MARKER_WORKFLOW") || !strings.Contains(text, "Multiple skills") {
		t.Fatal(text, notes, err)
	}
	text, notes, err = c.PromptContext("$alpha@<" + d + "> proceed")
	if err != nil || len(notes) != 1 || !strings.Contains(text, "MARKER_WORKFLOW") || strings.Contains(text, "SECOND") {
		t.Fatal(text, notes, err)
	}
}

func TestCreateInstallReplaceAndRemoveInManagedRoot(t *testing.T) {
	c := testCatalog(t)
	src := filepath.Join(t.TempDir(), "collection")
	write(t, filepath.Join(src, "nested", "demo", "SKILL.md"), "---\nname: review\n---\nFIRST")
	write(t, filepath.Join(src, "nested", "demo", "refs", "notes.md"), "shared")
	write(t, filepath.Join(src, "other", "SKILL.md"), "ignore")
	if _, err := c.Create("../bad"); err == nil {
		t.Fatal("unsafe name accepted")
	}
	f, err := c.Create("spare")
	if err != nil {
		t.Fatal(err)
	}
	write(t, f, "custom")
	if _, err = c.Create("spare"); err == nil {
		t.Fatal("overwrote a skill")
	}
	names, err := c.Install(context.Background(), src, "review")
	if err != nil || len(names) != 1 || names[0] != "review" {
		t.Fatal(names, err)
	}
	write(t, filepath.Join(src, "nested", "demo", "SKILL.md"), "---\nname: review\n---\nSECOND")
	if _, err = c.Install(context.Background(), src, "demo"); err != nil {
		t.Fatal(err)
	}
	res, err := c.Read("review", "", "", 0)
	if err != nil || !strings.Contains(res.Text, "SECOND") {
		t.Fatal(res, err)
	}
	res, err = c.Read("review", "", "refs/notes.md", 0)
	if err != nil || res.Text != "shared" {
		t.Fatal(res, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = c.Install(ctx, src, "demo"); err == nil {
		t.Fatal("cancelled install succeeded")
	}
	if err = c.Remove("review"); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Read("review", "", "", 0); err == nil {
		t.Fatal("still found after removal")
	}
	if _, err = os.Stat(filepath.Join(src, "nested", "demo", "SKILL.md")); err != nil {
		t.Fatal("removed source", err)
	}
	if b, _ := os.ReadFile(f); string(b) != "custom" {
		t.Fatal("changed unrelated skill")
	}
}

func TestInstallShorthand(t *testing.T) {
	source, filter := ParseInstall("npx skills add sample/collection --skill demo -g -y")
	if source != "sample/collection" || filter != "demo" {
		t.Fatal(source, filter)
	}
	for _, src := range []string{"https://skills.sh/sample/collection/demo", "sample/collection@demo"} {
		u, f, e := repoSource(src, "")
		if e != nil || u != "https://github.com/sample/collection.git" || f != "demo" {
			t.Fatal(u, f, e)
		}
	}
}
