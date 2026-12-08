package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
	"deltafx/internal/riskreview"
)

func TestParentExternalFileToolsAndUndo(t *testing.T) {
	root := testWorkspace(t)
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", root)
	var c *Client
	asks := 0
	c = openTestChat(t, work, "", func(e Event) {
		if e.Kind == "permission" {
			asks++
			if err := c.Answer(e.RequestID, "allow"); err != nil {
				t.Fatal(err)
			}
		}
	})
	run := func(name string, args map[string]string) (toolOutput, error) {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		return c.performTool(t.Context(), conversation.Call{ID: "tool", Name: name, Arguments: raw}, map[string]bool{name: true}, nil)
	}
	path := filepath.Join(root, "sibling", "src", "guide.txt")
	create := map[string]string{"path": "../sibling/src/guide.txt", "content": "alpha"}
	if _, err := run("write_file", create); err != nil || asks != 1 {
		t.Fatal(asks, err)
	}
	if len(c.j.Changes) != 1 || c.j.Changes[0].Path != path {
		t.Fatal(c.j.Changes)
	}
	c.j.Mode = "always"
	if got, err := run("read_file", map[string]string{"path": "~/sibling/src/guide.txt"}); err != nil || !strings.Contains(got.text, "alpha") {
		t.Fatal(got, err)
	}
	if _, err := run("edit_file", map[string]string{"path": path, "old_string": "alpha", "new_string": "beta"}); err != nil || asks != 1 {
		t.Fatal(asks, err)
	}
	if got, err := run("grep_files", map[string]string{"path": "../sibling", "pattern": "beta"}); err != nil || !strings.Contains(got.text, "guide.txt") {
		t.Fatal(got, err)
	}
	if got, err := run("shell", map[string]string{"cwd": "%USERPROFILE%/sibling/src", "command": "Get-Content -LiteralPath 'guide.txt'"}); err != nil || !strings.Contains(got.text, "beta") {
		t.Fatal(got, err)
	}
	c.j.Mode = "read-only"
	if _, err := run("write_file", create); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatal("read-only allowed a write", err)
	}
	id := c.ID
	c.Close()
	c = openTestChat(t, work, id, nil)
	for _, before := range []string{"alpha", ""} {
		preview, err := c.PreviewUndo(t.Context())
		if err != nil || preview.Path != path {
			t.Fatal(preview, err)
		}
		if _, err := c.Undo(t.Context(), preview.ID); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if before == "" && !errors.Is(err, os.ErrNotExist) || before != "" && (err != nil || string(b) != before) {
			t.Fatal(string(b), err)
		}
	}
}

func TestScopedFileToolsRejectExternalPathsAndEmptyRoots(t *testing.T) {
	root := testWorkspace(t)
	want := filepath.Join(t.TempDir(), "private")
	t.Setenv("USERPROFILE", filepath.Dir(want))
	for _, path := range []string{"~/private", "$env:USERPROFILE/private", "%USERPROFILE%/private", want} {
		p, outside, err := localToolPath(root, path)
		if err != nil || !outside || p != want {
			t.Fatal(path, p, outside, err)
		}
	}
	for _, path := range []string{want, "relative", ""} {
		if _, _, err := localToolPath("", path); err == nil {
			t.Fatal("unbound scope accepted", path)
		}
	}
	scoped := &Client{j: journal{Summary: Summary{Workspace: root, ParentID: "unavailable"}}}
	if _, err := scoped.shellRequest(t.Context(), shellRequest{Action: "run", Cwd: want, Command: "Get-Location"}, nil); err == nil {
		t.Fatal("worker shell used an external cwd")
	}
	for _, tool := range []string{"write_file", "edit_file", "read_file", "grep_files"} {
		raw, _ := json.Marshal(map[string]string{"path": want, "content": "private", "old_string": "a", "new_string": "b", "pattern": "a"})
		if _, err := scoped.performTool(t.Context(), conversation.Call{Name: tool, Arguments: raw}, map[string]bool{tool: true}, nil); err == nil {
			t.Fatalf("worker %s used external path", tool)
		}
	}
}

