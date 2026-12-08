package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestShellGitSearchAndTagOutcomes(t *testing.T) {
	dir := testWorkspace(t)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "empty.gitconfig"))
	t.Setenv("LC_ALL", "C")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s (%v)", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--quiet")
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte("{\"name\":\"fixture\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "package.json")

	// A tag stream larger than the pipe buffer lets Select-Object stop Git
	// while it is still writing. Packed refs avoid creating thousands of files.
	blob := git("rev-parse", ":package.json")
	var refs strings.Builder
	refs.WriteString("# pack-refs with: sorted\n")
	for i := 0; i < 5002; i++ {
		fmt.Fprintf(&refs, "%s refs/tags/fixture-%04d\n", blob, i)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "packed-refs"), []byte(refs.String()), 0600); err != nil {
		t.Fatal(err)
	}
	c := openTestChat(t, dir, "", nil)
	if _, err := c.Configure(t.Context(), "mode", "always"); err != nil {
		t.Fatal(err)
	}
	shell := func(t *testing.T, args map[string]any) conversation.Message {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		call := conversation.Call{ID: makeID(), Name: "shell", Arguments: raw}
		out, err := c.performTool(t.Context(), call, map[string]bool{"shell": true}, nil)
		return toolResultMessage(call, out, err, 1)
	}

	t.Run("final grep miss after earlier output survives polling", func(t *testing.T) {
		msg := shell(t, map[string]any{
			"command":       "Start-Sleep -Milliseconds 250; git grep fixture -- package.json; git grep absent -- package.json",
			"yield_time_ms": 0,
		})
		if !strings.Contains(msg.Text, "running") || nativeMCPResult(msg).IsError {
			t.Fatal("expected a running shell session", msg.Text)
		}
		id := strings.Fields(msg.Text)[0]
		result := shell(t, map[string]any{"action": "interact", "session_id": id, "yield_time_ms": 30000})
		text := strings.ToLower(msg.Text + "\n" + result.Text)
		if nativeMCPResult(result).IsError || !strings.Contains(text, "no matches") || !strings.Contains(text, "package.json:") {
			t.Fatalf("search result %s: %s", result.Outcome, text)
		}
	})
	t.Run("grep miss followed by successful git tag", func(t *testing.T) {
		msg := shell(t, map[string]any{"command": "git grep absent -- package.json; git tag --list 'fixture-0024'"})
		if nativeMCPResult(msg).IsError || !strings.Contains(msg.Text, "fixture-0024") {
			t.Fatal(msg.Outcome, msg.Text)
		}
	})
	t.Run("limited tag listing", func(t *testing.T) {
		msg := shell(t, map[string]any{"command": "git tag --list | Select-Object -First 25"})
		var tags []string
		for _, line := range strings.Split(msg.Text, "\n") {
			if strings.HasPrefix(line, "fixture-") {
				tags = append(tags, line)
			}
		}
		if nativeMCPResult(msg).IsError || len(tags) != 25 || tags[0] != "fixture-0000" || tags[24] != "fixture-0024" {
			t.Fatal(msg.Outcome, msg.Text)
		}
	})
	t.Run("git error keeps diagnostics", func(t *testing.T) {
		msg := shell(t, map[string]any{"command": "git grep -e '[' -- package.json"})
		header, _, _ := strings.Cut(msg.Text, "\n")
		if !nativeMCPResult(msg).IsError || !strings.Contains(header, "exit status 128") || !strings.Contains(msg.Text, "fatal:") || strings.Contains(strings.ToLower(msg.Text), "no matches") {
			t.Fatal(msg.Outcome, msg.Text)
		}
	})
	t.Run("a tag listing error survives the preview", func(t *testing.T) {
		msg := shell(t, map[string]any{"command": "git -C no-such-folder tag --list | Select-Object -First 25"})
		if !nativeMCPResult(msg).IsError || !strings.Contains(msg.Text, "fatal:") {
			t.Fatal(msg.Outcome, msg.Text)
		}
	})
	t.Run("unrelated exit one stays an error", func(t *testing.T) {
		msg := shell(t, map[string]any{"command": "Write-Output 'command diagnostics'; exit 1"})
		if !nativeMCPResult(msg).IsError || !strings.Contains(msg.Text, "command diagnostics") {
			t.Fatal(msg.Outcome, msg.Text)
		}
	})
}
