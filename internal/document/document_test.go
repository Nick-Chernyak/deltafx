package document

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreviewWorkspaceBoundary(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "work")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Join(root, "outside.md"), filepath.Join(sub, "notes.md"), filepath.Join(sub, "config.json")} {
		if err := os.WriteFile(name, []byte("\ufeff# Notes"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"notes.md", filepath.Join(sub, "notes.md")} {
		p, s, err := Read(sub, path)
		if err != nil || p != "notes.md" || s != "# Notes" {
			t.Fatalf("read %q: %q, %q, %v", path, p, s, err)
		}
	}
	for _, path := range []string{"../outside.md", filepath.Join(root, "outside.md"), "config.json", "missing.md", "notes.md:stream.md", "https://example.com/doc.md"} {
		if _, _, err := Read(sub, path); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
}

func TestPreviewBoundedUTF8(t *testing.T) {
	root := t.TempDir()
	for _, s := range []string{"a\x00b", "\xff", strings.Repeat("a", MaxBytes+1)} {
		if err := os.WriteFile(filepath.Join(root, "bad.md"), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := Read(root, "bad.md"); err == nil {
			t.Error("accepted invalid preview")
		}
	}
}

func TestSelectedLocalDocumentCanBeOutsideLaunchFolder(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "project")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "Notes on setup.md")
	if err := os.WriteFile(file, []byte("# Setup"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../Notes on setup.md", file} {
		name, body, err := ReadSelected(work, path)
		if err != nil || name != filepath.ToSlash(file) || body != "# Setup" {
			t.Fatalf("read %q: %q, %q, %v", path, name, body, err)
		}
		if _, _, err := Read(work, path); err == nil {
			t.Fatal("automatic preview opened an external path", path)
		}
	}
	for _, path := range []string{`\\server\share\secret.md`, "https://example.com/doc.md", "C:drive-relative.md", "notes.md:stream.md", "notes.json", "NUL/file.md"} {
		if LinkPath(path) {
			t.Fatal("invalid local Markdown link", path)
		}
	}
}

func TestPreviewDoesNotFollowLinkOutside(t *testing.T) {
	root := t.TempDir()
	other := filepath.Join(t.TempDir(), "target.md")
	if err := os.WriteFile(other, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(root, "link.md")); err != nil {
		t.Skip(err)
	}
	if _, _, err := Read(root, "link.md"); err == nil {
		t.Fatal("escaped workspace")
	}
}
