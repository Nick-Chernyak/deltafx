package engine

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestNativeFileWriteEditAndUndo(t *testing.T) {
	dir := testWorkspace(t)
	c, err := Open(t.Context(), "claude", dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	p := &nativeRuntime{tools: &nativeTools{}}
	file := filepath.Join(dir, "note.txt")
	original := []byte("\xef\xbb\xbftext\r\ntext\r\n")
	if err := os.WriteFile(file, original, 0600); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"file_path": file, "old_string": "text\n", "new_string": "updated\n", "replace_all": true}
	fields := map[string]any{"tool_name": "Edit", "tool_use_id": "edit-1", "tool_input": args}
	pre, err := c.nativeHook(t.Context(), p, &nativeTurnState{}, "PreToolUse", fields)
	if err != nil || len(pre) != 0 || len(c.j.Changes) != 1 || c.j.Changes[0].Phase != "native" {
		t.Fatal(pre, err, c.j.Changes)
	}
	if got, _ := os.ReadFile(file); !bytes.Equal(got, original) {
		t.Fatal("pre-hook executed the edit")
	}
	updated := []byte("\xef\xbb\xbfupdated\r\nupdated\r\n")
	if err := os.WriteFile(file, updated, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.nativeHook(t.Context(), p, &nativeTurnState{}, "PostToolUse", fields); err != nil {
		t.Fatal(err)
	}
	if len(c.j.Changes) != 1 || c.j.Changes[0].Phase != "" || c.j.Changes[0].After != contentDigest(updated) {
		t.Fatal("native result did not complete the exact undo record")
	}
	if _, err := c.Undo(t.Context(), c.j.Changes[0].ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(file); !bytes.Equal(got, original) {
		t.Fatal("lost original bytes")
	}
}

func TestNativeFileRecoveryAndIndependentCalls(t *testing.T) {
	dir := testWorkspace(t)
	c, err := Open(t.Context(), "claude", dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	p := &nativeRuntime{tools: &nativeTools{}}
	var fields []map[string]any
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		f := map[string]any{"tool_name": "Write", "tool_use_id": "id-" + name, "tool_input": map[string]any{"file_path": filepath.Join(dir, name), "content": name}}
		out, err := c.nativeHook(t.Context(), p, &nativeTurnState{}, "PreToolUse", f)
		if err != nil || len(out) != 0 {
			t.Fatal(out, err)
		}
		fields = append(fields, f)
	}
	for _, pair := range [][2]string{{"a", "a"}, {"b", "another editor's work"}, {"d", "d"}, {"e", "e"}} {
		if err := os.WriteFile(filepath.Join(dir, pair[0]), []byte(pair[1]), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Explicit failure cannot claim an unrelated change, even to identical
	// bytes. Crashes can leave either an untouched or a completed intent.
	if _, err := c.nativeHook(t.Context(), p, &nativeTurnState{}, "PostToolUseFailure", fields[3]); err != nil {
		t.Fatal(err)
	}
	fields[4]["tool_response"] = map[string]any{"originalFile": "another writer created e after approval"}
	if _, err := c.nativeHook(t.Context(), p, &nativeTurnState{}, "PostToolUse", fields[4]); err != nil {
		t.Fatal(err)
	}
	id := c.ID
	c.Close()
	c, err = Open(t.Context(), "claude", dir, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if len(c.j.Changes) != 1 || c.j.Changes[0].Path != "a" {
		t.Fatal(c.j.Changes)
	}
	if _, err := c.Undo(t.Context(), c.j.Changes[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "b")); string(got) != "another editor's work" {
		t.Fatal("changed a concurrent writer's file")
	}
}

func TestNativeFileGrantAndExternalPolicy(t *testing.T) {
	dir := testWorkspace(t)
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	var c *Client
	asks := 0
	var err error
	c, err = Open(t.Context(), "claude", dir, "", func(e Event) {
		if e.Kind == "permission" {
			asks++
			if err := c.Answer(e.RequestID, "allow"); err != nil {
				t.Error(err)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	p := &nativeRuntime{tools: &nativeTools{}}
	for i, mode := range []string{"auto", "ask"} {
		c.j.Mode = mode
		id := "id-" + mode
		args := map[string]any{"file_path": filepath.Join(dir, mode), "content": mode}
		raw, _ := json.Marshal(args)
		fields := map[string]any{"tool_name": "Write", "tool_use_id": id, "tool_input": args}
		out, err := c.nativeHook(t.Context(), p, &nativeTurnState{}, "PreToolUse", fields)
		if err != nil || len(out) != 0 || asks != i {
			t.Fatal(out, err, asks)
		}
		call := conversation.Call{ID: id, Name: "Write", Arguments: raw}
		if reuse, err := c.reuseNativeFileGrant(p, call); err != nil || reuse != (mode == "ask") {
			t.Fatal("unexpected human grant", mode, reuse, err)
		}
		call.Arguments = json.RawMessage(`{"content":"other"}`)
		if _, err := c.reuseNativeFileGrant(p, call); err == nil {
			t.Fatal("accepted rewritten file request")
		}
		call.Arguments = raw
		if err := os.WriteFile(filepath.Join(dir, mode), []byte("new writer"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := c.reuseNativeFileGrant(p, call); err == nil {
			t.Fatal("accepted changed preimage")
		}
	}
	c.j.Mode = "auto"
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	outside := filepath.Join(cfg, "plans", "private-plan.md")
	fields := map[string]any{"tool_name": "Write", "tool_use_id": "outside", "permission_mode": "plan", "tool_input": map[string]any{"file_path": outside, "content": "plan"}}
	count := len(c.j.Changes)
	out, err := c.nativeHook(t.Context(), p, &nativeTurnState{}, "PreToolUse", fields)
	if err != nil || len(out) != 0 || asks != 1 || len(c.j.Changes) != count {
		t.Fatal("outside workspace did not pass through to Claude", out, err)
	}
	c.j.ParentID = "missing-owner"
	out, err = c.nativeHook(t.Context(), p, &nativeTurnState{}, "PreToolUse", fields)
	if err != nil || out["hookSpecificOutput"].(map[string]any)["permissionDecision"] != "deny" {
		t.Fatal("worker escaped", out, err)
	}
}

func TestNativeFilePathRejectsDeviceAndRemoteAliases(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{`\\invalid.invalid\never-probe\file`, `\\?\C:\device`, `\\.\PhysicalDrive0`, `\??\C:\device`, "//?/UNC/fake/share/file", "C:relative", "file:stream", "CON", "trailing. "} {
		if _, _, err := nativeFilePath(root, path); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
	actual := filepath.Join(root, "actual")
	if err := os.WriteFile(actual, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Run("junction", func(t *testing.T) {
		link := filepath.Join(root, "junction")
		exe := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		cmd := exec.Command(exe, "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference='Stop'; New-Item -ItemType Junction -Path $env:DFX_TEST_JUNCTION -Target $env:DFX_TEST_TARGET | Out-Null")
		cmd.Env = append(os.Environ(), "DFX_TEST_JUNCTION="+link, "DFX_TEST_TARGET="+t.TempDir())
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(output))
		}
		t.Cleanup(func() {
			if err := os.Remove(link); err != nil {
				t.Error(err)
			}
		})
		for _, p := range []string{link, filepath.Join(link, "new-file.txt")} {
			if rel, abs, err := nativeFilePath(root, p); err == nil {
				t.Fatal("accepted external junction", p, rel, abs)
			}
		}
		// In an unrestricted parent chat the same junction may be in an
		// explicitly selected neighbouring directory. Never create through it.
		f, err := resolveParent(t.TempDir(), filepath.Join(link, "missing", "file.txt"), true)
		if err == nil {
			f.Close()
			t.Fatal("tracked external write followed a directory junction")
		}
		if _, err := os.Stat(filepath.Join(link, "missing")); !os.IsNotExist(err) {
			t.Fatal("created a directory through the junction", err)
		}
	})
	t.Run("file symlink", func(t *testing.T) {
		link := filepath.Join(root, "link")
		if err := os.Symlink(actual, link); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		if _, _, err := nativeFilePath(root, link); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatal("accepted final symlink", err)
		}
	})
}