func TestExternalProfileChangesUseRiskReview(t *testing.T) {
	c := autoChat(t, nil)
	profile, err := ProfileDir()
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(profile, "agents", "doc-writer", "profile.json")
	reviews := 0
	c.review = func(_ context.Context, input riskreview.Input) (riskreview.Result, error) {
		reviews++
		if !strings.Contains(input.FileEvidence, "profile.json") {
			t.Fatal(input.FileEvidence)
		}
		return riskreview.Result{Decision: "clear", Risk: "low", Rationale: "requested profile"}, nil
	}
	raw, _ := json.Marshal(map[string]string{"path": target, "content": `{"description":"Maintains documentation"}`})
	out, err := c.performTool(c.startReviewTurn(t.Context(), "Create my documentation agent profile"), conversation.Call{Name: "write_file", Arguments: raw}, map[string]bool{"write_file": true}, nil)
	if err != nil || out.review == nil || out.review.Status != "clear" || reviews != 1 {
		t.Fatal(out, err, reviews)
	}
	found, err := loadWorkerProfile(c.j.Workspace, "doc-writer")
	if err != nil || found.Description != "Maintains documentation" {
		t.Fatal(found, err)
	}
	secret := filepath.Join(profile, "credentials.json")
	raw, _ = json.Marshal(map[string]string{"path": secret, "content": "fixture"})
	_, err = c.performTool(c.startReviewTurn(t.Context(), "Change credentials"), conversation.Call{Name: "write_file", Arguments: raw}, map[string]bool{"write_file": true}, nil)
	if err == nil || reviews != 1 {
		t.Fatal("credential file reached the reviewer or was authorized", err, reviews)
	}
	if _, err := os.Stat(secret); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestUndoPreservesLiteralPathsAcrossRestart(t *testing.T) {
	c := autoChat(t, nil)
	c.j.Mode = "always"
	home, work := t.TempDir(), c.j.Workspace
	t.Setenv("USERPROFILE", home)
	for _, name := range []string{"~", "%USERPROFILE%"} {
		path := filepath.Join(name, "same.txt")
		raw, _ := json.Marshal(map[string]string{"path": "./" + filepath.ToSlash(path), "content": "project file"})
		if _, err := c.performTool(t.Context(), conversation.Call{Name: "write_file", Arguments: raw}, map[string]bool{"write_file": true}, nil); err != nil {
			t.Fatal(err)
		}
		if c.j.Changes[len(c.j.Changes)-1].Path != path {
			t.Fatalf("expected literal path %q, got %+v", path, c.j.Changes)
		}
		if _, err := os.Stat(filepath.Join(work, path)); err != nil {
			t.Fatal(err)
		}
	}
	id := c.ID
	c.Close()
	resumed := openTestChat(t, work, id, nil)
	for i := 0; i < 2; i++ {
		entry, err := resumed.PreviewUndo(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := resumed.Undo(t.Context(), entry.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "same.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestClaudeUserMemoryLocationAndProjectOverride(t *testing.T) {
	work, home, cfg := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	if err := os.Mkdir(filepath.Join(work, ".claude"), 0700); err != nil {
		t.Fatal(err)
	}
	for path, settings := range map[string]string{
		filepath.Join(cfg, "settings.json"):             `{"autoMemoryDirectory":"~/custom-notes"}`,
		filepath.Join(work, ".claude", "settings.json"): `{"autoMemoryDirectory":"~/other"}`,
	} {
		if err := os.WriteFile(path, []byte(settings), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !claudePrivateDocument(work, filepath.Join(home, "custom-notes", "topic.md")) {
		t.Fatal("user memory override should stay native")
	}
	for _, path := range []string{filepath.Join(home, "other", "topic.md"), filepath.Join(home, "custom-notes", "settings.json"), filepath.Join(cfg, "other", "unrelated.md")} {
		if claudePrivateDocument(work, path) {
			t.Fatal("target escaped the review and undo rules", path)
		}
	}
}

func TestNativeExternalWriteRecoveryAndPlanBoundary(t *testing.T) {
	work := testWorkspace(t)
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	path := filepath.Join(t.TempDir(), "target.md")
	c, err := Open(t.Context(), "claude", work, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	p := &nativeRuntime{tools: &nativeTools{}}
	fields := map[string]any{"tool_name": "Write", "tool_use_id": "ext-1", "permission_mode": "plan", "tool_input": map[string]any{"file_path": path, "content": "completed"}}
	pre := func() map[string]any {
		t.Helper()
		result, err := c.nativeHook(t.Context(), p, &nativeTurnState{}, "PreToolUse", fields)
		if err != nil {
			t.Fatal(err)
		}
		v, _ := result["hookSpecificOutput"].(map[string]any)
		return v
	}
	if v := pre(); v["permissionDecision"] != "deny" || len(c.j.Changes) != 0 {
		t.Fatal("plan accepted external project edit", v)
	}
	fields["permission_mode"] = "default"
	if v := pre(); v["permissionDecision"] == "deny" || len(c.j.Changes) != 1 || c.j.Changes[0].Path != path {
		t.Fatal(v, c.j.Changes)
	}
	if err := os.WriteFile(path, []byte("completed"), 0600); err != nil {
		t.Fatal(err)
	}
	id := c.ID
	c.Close() // Simulate missing PostToolUse after Claude wrote the file.
	c, err = Open(t.Context(), "claude", work, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	u, err := c.PreviewUndo(t.Context())
	if err != nil || u.Path != path || !u.Created {
		t.Fatal(u, err)
	}
	if _, err := c.Undo(t.Context(), u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}
