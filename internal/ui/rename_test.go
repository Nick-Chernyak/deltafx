package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestRenameInSidebarKeepsTargetFocusAndDraft(t *testing.T) {
	m := testUI(Actions{})
	m.width, m.height = 55, 16
	thread := m.threads["one"]
	thread.draft.insert("unsent")
	var calls int
	m.act.Rename = func(wid, cid, title string) (State, error) {
		calls++
		if wid != "B" || cid != "three" || title != "Ёжики 🦔" {
			t.Fatalf("unexpected rename %q %q %q", wid, cid, title)
		}
		if calls == 1 {
			return State{}, errors.New("chat is busy")
		}
		saved := testUI(Actions{}).state
		saved.Workspaces[1].Chats[0].Title = title
		return saved, nil
	}
	key := func(k tea.KeyType) tea.Cmd { return m.key(tea.KeyMsg{Type: k}) }
	key(tea.KeyCtrlN)
	key(tea.KeyEnd)
	key(tea.KeyF2)
	if !strings.Contains(m.View(), "Rename chat") || !m.dialog.rename.selected || string(m.dialog.input.text) != "Three" {
		t.Fatal(m.View())
	}
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Paste: true, Runes: []rune("Ёжики 🦔")})
	m.Update(key(tea.KeyEnter)())
	if !strings.Contains(m.View(), "chat is busy") || string(m.dialog.input.text) != "Ёжики 🦔" {
		t.Fatal("failed save lost input", m.View())
	}
	cmd := key(tea.KeyEnter)
	if key(tea.KeyEnter) != nil {
		t.Fatal("duplicate save")
	}
	// A tab update can arrive while the rename request is in flight.
	updated := testUI(Actions{}).state
	updated.Workspaces[0].Chats = append(updated.Workspaces[0].Chats, Chat{ID: "extra", Title: "Extra"})
	m.apply(updated)
	m.Update(cmd())
	selected := m.navItems()[m.nav.cursor].target(m.state)
	if selected != (tabRef{"B", "three"}) || m.dialog.kind != "" || !m.nav.focus || m.workspace().ID != "A" || m.workspace().ActiveChat != "one" {
		t.Fatal("lost navigator focus or switched away", m.nav, m.state)
	}
	if string(thread.draft.text) != "unsent" || m.threads["extra"] == nil || !strings.Contains(m.View(), "Ёжики 🦔") {
		t.Fatal("rename lost concurrent state or draft", m.View())
	}
}

func TestWorkspaceNameEditorAndAlias(t *testing.T) {
	m := testUI(Actions{})
	m.width, m.height = 120, 25
	w := m.workspace()
	w.Path = `C:\dev\beta`
	original := w.Path
	m.key(tea.KeyMsg{Type: tea.KeyCtrlN})
	m.key(tea.KeyMsg{Type: tea.KeyHome})
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	m.key(tea.KeyMsg{Type: tea.KeyRight})
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" QA")})
	if string(m.dialog.input.text) != "beta QA" {
		t.Fatal("could not edit the existing basename", m.dialog.input)
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if !m.nav.focus || w.Title != "" || w.Path != original {
		t.Fatal("cancelled rename changed workspace")
	}
	m.key(tea.KeyMsg{Type: tea.KeyF2})
	m.key(tea.KeyMsg{Type: tea.KeyBackspace})
	if cmd := m.key(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil || m.dialog.kind != "rename" || !strings.Contains(m.View(), "Enter a name") {
		t.Fatal("blank title accepted")
	}
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("β lab")})
	m.act.Rename = func(wid, cid, title string) (State, error) {
		if wid != "A" || cid != "" || title != "β lab" {
			t.Fatal(wid, cid, title)
		}
		s := testUI(Actions{}).state
		s.Workspaces[0].Title = title
		return s, nil
	}
	m.Update(m.key(tea.KeyMsg{Type: tea.KeyEnter})())
	if w.Path != original || !strings.Contains(ansi.Strip(m.header(w, activeChat(w), m.threads["one"], false)), "β lab") {
		t.Fatalf("path or header after rename: %+v", w)
	}
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	if view := ansi.Strip(m.View()); !strings.Contains(view, original) || !strings.Contains(view, "β lab") {
		t.Fatal(view)
	}
}
