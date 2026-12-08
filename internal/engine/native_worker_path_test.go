package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeWorkerReadAndSearchStayInWorkspace(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	inside := filepath.Join(root, "docs")
	if err := os.Mkdir(inside, 0700); err != nil {
		t.Fatal(err)
	}
	worker := &Client{j: journal{Summary: Summary{ParentID: "owner", Workspace: root}}}
	for _, tt := range []struct {
		tool string
		args map[string]any
		ok   bool
	}{
		{"Read", map[string]any{"file_path": inside}, true},
		{"Read", map[string]any{}, false},
		{"LSP", map[string]any{"filePath": "docs"}, true},
		{"LSP", map[string]any{"filePath": outside}, false},
		{"Glob", map[string]any{"path": inside, "pattern": "**/*.{go,md}"}, true},
		{"Glob", map[string]any{"pattern": "docs/file[0-9].txt"}, true},
		{"Glob", map[string]any{"pattern": filepath.Join(outside, "*.go")}, false},
		{"Glob", map[string]any{"pattern": "docs/../*.txt"}, false},
		{"Glob", map[string]any{"pattern": "{docs,../other}/*.txt"}, false},
		{"Glob", map[string]any{"path": outside, "pattern": "*.txt"}, false},
		{"Grep", map[string]any{"path": "docs", "pattern": "../regexp"}, true},
		{"Grep", map[string]any{"glob": "", "pattern": "test"}, true},
		{"Grep", map[string]any{"path": inside, "glob": "*.txt", "pattern": "test"}, true},
		{"Grep", map[string]any{"glob": "../*.txt", "pattern": "test"}, false},
		{"Grep", map[string]any{"glob": filepath.Join(outside, "*.txt"), "pattern": "test"}, false},
		{"Grep", map[string]any{"path": `\rooted`, "pattern": "test"}, false},
		{"Grep", map[string]any{"path": "C:relative", "pattern": "test"}, false},
		{"Grep", map[string]any{"path": 123, "pattern": "test"}, false},
		{"Grep", map[string]any{"glob": []string{"*.txt"}, "pattern": "test"}, false},
	} {
		if got := worker.nativeWorkerPathAllowed(tt.tool, tt.args); got != tt.ok {
			t.Errorf("%s %+v allowed=%t, want %t", tt.tool, tt.args, got, tt.ok)
		}
	}
	t.Run("symlink prefix", func(t *testing.T) {
		if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		if worker.nativeWorkerPathAllowed("Glob", map[string]any{"pattern": "linked/**/*.go"}) {
			t.Fatal("accepted search base resolved outside the workspace")
		}
	})
}
