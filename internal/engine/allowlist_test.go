package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"deltafx/internal/conversation"
)

func TestAllowlistScopeRevocationAndRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DFX_HOME", home)
	a, b := t.TempDir(), t.TempDir()
	cmd := conversation.Call{Name: "shell", Arguments: json.RawMessage(`{"command":"go test ./...","action":"run"}`)}
	errMsg := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	run := func(dir, op string) string { s, err := ManageAllowlist(dir, op); errMsg(err); return s }
	can := func(dir string, want bool) {
		scope, err := allowScope(dir)
		errMsg(err)
		r, err := exactRule(scope, cmd)
		errMsg(err)
		got, err := isAllowed(r)
		errMsg(err)
		if got != want {
			t.Fatalf("allowed %t, wanted %t", got, want)
		}
	}
	rule := run(a, `add command "go test ./..."`)
	if !strings.Contains(rule, `"action":"run"`) {
		t.Fatal(rule)
	}
	can(a, true)
	can(b, false)
	scope, err := allowScope(a)
	errMsg(err)
	r, err := exactRule(scope, cmd)
	errMsg(err)
	if ls := run(a, "view workspace"); !strings.Contains(ls, r.id()) || !strings.Contains(ls, r.Arguments) {
		t.Fatal(ls)
	}
	run(a, "remove "+r.id())
	can(a, false)
	run(a, "global add command go test ./...")
	can(b, true)
	run(b, "reset all")
	can(b, true)
	run(b, "global reset commands")
	can(a, false)
}

func TestAllowlistApprovalBindsEveryArgument(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	dir := t.TempDir()
	var client *Client
	asks := 0
	choice := "allow-workspace"
	rememberable := true
	client = &Client{interactive: true, j: journal{Summary: Summary{Workspace: dir}}, emit: func(ev Event) {
		if ev.Kind != "permission" {
			return
		}
		asks++
		if !strings.Contains(ev.Text, `"path"`) {
			t.Error("missing exact arguments")
		}
		offered := false
		for _, o := range ev.Options {
			offered = offered || o.ID == "allow-workspace"
		}
		if offered != rememberable {
			t.Fatalf("persistent option available %t", offered)
		}
		if !offered {
			if err := client.Answer(ev.RequestID, "allow-workspace"); err == nil {
				t.Fatal("accepted a hidden option")
			}
		}
		if err := client.Answer(ev.RequestID, choice); err != nil {
			t.Fatal(err)
		}
	}}
	call := conversation.Call{Name: "write_file", Arguments: json.RawMessage(`{"path":"a.txt","content":"alpha"}`)}
	ctx := context.Background()
	if err := client.approve(ctx, call); err != nil {
		t.Fatal(err)
	}
	call.Arguments = json.RawMessage(`{ "content":"alpha", "path": "a.txt" }`)
	if err := client.approve(ctx, call); err != nil || asks != 1 {
		t.Fatalf("did not reuse exact rule: %d %v", asks, err)
	}
	choice = "deny"
	for _, input := range []string{`{"path":"b.txt","content":"alpha"}`, `{"path":"a.txt","content":"beta"}`} {
		call.Arguments = json.RawMessage(input)
		if err := client.approve(ctx, call); err == nil {
			t.Error("accepted a different call")
		}
	}
	rememberable = false
	call.Name = "web_search"
	if err := client.approve(ctx, call); err == nil || asks != 4 {
		t.Fatalf("external review skipped: %d %v", asks, err)
	}
	client.j.Mode = "read-only"
	call.Name = "write_file"
	call.Arguments = json.RawMessage(`{"path":"a.txt","content":"alpha"}`)
	if _, err := client.performTool(ctx, call, map[string]bool{"write_file": true}, nil); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("read-only gate %v", err)
	}
}
func TestAllowlistRejectsUnboundTargetsAndCorruption(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "profile")
	t.Setenv("DFX_HOME", home)
	for _, cmd := range []string{`add tool shell {"action":"interact","command":"whoami"}`, `add tool shell {"action":"run","command":"dir","cwd":"other"}`, `add tool shell {"action":"run","command":"dir","tty":true}`, `add tool write_file {"path":"../other","content":"x"}`, `add tool write_file {"path":"a","content":"x","extra":"y"}`, `add tool mcp__server {"tool":"exec"}`, `add tool web_search {"query":"secrets"}`, `add tool write_file`, `add url file:///something`} {
		if _, err := ManageAllowlist(dir, cmd); err == nil {
			t.Fatal(cmd)
		}
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	call := conversation.Call{Name: "write_file", Arguments: json.RawMessage(`{"path":"profile/allowlist.json","content":"{}"}`)}
	if _, err := applyWrite(context.Background(), dir, call, nil); err == nil || !strings.Contains(err.Error(), "/allowlist") {
		t.Fatalf("store was writable via model file tool: %v", err)
	}
	path, _ := allowPath()
	if err := os.WriteFile(path, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ManageAllowlist(dir, "add command go test"); err == nil {
		t.Fatal("corrupt store overwritten")
	}
	if b, _ := os.ReadFile(path); string(b) != "{broken" {
		t.Fatal("corrupt store changed")
	}
}
func TestAllowlistConcurrentChanges(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	d := t.TempDir()
	var wg sync.WaitGroup
	for _, cmd := range []string{"dir", "pwd", "go version", "go env GOPATH"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := ManageAllowlist(d, "add command "+cmd); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	p, _ := allowPath()
	f, err := readRules(p)
	if err != nil || len(f.Rules) != 4 {
		t.Fatalf("%d rules, %v", len(f.Rules), err)
	}
}
