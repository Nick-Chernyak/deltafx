package ui

import (
	"deltafx/internal/engine"
	tea "github.com/charmbracelet/bubbletea"
)

type UndoPreview = engine.UndoPreview
type undoLoaded struct {
	id     string
	serial int
	change UndoPreview
	err    error
}

func (m *Model) startUndo(id string, t *thread, arg string) tea.Cmd {
	if arg != "" {
		t.status = "Use /undo to review the latest tracked file change."
		return nil
	}
	if m.act.UndoPreview == nil || m.act.Direct == nil {
		t.status = "File undo is unavailable."
		return nil
	}
	m.begin("cmd-wait")
	serial := m.dialog.serial
	return func() tea.Msg { change, err := m.act.UndoPreview(id); return undoLoaded{id, serial, change, err} }
}

func (m *Model) undoLoaded(v undoLoaded) tea.Cmd {
	if m.dialog.kind != "cmd-wait" || m.dialog.serial != v.serial {
		return nil
	}
	if v.err != nil {
		m.showOutput("/undo", v.err.Error())
		return nil
	}
	if v.change.ID == "" {
		m.showOutput("/undo", "Nothing to undo.")
		return nil
	}
	action := "Restore previous contents"
	if v.change.Created {
		action = "Remove the created file"
	}
	m.chooseSetting(v.id, ConfigOption{ID: "confirm-undo", Name: "Undo change to " + line(v.change.Path) + "?", Options: []engine.ConfigValue{
		{Value: "keep", Name: "Keep the file as it is"},
		{Value: v.change.ID, Name: action, Description: v.change.Path},
	}})
	return nil
}
