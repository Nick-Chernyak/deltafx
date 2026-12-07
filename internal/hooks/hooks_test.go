package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func configFile(t *testing.T, ws string, doc any) {
	t.Helper()
	dir := filepath.Join(ws, ".dfx")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "hooks.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
}
func hookDoc(event, matcher string, cmd any) any {
	return map[string]any{"hooks": map[string]any{event: []any{map[string]any{"matcher": matcher, "hooks": []any{map[string]any{"type": "command", "command": cmd}}}}}}
}
func approval(t *testing.T, ws string) string {
	t.Helper()
	s, err := Manage(ws, "")
	if err != nil {
		t.Fatal(err)
	}
	_, token, ok := strings.Cut(s, "/hooks trust ")
	if !ok {
		t.Fatalf("missing trust command: %s", s)
	}
	return token
}
func TestHookApprovalRoutingAndReplacement(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	t.Setenv("DFX_HOME", home)
	event := "PreToolUse"
	source := hookDoc(event, "write_file|edit_file", `$v = [Console]::In.ReadToEnd() | ConvertFrom-Json; [IO.File]::WriteAllText((Join-Path $PWD 'observed'),$v.tool_name); [Console]::Error.Write('guarded'); exit 2`)
	configFile(t, ws, source)
	marker := filepath.Join(ws, "observed")
	run := func(dir, tool string) error {
		return Run(context.Background(), dir, event, map[string]any{"tool_name": tool})
	}
	absent := func() {
		t.Helper()
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected hook execution: %v", err)
		}
	}
	if err := run(ws, "write_file"); err != nil {
		t.Fatal(err)
	}
	absent()
	token := approval(t, ws)
	if _, err := Manage(ws, "trust "+token); err != nil {
		t.Fatal(err)
	}
	if err := run(ws, "not_write_file"); err != nil {
		t.Fatal(err)
	}
	absent()
	if err := run(ws, "write_file"); err == nil || !strings.Contains(err.Error(), "guarded") {
		t.Fatalf("guard: %v", err)
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "write_file" {
		t.Fatal(string(b), err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	clone := t.TempDir()
	configFile(t, clone, source)
	if err := run(clone, "write_file"); err != nil {
		t.Fatal(err)
	}
	if _, err := Manage(clone, "trust "+token); err == nil {
		t.Fatal("grant reused in another workspace")
	}
	if _, err := os.Stat(filepath.Join(clone, "observed")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cloned file executed")
	}
	configFile(t, ws, hookDoc(event, "write_file", "Set-Content -LiteralPath observed -Value changed"))
	if err := run(ws, "write_file"); err == nil {
		t.Fatal("changed hook enabled")
	}
	absent()
	if _, err := Manage(ws, "trust "+token); err == nil {
		t.Fatal("stale review token granted changed file")
	}
	if _, err := Manage(ws, "revoke"); err != nil {
		t.Fatal(err)
	}
	if err := run(ws, "write_file"); err != nil {
		t.Fatal(err)
	}
	absent()
}
func TestHookArgvDecisionCancellationAndMalformedClone(t *testing.T) {
	ws := t.TempDir()
	t.Setenv("DFX_HOME", t.TempDir())
	exe := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	argv := []string{exe, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", `'{"hookSpecificOutput":{"hookEventName":"PermissionRequest","permissionDecision":"deny","permissionDecisionReason":"review manually"}}'`}
	configFile(t, ws, hookDoc("PermissionRequest", "*", argv))
	if _, err := Manage(ws, "trust "+approval(t, ws)); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), ws, "PermissionRequest", map[string]any{}); err == nil || !strings.Contains(err.Error(), "review manually") {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	err := invoke(ctx, ws, command{Script: "Start-Sleep -Seconds 20", Timeout: time.Minute}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := Manage(ws, "revoke"); err != nil {
		t.Fatal(err)
	}
	configFile(t, ws, hookDoc("NotAnEvent", "", "exit 2"))
	if err := Run(context.Background(), ws, "UserPromptSubmit", nil); err != nil {
		t.Fatalf("untrusted file affected chat: %v", err)
	}
	if _, err := Manage(ws, ""); err == nil {
		t.Fatal("unsupported hook silently approved")
	}
}
