package engine

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func callBuiltin(t *testing.T, dir, name string, args map[string]any) (string, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return execute(context.Background(), dir, conversation.Call{Name: name, Arguments: raw}, map[string]bool{name: true})
}

func TestWorkspaceFileToolsAndUTF8Paging(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join("notes", "plan.txt")
	run := func(name string, args map[string]any) string {
		t.Helper()
		out, err := callBuiltin(t, dir, name, args)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return out
	}
	run("write_file", map[string]any{"path": path, "content": "repeat\nrepeat\nfinite\n"})
	if _, err := callBuiltin(t, dir, "edit_file", map[string]any{"path": path, "old_string": "repeat", "new_string": "bad"}); err == nil {
		t.Fatal("edited ambiguous fragment")
	}
	run("edit_file", map[string]any{"path": path, "old_string": "finite", "new_string": "unique"})
	if s := run("read_file", map[string]any{"path": path}); s != "1: repeat\n2: repeat\n3: unique\n" {
		t.Fatalf("edited text: %q", s)
	}
	if s := run("glob_files", map[string]any{"pattern": "**/*.txt"}); !strings.Contains(s, "notes/plan.txt") {
		t.Fatalf("list: %q", s)
	}
	if s := run("grep_files", map[string]any{"pattern": "unique"}); !strings.Contains(s, "notes/plan.txt:3: unique") {
		t.Fatalf("search: %q", s)
	}
	prefix := strings.Repeat("x", (32<<10)-1)
	run("write_file", map[string]any{"path": path, "content": prefix + "猫🐈"})
	first := run("read_file", map[string]any{"path": path, "offset": 0})
	if first != prefix+"\n[more at byte offset "+strconv.Itoa(len(prefix))+"]" {
		t.Fatal("UTF-8 split broke continuation offset")
	}
	if rest := run("read_file", map[string]any{"path": path, "offset": len(prefix)}); rest != "猫🐈" {
		t.Fatalf("continued read: %q", rest)
	}
}

func TestFileToolsRemainInWorkspace(t *testing.T) {
	parent := t.TempDir()
	workspace := filepath.Join(parent, "workspace")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(parent, "private.txt")
	if err := os.WriteFile(outside, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, p string) {
		t.Helper()
		for _, tool := range []string{"read_file", "write_file", "edit_file"} {
			_, err := callBuiltin(t, workspace, tool, map[string]any{"path": p, "content": "new", "old_string": "original", "new_string": "new"})
			if err == nil {
				t.Errorf("%s accepted %q", tool, p)
			}
		}
	}
	check(t, outside)
	check(t, filepath.Join("..", "private.txt"))
	check(t, "file.txt:extra")
	t.Run("directory junction", func(t *testing.T) {
		link := filepath.Join(workspace, "linked")
		exe := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		cmd := exec.Command(exe, "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference='Stop'; New-Item -ItemType Junction -Path $env:DFX_TEST_JUNCTION -Target $env:DFX_TEST_TARGET | Out-Null")
		cmd.Env = append(os.Environ(), "DFX_TEST_JUNCTION="+link, "DFX_TEST_TARGET="+parent)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("create fixture junction: %v: %s", err, output)
		}
		t.Cleanup(func() {
			if err := os.Remove(link); err != nil {
				t.Error(err)
			}
		})
		check(t, filepath.Join("linked", "private.txt"))
	})
	b, err := os.ReadFile(outside)
	if err != nil || string(b) != "original" {
		t.Fatalf("external file changed: %q %v", b, err)
	}
}

func TestMCPAndShellToolsAlwaysNeedReview(t *testing.T) {
	for _, name := range []string{"mcp__test__search", "mcp__other__write", "shell", "write_file", "edit_file"} {
		if !needsReview(name) {
			t.Errorf("%s missing review", name)
		}
	}
	for _, name := range []string{"read_file", "glob_files", "grep_files", "skill_search", "skill"} {
		if needsReview(name) {
			t.Errorf("%s requires review", name)
		}
	}
}
