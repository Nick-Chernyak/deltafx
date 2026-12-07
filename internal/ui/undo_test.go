package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestUndoShowsPathAndRequiresAffirmativeConfirmation(t *testing.T) {
	calls := 0
	m := testUI(Actions{UndoPreview: func(string) (UndoPreview, error) {
		return UndoPreview{ID: "the-operation", Path: "src/config.go", Created: true}, nil
	}, Direct: func(id, name, token string) (string, error) {
		calls++
		if id != "one" || name != "undo" || token != "the-operation" {
			t.Fatal(id, name, token)
		}
		return "Removed src/config.go", nil
	}})
	open := func() {
		t.Helper()
		cmd := m.startUndo("one", m.threads["one"], "")
		if cmd == nil {
			t.Fatal("missing async preview")
		}
		m.Update(cmd())
		if m.dialog.kind != "config-choice" || !strings.Contains(m.configView.option.Name, "src/config.go") {
			t.Fatal(m.dialog.kind)
		}
	}
	open()
	if cmd := m.optionKey(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil || calls != 0 {
		t.Fatal("default Enter changed a file")
	}
	open()
	m.optionKey(tea.KeyMsg{Type: tea.KeyDown})
	cmd := m.optionKey(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("missing undo execution")
	}
	m.Update(cmd())
	if calls != 1 {
		t.Fatal(calls)
	}
}
