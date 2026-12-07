package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestLeftNavigatorMouseKeyboardAndNarrowDrawer(t *testing.T) {
	m := testUI(Actions{})
	m.Update(tea.WindowSizeMsg{Width: 96, Height: 16})
	width := m.railWidth()
	view := strings.Split(ansi.Strip(m.View()), "\n")
	if width == 0 || len(view) != 16 {
		t.Fatalf("expected full-height navigation; %q", view)
	}
	for _, item := range []string{"alpha", "One", "Two", "beta", "Three"} {
		found := false
		for _, line := range view {
			if strings.Contains(ansi.Cut(line, 0, width), item) {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing navigation item %q", item)
		}
	}
	if !strings.Contains(view[3], "┃ ▏") {
		t.Fatal(view)
	}
	m.mouse(tea.MouseMsg{X: 5, Y: 7, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if c := activeChat(m.workspace()); c == nil || c.ID != "three" {
		t.Fatal("sidebar click did not select chat")
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 16})
	if m.railWidth() != 0 {
		t.Fatal("narrow composer obscured")
	}
	m.key(tea.KeyMsg{Type: tea.KeyF3})
	if m.railWidth() != 40 || !strings.Contains(ansi.Strip(m.View()), "WORKSPACES") {
		t.Fatal("narrow sidebar failed to open")
	}
	m.key(tea.KeyMsg{Type: tea.KeyHome})
	m.key(tea.KeyMsg{Type: tea.KeyDown})
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if c := activeChat(m.workspace()); c == nil || c.ID != "one" || m.nav.focus {
		t.Fatal("narrow drawer failed to select and return to chat")
	}
}

func TestSidebarScrollIsIndependentFromChat(t *testing.T) {
	m := testUI(Actions{})
	m.Update(tea.WindowSizeMsg{Width: 96, Height: 12})
	st := m.state
	for i := 0; i < 30; i++ {
		st.Workspaces[0].Chats = append(st.Workspaces[0].Chats, Chat{ID: fmt.Sprint(i), Title: fmt.Sprint(i)})
	}
	m.apply(st)
	m.mouse(tea.MouseMsg{X: 1, Y: 5, Button: tea.MouseButtonWheelDown})
	if m.nav.offset == 0 || m.threads["one"].scroll != 0 {
		t.Fatal("wrong scroll target")
	}
	m.key(tea.KeyMsg{Type: tea.KeyF3})
	m.key(tea.KeyMsg{Type: tea.KeyEnd})
	if m.nav.offset < 10 {
		t.Fatal("keyboard focus fell off screen")
	}
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if activeChat(m.workspace()).ID != "three" {
		t.Fatal("last chat not selected")
	}
}

func TestSelectionRoutesClipboardAndFreezesStream(t *testing.T) {
	var copied string
	m := testUI(Actions{CopyText: func(s string) error { copied = s; return nil }})
	m.Update(tea.WindowSizeMsg{Width: 92, Height: 18})
	m.record(Event{ChatID: "one", Kind: "text", MessageID: "a", Text: "before cat\nafter cat"})
	x := m.railWidth() + 1
	mouse := func(action tea.MouseAction, col, row int) {
		m.mouse(tea.MouseMsg{X: x + col, Y: row, Button: tea.MouseButtonLeft, Action: action})
	}
	mouse(tea.MouseActionPress, 9, 3)
	mouse(tea.MouseActionMotion, 6, 4)
	m.record(Event{ChatID: "one", Kind: "text", MessageID: "a", Text: " updated"})
	if got := ansi.Strip(m.View()); strings.Contains(got, "updated") || !strings.Contains(got, "Ctrl+C copy selection") {
		t.Fatal(got)
	}
	mouse(tea.MouseActionRelease, 6, 4)
	cmd := m.key(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("no copy operation")
	}
	m.Update(cmd())
	if copied != "cat\nafter" {
		t.Fatalf("copied %q", copied)
	}
	if got := ansi.Strip(m.View()); !strings.Contains(got, "updated") || strings.Contains(got, "Ctrl+C copy selection") {
		t.Fatal(got)
	}
}

func TestSelectionAcrossWheelAndWideRunes(t *testing.T) {
	m := testUI(Actions{})
	m.Update(tea.WindowSizeMsg{Width: 46, Height: 12})
	m.record(Event{ChatID: "one", Kind: "text", MessageID: "body", Text: "01\n02\n03\n04\n05\n06\n07\n08\n09\n10猫犬\n11"})
	m.mouse(tea.MouseMsg{X: 4, Y: 7, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m.mouse(tea.MouseMsg{X: 2, Y: 3, Button: tea.MouseButtonWheelUp})
	m.mouse(tea.MouseMsg{X: 2, Y: 3, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	s := m.selection
	if s == nil || !strings.Contains(s.text(), "06") || strings.Contains(s.text(), "┃") {
		t.Fatalf("bad wheel selection: %#v", s)
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	m.record(Event{ChatID: "one", Kind: "reset"})
	m.record(Event{ChatID: "one", Kind: "text", Text: "a猫z"})
	m.mouse(tea.MouseMsg{X: 3, Y: 3, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m.mouse(tea.MouseMsg{X: 4, Y: 3, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	if m.selection == nil || m.selection.text() != "猫" {
		t.Fatal("wide rune selected incorrectly")
	}
}
