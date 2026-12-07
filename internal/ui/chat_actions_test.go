package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"testing"
)

func TestCopyOriginalTextAndDeleteSelectedID(t *testing.T) {
	var copied, deleted string
	m := testUI(Actions{CopyText: func(s string) error { copied = s; return nil }, DeleteChat: func(id string) (State, error) { deleted = id; return State{}, nil }})
	m.threads["one"].entries = []entry{{Message: Message{Role: "user", Text: "question"}}, {Message: Message{Role: "text", Text: "**result**\n\tline"}}}
	m.copyPicker("one")
	cmd := m.optionKey(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(cmd())
	if copied != "**result**\n\tline" {
		t.Fatalf("copied %q", copied)
	}
	m.confirmDelete("one")
	m.optionKey(tea.KeyMsg{Type: tea.KeyEnter})
	if deleted != "" {
		t.Fatal("deleted without confirmation")
	}
	m.optionKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m.dialog.kind != "" {
		t.Fatal("cancel failed")
	}
	m.confirmDelete("one")
	cmd = m.optionKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	_ = cmd()
	if deleted != "one" {
		t.Fatalf("deleted %q", deleted)
	}
}
