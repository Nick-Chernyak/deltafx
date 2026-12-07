package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"deltafx/internal/mods"
)

func TestUpstreamModStdioFixture(t *testing.T) {
	if _, err := exec.LookPath("bun"); err != nil {
		t.Skip("the upstream fixture requires Bun")
	}
	p, w, src := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("DFX_HOME", p)
	t.Cleanup(mods.Close)
	t.Cleanup(Close)
	t.Setenv("DFX_MOD_TEST_NAME", "reviewed")
	m := `{"name":"alpha","version":"1.0.0","mcp":{"probe":{"command":["bun","fx-fixture.ts"],"env":{"FIXTURE_NAME":"${DFX_MOD_TEST_NAME:-fallback}"},"shared":false}}}`
	fixture, err := os.ReadFile("testdata/fx-mod-stdio.ts")
	if err != nil {
		t.Fatal(err)
	}
	for f, b := range map[string][]byte{"mod.json": []byte(m), "version.txt": []byte("pinned-v1"), "fx-fixture.ts": fixture} {
		if e := os.WriteFile(filepath.Join(src, f), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	ctx := WithSession(context.Background(), "alpha-chat")
	run := func(args ...string) {
		t.Helper()
		if _, e := mods.Run(ctx, w, args, nil); e != nil {
			t.Fatal(e)
		}
	}
	run("add", src, "--yes")
	tools, err := Tools(ctx, w)
	if err != nil || !slices.ContainsFunc(tools, func(t Tool) bool { return t.Name == "mcp__probe__echo" }) {
		t.Fatal(tools, err)
	}
	result, err := Call(ctx, w, "mcp__probe__echo", json.RawMessage(`{}`))
	if err != nil || !strings.Contains(result.Text, "ECHO reviewed pinned-v1") {
		t.Fatal(result, err)
	}
	other := WithSession(context.Background(), "second-chat")
	if _, e := Call(other, w, "mcp__probe__echo", json.RawMessage(`{}`)); e == nil {
		t.Fatal("reused a private server across chats")
	}
	if err = os.WriteFile(filepath.Join(src, "version.txt"), []byte("pinned-v2"), 0600); err != nil {
		t.Fatal(err)
	}
	run("update", "alpha", "--yes")
	if _, e := Call(ctx, w, "mcp__probe__echo", json.RawMessage(`{}`)); e == nil {
		t.Fatal("reused stale declaration")
	}
	if _, err = Tools(ctx, w); err != nil {
		t.Fatal(err)
	}
	result, err = Call(ctx, w, "mcp__probe__echo", json.RawMessage(`{}`))
	if err != nil || !strings.Contains(result.Text, "pinned-v2") {
		t.Fatal(result, err)
	}
	run("disable", "alpha")
	if _, e := Call(ctx, w, "mcp__probe__echo", json.RawMessage(`{}`)); e == nil {
		t.Fatal("disabled mod executed")
	}
}

func TestModMCPPrecedenceAndRequired(t *testing.T) {
	w := t.TempDir()
	t.Setenv("DFX_HOME", t.TempDir())
	t.Cleanup(mods.Close)
	t.Cleanup(Close)
	s, err := resolve(w)
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		if _, err := mods.Run(context.Background(), w, args, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"alpha", "beta"} {
		d := t.TempDir()
		data := fmt.Sprintf(`{"name":"%s","version":"1","mcp":{"only":{"command":"dfx-mcp-missing-001.exe","required":true,"restart_limit":0}}}`, n)
		if err := os.WriteFile(filepath.Join(d, "mod.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		run("add", d, "--yes")
	}
	project := entry{Server: Server{Name: "only", Source: "project", Status: "configured"}}
	profile := entry{Server: Server{Name: "only", Source: "profile", Status: "configured"}}
	rows, err := addModEntries([]entry{project})
	if err != nil || len(rows) != 3 || rows[0].Status != "mod_name_conflict" || rows[1].Status != "mod_name_conflict" || rows[2].Source != "project" || rows[2].Status != "configured" {
		t.Fatal(rows, err)
	}
	run("disable", "alpha")
	rows, err = addModEntries([]entry{project})
	if err != nil || rows[0].Status != "configured" || rows[1].Status != "shadowed_by_mod" {
		t.Fatal(rows, err)
	}
	rows, err = addModEntries([]entry{project, profile})
	if err != nil || rows[0].Source != "profile" || rows[1].Status != "shadowed_by_profile" || rows[2].Status != "shadowed_by_profile" {
		t.Fatal(rows, err)
	}
	shared := rows[1]
	if modConnection(context.Background(), s, shared) != modConnection(context.Background(), scope{workspace: t.TempDir(), profile: s.profile}, shared) {
		t.Fatal("shared mod starts a duplicate process across workspaces")
	}
	if _, err = Tools(context.Background(), s.workspace); !errors.Is(err, ErrRequiredServer) {
		t.Fatal(err)
	}
	if _, err = ServersFor(context.Background(), s.workspace, nil); !errors.Is(err, ErrRequiredServer) {
		t.Fatal("required server was advertised without being ready", err)
	}
}
