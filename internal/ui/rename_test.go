package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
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
	if !m.inlineRename() || m.railWidth() != 18 || !strings.Contains(m.View(), "unsent") || !m.dialog.rename.selected || string(m.dialog.input.text) != "Three" {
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

func TestInlineNameViewportAndSelection(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
	m := testUI(Actions{})
	m.width, m.height = 41, 16
	m.threads["two"].draft.insert("unsent")
	item := navItem{wi: 0, ci: 1}
	m.beginSidebarRename(item.target(m.state))
	row := func() string { return ansi.Strip(m.sidebarItem(item, m.railWidth(), false)) }
	if got := row(); !strings.Contains(got, "[Two]") || ansi.StringWidth(got) != 18 || ansi.Cut(got, 16, 17) != "*" {
		t.Fatal(got)
	}
	m.Update(pathPaste{serial: m.dialog.serial, text: "Длинное имя 界e\u0301👩‍💻"})
	caret := oneCellGlyph("▏", "|")
	if got := row(); !strings.Contains(got, "界e\u0301👩‍💻"+caret) || strings.Contains(got, "Длинное") || ansi.StringWidth(got) != 18 {
		t.Fatal(got)
	}
	key := func(k tea.KeyType) { m.key(tea.KeyMsg{Type: k}) }
	key(tea.KeyLeft)
	if !strings.Contains(row(), "e\u0301"+caret+"👩‍💻") || !strings.HasSuffix(string(m.dialog.input.text[:m.dialog.input.pos]), "e\u0301") {
		t.Fatal(row(), m.dialog.input)
	}
	key(tea.KeyDelete)
	key(tea.KeyBackspace)
	if got := string(m.dialog.input.text); got != "Длинное имя 界" {
		t.Fatalf("editing split a grapheme: %q", got)
	}
	key(tea.KeyHome)
	if got := row(); !strings.Contains(got, caret+"Длинное") || ansi.StringWidth(got) != 18 {
		t.Fatal(got)
	}
	key(tea.KeyCtrlA)
	key(tea.KeyDelete)
	key(tea.KeyEnter)
	m.width = 32
	if got := ansi.Strip(m.View()); m.railWidth() != m.width || !strings.Contains(got, "Enter a name") || !strings.Contains(got, "Esc cancel") || !strings.Contains(got, caret) {
		t.Fatal(got)
	}
	key(tea.KeyEsc)
	if !m.nav.focus || m.navItems()[m.nav.cursor] != item || activeChat(m.workspace()).ID != "one" {
		t.Fatal(m.nav, m.state)
	}
}

func TestRemovedInlineTargetAndLateSave(t *testing.T) {
	m := testUI(Actions{})
	m.width, m.height = 100, 16
	m.beginSidebarRename(tabRef{"B", "three"})
	serial := m.dialog.serial
	m.apply(State{WorkspaceSwitcher: true, ActiveWorkspace: "A", Workspaces: m.state.Workspaces[:1]})
	m.renamed(renameResult{serial: serial, err: errors.New("late save")})
	if m.inlineRename() || m.dialog.kind != "" || !m.nav.focus || strings.Contains(m.View(), "late save") {
		t.Fatal(m.View())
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
