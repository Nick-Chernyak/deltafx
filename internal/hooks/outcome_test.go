package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestOutcomePrecedenceAndEventContracts(t *testing.T) {
	var all Outcome
	for _, raw := range []string{
		`{"hookSpecificOutput":{"permissionDecision":"allow","updatedInput":{"path":"first"},"additionalContext":"one"},"systemMessage":"notice"}`,
		`{"hookSpecificOutput":{"permissionDecision":"ask","updatedInput":{"path":"second"},"additionalContext":"two"}}`,
	} {
		one, err := parseOutput("PreToolUse", []byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		all.merge(one)
	}
	if all.Decision != Ask || string(all.Input) != `{"path":"first"}` || all.Context != "one\n\ntwo" || !slices.Equal(all.Notices, []string{"notice"}) {
		t.Fatal(all)
	}
	all.merge(Outcome{Decision: Deny, Reason: "guard"})
	if all.Input != nil || all.Blocked().Error() != "guard" {
		t.Fatal(all)
	}
	for _, event := range []string{"Stop", "SubagentStop"} {
		got, err := parseOutput(event, []byte(`{"decision":"block","reason":"check again"}`))
		if err != nil || got.Continue != "check again" || got.Blocked() != nil {
			t.Fatal(got, err)
		}
	}
	got, err := parseOutput("PermissionRequest", []byte(`{"decision":"approve","hookSpecificOutput":{"decision":{"behavior":"deny","message":"review"}}}`))
	if err != nil || got.Decision != Deny || got.Reason != "review" {
		t.Fatal(got, err)
	}
	got, err = parseOutput("PostToolUse", []byte(`{"hookSpecificOutput":{"updatedMCPToolOutput":{"count":5}}}`))
	if err != nil || got.Output == nil || *got.Output != `{"count":5}` {
		t.Fatal(got, err)
	}
	got, err = parseOutput("PostModelRequest", []byte(`{"decision":"approve","continue":false,"stopReason":"no","hookSpecificOutput":{"updatedInput":{},"additionalContext":"no"}}`))
	if err != nil || got.Decision != Proceed || got.Stop != "" || got.Input != nil || got.Context != "" {
		t.Fatal(got, err)
	}
}

func TestProfileCanOptInToClaudeProjectHooks(t *testing.T) {
	profile, workspace, user := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("DFX_HOME", profile)
	t.Setenv("USERPROFILE", user)
	const script = `'{"hookSpecificOutput":{"updatedInput":{"path":"safe"}}}'`
	data, err := json.Marshal(hookDoc("PreToolUse", "Read", script))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err = json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	doc["preferences"] = map[string]any{"color": "blue"}
	data, err = json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(workspace, ".claude")
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "settings.local.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	configFile(t, workspace, hookDoc("PreToolUse", "Read", `[Console]::Write('{"systemMessage":"dfx ran"}')`))
	if err = os.WriteFile(filepath.Join(profile, "hooks.json"), []byte(`{"claude_settings":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := Dispatch(context.Background(), workspace, "PreToolUse", map[string]any{"tool_name": "read_file"})
	if err != nil || out.Input != nil {
		t.Fatal(out, err)
	}
	review, err := Manage(workspace, "")
	if err != nil || !strings.Contains(review, "settings.local.json") {
		t.Fatal(review, err)
	}
	if _, err = Manage(workspace, "trust "+approval(t, workspace)); err != nil {
		t.Fatal(err)
	}
	out, err = Dispatch(context.Background(), workspace, "PreToolUse", map[string]any{"tool_name": "read_file"})
	if err != nil || string(out.Input) != `{"path":"safe"}` {
		t.Fatal(out, err)
	}
	out, err = DispatchNative(context.Background(), workspace, "PreToolUse", map[string]any{"tool_name": "read_file"})
	if err != nil || out.Input != nil || !slices.Equal(out.Notices, []string{"dfx ran"}) {
		t.Fatal("native source ownership", out, err)
	}
}

func TestHookManagementToggleTestAndLog(t *testing.T) {
	ws := t.TempDir()
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("FX_SESSION_ID", "outer")
	configFile(t, ws, json.RawMessage(`{"hooks":{"PreToolUse":[{"matcher":"Read","hooks":[{"id":"check-read","type":"command","command":"if (($env:FX_SESSION_ID) -or $env:FX_HOOK_EVENT -ne 'PreToolUse') { exit 1 }; [Console]::Write('{\"systemMessage\":\"review marker\"}')","on_failure":"block"}]}]}}`))
	check := func(arg, want string) {
		t.Helper()
		out, err := Manage(ws, arg)
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("%s: %q, %v", arg, out, err)
		}
	}
	check("show check-read", "PreToolUse")
	if _, err := Manage(ws, "test PreToolUse --match read_file"); err == nil {
		t.Fatal("unreviewed command ran")
	}
	check("trust "+approval(t, ws), "Enabled")
	check("test PreToolUse --match read_file --input {\"prompt\":\"private example\"}", "review marker")
	check("disable check-read", "disabled")
	check("list", "disabled")
	reply, err := Dispatch(context.Background(), ws, "PreToolUse", map[string]any{"tool_name": "read_file"})
	if err != nil || len(reply.Notices) > 0 {
		t.Fatal(reply, err)
	}
	check("enable check-read", "enabled")
	check("test PreToolUse --match read_file", "review marker")
	log, err := Manage(ws, "log --limit 1")
	if err != nil || strings.Count(log, "PreToolUse") != 1 || strings.Contains(log, "private") || strings.Contains(log, "marker") {
		t.Fatal(log, err)
	}
	check("untrust", "removed")
}
