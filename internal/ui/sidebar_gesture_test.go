package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func sidebarPress(m *Model, x, row int) {
	m.Update(tea.MouseMsg{X: x, Y: sidebarFirstRow + row, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
}

func TestSidebarSwitchesChatsAcrossWholeRow(t *testing.T) {
	var selected []string
	m := testUI(Actions{Select: func(workspace, chat string) error {
		selected = append(selected, workspace+"/"+chat)
		return nil
	}})
	m.Update(tea.WindowSizeMsg{Width: 96, Height: 20})
	m.record(Event{ChatID: "one", Kind: "text", Text: "Transcript one"})
	m.record(Event{ChatID: "two", Kind: "text", Text: "Transcript two"})
	for _, step := range []struct {
		x, row int
		chat   string
	}{{m.railWidth() - 1, 2, "two"}, {0, 1, "one"}} {
		sidebarPress(m, step.x, step.row)
		target := m.navItems()[m.nav.cursor].target(m.state)
		if !m.nav.focus || m.dialog.kind != "" || target != (tabRef{"A", step.chat}) ||
			activeChat(m.workspace()).ID != step.chat || !strings.Contains(ansi.Strip(m.View()), "Transcript "+step.chat) {
			t.Fatalf("row click did not focus and open %q: %s", step.chat, m.View())
		}
	}
	if strings.Join(selected, ",") != "A/two,A/one" {
		t.Fatal(selected)
	}
}

func TestSidebarDelayedClickOnVisibleName(t *testing.T) {
	m := testUI(Actions{})
	m.Update(tea.WindowSizeMsg{Width: 96, Height: 20})
	now := time.Unix(100, 0)
	m.clock = func() time.Time { return now }
	delayed := doubleClickInterval() + time.Millisecond
	click := func(after time.Duration, x int) {
		now = now.Add(after)
		sidebarPress(m, x, 2)
	}
	// The first press selects, even on a previously active chat. Quick
	// repeats, the trailing status, and padding should never open an editor.
	click(0, 6)
	click(doubleClickInterval(), 6)
	if m.inlineRename() {
		t.Fatal("double click began a rename")
	}
	for _, x := range []int{m.railWidth() - 2, 9, 5} {
		click(delayed, x)
		if m.inlineRename() || m.workspace().ActiveChat != "two" {
			t.Fatalf("click at column %d should only select the chat", x)
		}
	}
	click(delayed, 8)
	if !m.inlineRename() || m.dialog.rename.target != (tabRef{"A", "two"}) || !m.dialog.rename.selected {
		t.Fatal("delayed click on final visible letter should edit the whole name")
	}
}

func TestSidebarWorkspaceSelectionSurvivesActivationAndRefresh(t *testing.T) {
	m := testUI(Actions{})
	m.Update(tea.WindowSizeMsg{Width: 96, Height: 20})
	now := time.Unix(100, 0)
	m.clock = func() time.Time { return now }
	sidebarPress(m, 4, 4)
	want := tabRef{"B", ""}
	if target := m.navItems()[m.nav.cursor].target(m.state); target != want || m.workspace().ID != "B" || !m.nav.focus {
		t.Fatal("workspace activation displaced its selected row", target)
	}
	s := testUI(Actions{}).state
	s.ActiveWorkspace = "B"
	s.Workspaces[0].Chats = append(s.Workspaces[0].Chats, Chat{ID: "added", Title: "Extra"})
	m.apply(s)
	if target := m.navItems()[m.nav.cursor].target(m.state); target != want {
		t.Fatal("refresh displaced the selected workspace", target)
	}
	now = now.Add(doubleClickInterval() + time.Millisecond)
	sidebarPress(m, 2, 5)
	if !m.nav.folded["B"] || m.dialog.kind != "" || !m.nav.focus {
		t.Fatal("delayed disclosure click must fold and focus the group")
	}
	now = now.Add(doubleClickInterval() + time.Millisecond)
	sidebarPress(m, 4, 5)
	if !m.inlineRename() || m.dialog.rename.target != want || string(m.dialog.input.text) != "beta" {
		t.Fatal("delayed click should edit the folded workspace")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if !m.nav.focus || m.state.Workspaces[1].Path != "beta" || !m.nav.folded["B"] {
		t.Fatal("cancel lost workspace path or selection")
	}
}

func TestSidebarKeyboardSelectionArmsNameClick(t *testing.T) {
	m := testUI(Actions{})
	m.Update(tea.WindowSizeMsg{Width: 96, Height: 20})
	now := time.Unix(100, 0)
	m.clock = func() time.Time { return now }
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlN})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	now = now.Add(doubleClickInterval() + time.Millisecond)
	sidebarPress(m, 6, 2)
	if !m.inlineRename() || m.dialog.rename.target != (tabRef{"A", "two"}) || m.workspace().ActiveChat != "one" {
		t.Fatal("delayed click should edit the arrow-selected row without switching the conversation")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.nav.focus || m.workspace().ActiveChat != "two" {
		t.Fatal("Enter should open the arrow-selected chat and keep focus")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyF2})
	if !m.inlineRename() || m.dialog.rename.target != (tabRef{"A", "two"}) {
		t.Fatal("F2 should edit the opened chat")
	}
}

func TestSidebarInterruptedClickStartsNewSelection(t *testing.T) {
	for _, tc := range []struct {
		name      string
		interrupt func(*Model)
	}{
		{"another row", func(m *Model) { sidebarPress(m, 6, 1) }},
		{"spacer", func(m *Model) { sidebarPress(m, 6, 3) }},
		{"leave tree", func(m *Model) { m.Update(tea.KeyMsg{Type: tea.KeyEsc}) }},
		{"window focus", func(m *Model) { m.Update(tea.BlurMsg{}); m.Update(tea.FocusMsg{}) }},
		{"dialog", func(m *Model) {
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
			m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := testUI(Actions{})
			m.Update(tea.WindowSizeMsg{Width: 96, Height: 20})
			now := time.Unix(100, 0)
			m.clock = func() time.Time { return now }
			sidebarPress(m, 6, 2)
			tc.interrupt(m)
			now = now.Add(doubleClickInterval() + time.Millisecond)
			sidebarPress(m, 6, 2)
			if m.dialog.kind != "" || !m.nav.focus || m.workspace().ActiveChat != "two" {
				t.Fatal("stale click was treated as a rename")
			}
		})
	}
}
