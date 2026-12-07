package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestSkillsPickerUsesDraftAndRemovesOnlyAfterConfirmation(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DFX_HOME", filepath.Join(home, "fx-profile"))
	m := testUI(Actions{})
	m.state.Workspaces[0].Path = project
	cmd := m.skillsCommand("create tidy")
	if cmd == nil {
		t.Fatal("missing creation action")
	}
	m.Update(cmd())
	if len(m.skills.items) != 1 || m.skills.items[0].Name != "tidy" {
		t.Fatal(m.skills)
	}
	m.skillsKey(tea.KeyMsg{Type: tea.KeyEnter})
	if got := string(m.threads["one"].draft.text); got != "$tidy " {
		t.Fatal(got)
	}
	file := filepath.Join(home, "fx-profile", "skills", "tidy", "SKILL.md")
	m.skillsCommand("remove tidy")
	if _, err := os.Stat(file); err != nil {
		t.Fatal("removed without confirmation", err)
	}
	if m.dialog.kind != "skill-confirm" {
		t.Fatal(m.dialog.kind)
	}
	cmd = m.skillsKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if cmd == nil {
		t.Fatal("missing confirmed removal action")
	}
	m.Update(cmd())
	if !strings.Contains(m.skills.notice, "Removed tidy") {
		t.Fatal(m.skills.notice)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
