package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestDefaultSidebarStartsAtChatRootsAndScrollsToTheLastChat(t *testing.T) {
	s := sidebarFamily()
	s.WorkspaceSwitcher = false
	for i := 1; i <= 30; i++ {
		id := fmt.Sprintf("Extra %d", i)
		w := &s.Workspaces[0]
		w.Chats = append(w.Chats, Chat{ID: id, Title: id})
	}
	s.Workspaces = append([]Workspace{{ID: "elsewhere", Title: "Other folder"}}, s.Workspaces...)
	m := New(s, Actions{})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	width := m.railWidth()
	read := func(y int) string { return ansi.Strip(m.sidebarRows(width)[y]) }
	if strings.TrimSpace(read(sidebarLabelRow)) != "Chats" || !strings.Contains(read(sidebarFirstRow), "Parent") || !strings.Contains(read(sidebarFirstRow+1), "Child") {
		t.Fatal(m.View())
	}
	if view := ansi.Strip(m.View()); strings.Contains(view, "project") || strings.Contains(view, "Other folder") || strings.Contains(view, "workspaces") {
		t.Fatalf("folder leaked into the default sidebar or title:\n%s", view)
	}
	click := func(x, y int) {
		m.navMouse(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: x, Y: y})
	}
	click(width-2, sidebarLabelRow)
	if m.dialog.kind != "" {
		t.Fatal("folder button opened from the chat heading")
	}
	click(2, sidebarFirstRow)
	if strings.Contains(read(sidebarFirstRow+1), "Child") {
		t.Fatal("first root's disclosure failed to fold its children")
	}
	click(2, sidebarFirstRow)
	if !strings.Contains(read(sidebarFirstRow+1), "Child") {
		t.Fatal("first root's disclosure failed to reopen its children")
	}
	m.navKey(tea.KeyMsg{Type: tea.KeyEnd})
	last := sidebarFirstRow + m.navCapacity() - 1
	if !strings.Contains(read(last), "Extra 30") {
		t.Fatalf("offset %d: last chat missing from %q", m.nav.offset, read(last))
	}
	click(5, last)
	if m.workspace().ActiveChat != "Extra 30" {
		t.Fatal("scrolled row selected", m.workspace().ActiveChat)
	}
}

func TestDefaultModeHidesWorkspaceCommandsAndOnlyClosesChats(t *testing.T) {
	s := sidebarFamily()
	s.WorkspaceSwitcher = false
	closed := ""
	m := New(s, Actions{CloseTab: func(w, c string) (State, error) {
		closed = w + "/" + c
		return s, nil
	}})
	chat := activeChat(m.workspace())
	th := m.threads[chat.ID]
	for _, name := range []string{"workspace", "project"} {
		if _, ok := m.lookupCommand(name); ok || len(m.filterCommands(name, true)) > 0 {
			t.Fatal("hidden command or alias is selectable", name)
		}
		setDraft(th, "/"+name+" add somewhere")
		m.key(tea.KeyMsg{Type: tea.KeyEnter})
		if !strings.Contains(th.status, "Unknown command") || m.dialog.kind != "" {
			t.Fatal(name, th.status, m.dialog.kind)
		}
	}
	setDraft(th, "")
	for _, key := range []tea.KeyMsg{{Type: tea.KeyCtrlO}, {Type: tea.KeyCtrlB}, {Type: tea.KeyF6}, {Type: tea.KeyRight, Alt: true}, {Type: tea.KeyLeft, Alt: true}} {
		if cmd := m.key(key); cmd != nil || m.dialog.kind != "" || m.workspace().ID != "w" {
			t.Fatal("workspace shortcut still active", key.String())
		}
	}
	m.key(tea.KeyMsg{Type: tea.KeyF1})
	if help := strings.ToLower(strings.Join(m.panel(), "\n")); strings.Contains(help, "workspace") || strings.Contains(help, "ctrl+o") || !strings.Contains(help, "tree branch") {
		t.Fatal(help)
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	m.key(tea.KeyMsg{Type: tea.KeyCtrlK})
	if m.dialog.kind != "close-confirm" || strings.Contains(strings.Join(m.panel(), "\n"), "Workspace") {
		t.Fatal("expected confirmation for the active chat")
	}
	confirm := m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if confirm == nil {
		t.Fatal("confirmation did not close the active chat")
	}
	confirm()
	if closed != "w/p" {
		t.Fatal("unexpected close target", closed)
	}
}
