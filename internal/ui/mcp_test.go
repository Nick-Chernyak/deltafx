package ui

import (
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"deltafx/internal/mcp"
)

func TestMCPKeyboardFormAndExplicitTrust(t *testing.T) {
	var argv []string
	m := testUI(Actions{MCPCommand: func(workspace string, args []string) (*exec.Cmd, error) {
		if workspace != "A" {
			t.Fatal(workspace)
		}
		argv = slices.Clone(args)
		return nil, errors.New("captured command")
	}})
	m.mcpCommand("add")
	m.mcpKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("local")})
	m.mcpKey(tea.KeyMsg{Type: tea.KeyTab})
	m.mcpKey(tea.KeyMsg{Type: tea.KeyRight})
	m.mcpKey(tea.KeyMsg{Type: tea.KeyTab})
	m.mcpKey(tea.KeyMsg{Type: tea.KeyTab})
	m.mcpKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(`"C:\local tools\server.exe" --ready`)})
	cmd := m.mcpKey(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("missing add command")
	}
	cmd()
	if !slices.Equal(argv, []string{"add", "--project", "local", "--", `C:\local tools\server.exe`, "--ready"}) {
		t.Fatal(argv)
	}
	m.dialog.kind = "mcp-list"
	m.mcp.servers = []mcp.Server{{Name: "local", Source: "project", Target: "server.exe --ready", Digest: "reviewed-hash"}}
	m.mcpKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	if m.dialog.kind != "mcp-confirm" || !strings.Contains(strings.Join(m.mcpPanel(), "\n"), "server.exe --ready") {
		t.Fatal("approval must show its target")
	}
	cmd = m.mcpKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if cmd == nil {
		t.Fatal("missing approval command")
	}
	cmd()
	if !slices.Equal(argv, []string{"approve", "local", "--fingerprint", "reviewed-hash"}) {
		t.Fatal(argv)
	}
}
