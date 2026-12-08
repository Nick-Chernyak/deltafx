package engine

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// An opt-in, single user turn with the installed Claude CLI. The prompt does
// not name the help tool or any commands that could give away the answer.
func TestLiveClaudeDiscoversChatCapabilities(t *testing.T) {
	if os.Getenv("DFX_LIVE_CAPABILITIES") != "1" {
		t.Skip("set DFX_LIVE_CAPABILITIES=1 for one signed-in Claude turn")
	}
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	c, err := Open(ctx, "claude", t.TempDir(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.j.Native == nil {
		t.Fatal("expected native Claude Code")
	}
	c.j.Model, c.j.Effort = "sonnet", "low"
	if _, err := c.Configure(ctx, "mode", "read-only"); err != nil {
		t.Fatal(err)
	}
	if err := c.Prompt(ctx, "Что ты умеешь в этом чате dfx? Коротко, с примерами команд и с учётом моих текущих разрешений.", nil); err != nil {
		t.Fatal(err)
	}
	var answer string
	var retrieved bool
	for _, m := range c.j.Messages {
		if m.Role == "tool" && strings.HasSuffix(m.Name, "dfx_help") && m.Outcome != "failed" && strings.Contains(m.Text, "read-only") {
			retrieved = true
		}
		if m.Role == "assistant" && m.Text != "" {
			answer = m.Text
		}
	}
	t.Log(answer)
	lower := strings.ToLower(answer)
	if !retrieved || !strings.Contains(answer, "/") || (!strings.Contains(lower, "чтен") && !strings.Contains(lower, "read-only")) {
		t.Fatal("expected Claude to retrieve current capabilities and describe read-only access and dfx commands")
	}
}
