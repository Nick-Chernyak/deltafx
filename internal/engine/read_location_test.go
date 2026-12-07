package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestGrepExplicitExternalFileOrDirectory(t *testing.T) {
	workspace := testWorkspace(t)
	parent := t.TempDir()
	target := filepath.Join(parent, "selected")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(target, "notes.txt")
	if err := os.WriteFile(filepath.Join(parent, "sibling.txt"), []byte("needle outside selection"), 0600); err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{"grep_files": true}
	call := func(path string) conversation.Call {
		raw, err := json.Marshal(map[string]string{"path": path, "pattern": "needle"})
		if err != nil {
			t.Fatal(err)
		}
		return conversation.Call{ID: "grep", Name: "grep_files", Arguments: raw}
	}
	var c *Client
	reviews := 0
	c = openTestChat(t, workspace, "", func(e Event) {
		if e.Kind != "permission" {
			return
		}
		reviews++
		if reviews == 1 {
			// The named file only exists once the first review appears.
			if err := os.WriteFile(file, []byte("needle inside selection"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.Answer(e.RequestID, "allow"); err != nil {
			t.Fatal(err)
		}
	})
	for _, path := range []string{file, target} {
		out, err := c.performTool(context.Background(), call(path), known, nil)
		if err != nil || !strings.Contains(out.text, "needle inside selection") || strings.Contains(out.text, "outside selection") {
			t.Fatalf("grep %q: %q, %v", path, out.text, err)
		}
	}
	c.j.ParentID = "parent"
	if _, err := c.performTool(context.Background(), call(file), known, nil); err == nil || reviews != 2 {
		t.Fatalf("worker read or prompted on an external file: %v, %d reviews", err, reviews)
	}
	// Validate the drive-root mapping without traversing the actual drive.
	drive := filepath.VolumeName(workspace) + string(filepath.Separator)
	root, scoped, outside, err := readLocation(workspace, call(drive))
	var args toolArgs
	if err != nil || json.Unmarshal(scoped.Arguments, &args) != nil || root != drive || args.Path != "." || !outside {
		t.Fatalf("drive scope: %q %q %v %v", root, args.Path, outside, err)
	}
}
