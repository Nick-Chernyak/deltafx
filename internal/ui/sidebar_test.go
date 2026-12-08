package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestWordmarkMovesBetweenSidebarAndChatHeader(t *testing.T) {
	m := testUI(Actions{})
	m.state.WorkspaceSwitcher = false
	m.state.Workspaces[0].Chats[0].Title = strings.Repeat("界", 80)
	header := func() string {
		t.Helper()
		row, _, _ := strings.Cut(ansi.Strip(m.View()), "\n")
		if strings.Count(row, wordmark) != 1 || ansi.StringWidth(row) > m.width {
			t.Fatalf("width %d: unexpected header %q", m.width, row)
		}
		return row
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	if !strings.Contains(ansi.Cut(header(), 0, m.railWidth()), wordmark) {
		t.Fatal("expected the wordmark in the open sidebar")
	}
	m.key(tea.KeyMsg{Type: tea.KeyF3})
	for _, width := range []int{120, 40, 22} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		row := header()
		before, _, found := strings.Cut(row, wordmark)
		if m.railWidth() != 0 || !found || !strings.Contains(row, "Auto review") {
			t.Fatalf("width %d: collapsed header %q", width, row)
		}
		m.mouse(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: ansi.StringWidth(before) + 1, Y: 0})
		if rail := m.railWidth(); rail == 0 || !strings.Contains(ansi.Cut(header(), 0, rail), wordmark) {
			t.Fatalf("width %d: clicking the wordmark did not reopen the sidebar", width)
		}
		m.key(tea.KeyMsg{Type: tea.KeyEsc})
	}
}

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
	if !strings.Contains(view[sidebarFirstRow+1], "▎ One") || strings.TrimSpace(ansi.Cut(view[sidebarFirstRow+3], 0, width)) != "" {
		t.Fatal("expected current chat marker and space between workspaces", view)
	}
	m.mouse(tea.MouseMsg{X: 5, Y: sidebarFirstRow + 5, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if c := activeChat(m.workspace()); c == nil || c.ID != "three" || !m.nav.focus {
		t.Fatal("sidebar click did not select and focus the chat")
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 16})
	if m.railWidth() != 40 {
		t.Fatal("resizing closed the focused drawer")
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if m.railWidth() != 0 {
		t.Fatal("narrow composer obscured")
	}
	m.key(tea.KeyMsg{Type: tea.KeyF3})
	if m.railWidth() != 40 || !strings.Contains(ansi.Strip(m.View()), "workspaces") {
		t.Fatal("narrow sidebar failed to open")
	}
	m.key(tea.KeyMsg{Type: tea.KeyHome})
	m.key(tea.KeyMsg{Type: tea.KeyDown})
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if c := activeChat(m.workspace()); c == nil || c.ID != "one" || !m.nav.focus || m.railWidth() != 40 {
		t.Fatal("opening the chat should keep the selected row in the drawer")
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if m.railWidth() != 0 || !strings.Contains(m.View(), "One") {
		t.Fatal("Esc should show the selected chat")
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
	m.key(tea.KeyMsg{Type: tea.KeyCtrlN})
	m.key(tea.KeyMsg{Type: tea.KeyEnd})
	if m.nav.offset < 10 {
		t.Fatal("keyboard focus fell off screen")
	}
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if activeChat(m.workspace()).ID != "three" {
		t.Fatal("last chat not selected")
	}
}

func TestHiddenNavigatorCanInspectAndOpenChatWithoutLosingDraft(t *testing.T) {
	m := testUI(Actions{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	title := "Обсуждение " + strings.Repeat("ёж界", 16)
	path := "D:\\projects\\длинное-название-рабочего-пространства"
	m.state.Workspaces[0].Path, m.state.Workspaces[0].Chats[0].Title = path, title
	m.threads["one"].draft.insert("черновик")
	if shown := strings.Join(m.sidebarRows(m.railWidth()), "\n"); !strings.Contains(shown, "…") {
		t.Fatal("long names should show truncation")
	}
	m.key(tea.KeyMsg{Type: tea.KeyF3})
	if m.railWidth() != 0 || m.chatWidth() != 120 {
		t.Fatal("F3 did not give chat the entire window")
	}
	m.key(tea.KeyMsg{Type: tea.KeyCtrlN})
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	if !strings.Contains(m.View(), title) || !strings.Contains(m.View(), path) {
		t.Fatalf("full chat title and workspace path missing: %s", m.View())
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if !m.nav.focus || m.railWidth() == 0 {
		t.Fatal("inspection did not return to the hidden sidebar switcher")
	}
	m.key(tea.KeyMsg{Type: tea.KeyDown})
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if activeChat(m.workspace()).ID != "two" || !m.nav.focus || m.railWidth() == 0 || string(m.threads["one"].draft.text) != "черновик" {
		t.Fatal("temporary navigator lost focus or draft while switching chat")
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if m.railWidth() != 0 {
		t.Fatal("Esc did not dismiss the temporary navigator")
	}
	m.key(tea.KeyMsg{Type: tea.KeyF3})
	if m.railWidth() == 0 || m.nav.focus {
		t.Fatal("F3 did not restore the permanent sidebar and composer focus")
	}
}

func TestSidebarPendingInputInAnotherWorkspace(t *testing.T) {
	m := testUI(Actions{})
	m.threads["three"].pending = []Event{{RequestID: "req"}}
	m.fold(1, true)
	if got := strings.Join(m.sidebarRows(m.railWidth()), "\n"); !strings.Contains(got, "beta") || !strings.Contains(got, "!") || m.backgroundInput() != 1 {
		t.Fatalf("collapsed workspace lost pending approval: %s", got)
	}
	m.key(tea.KeyMsg{Type: tea.KeyF6})
	if m.backgroundInput() != 0 || len(m.threads["three"].pending) != 1 {
		t.Fatal("approval lost or counted twice after returning to chat")
	}
}

func TestSelectionRoutesClipboardAndFreezesStream(t *testing.T) {
	var copied string
	m := testUI(Actions{CopyText: func(s string) error { copied = s; return nil }})
	m.Update(tea.WindowSizeMsg{Width: 92, Height: 18})
	m.record(Event{ChatID: "one", Kind: "text", MessageID: "a", Text: "before cat\nafter cat"})
	x := m.railWidth() + 1
	mouse := func(action tea.MouseAction, col, row int) tea.Cmd {
		return m.mouse(tea.MouseMsg{X: x + col, Y: row, Button: tea.MouseButtonLeft, Action: action})
	}
	mouse(tea.MouseActionPress, 9, transcriptTop)
	mouse(tea.MouseActionMotion, 6, transcriptTop+1)
	m.record(Event{ChatID: "one", Kind: "text", MessageID: "a", Text: " updated"})
	if got := ansi.Strip(m.View()); strings.Contains(got, "updated") || !strings.Contains(got, "Release to copy") {
		t.Fatal(got)
	}
	cmd := mouse(tea.MouseActionRelease, 6, transcriptTop+1)
	if cmd == nil {
		t.Fatal("no copy operation")
	}
	m.Update(cmd())
	if copied != "cat\nafter" {
		t.Fatalf("copied %q", copied)
	}
	if got := ansi.Strip(m.View()); !strings.Contains(got, "updated") || strings.Contains(got, "Release to copy") {
		t.Fatal(got)
	}
	if cmd := m.key(tea.KeyMsg{Type: tea.KeyCtrlC}); cmd != nil || m.dialog.kind != "" {
		t.Fatal("Ctrl+C after copy must leave the chat open")
	}
}

func TestSelectionAcrossWheelAndWideRunes(t *testing.T) {
	var copied string
	m := testUI(Actions{CopyText: func(s string) error { copied = s; return nil }})
	m.Update(tea.WindowSizeMsg{Width: 46, Height: 12})
	m.record(Event{ChatID: "one", Kind: "text", MessageID: "body", Text: "01\n02\n03\n04\n05\n06\n07\n08\n09\n10猫犬\n11"})
	m.mouse(tea.MouseMsg{X: 4, Y: transcriptTop + 4, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m.mouse(tea.MouseMsg{X: 2, Y: transcriptTop, Button: tea.MouseButtonWheelUp})
	cmd := m.mouse(tea.MouseMsg{X: 2, Y: transcriptTop, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	if cmd == nil {
		t.Fatal("wheel selection did not copy on release")
	}
	m.Update(cmd())
	if !strings.Contains(copied, "06") || strings.Contains(copied, "┃") || m.threads["one"].scroll == 0 {
		t.Fatalf("bad wheel selection or lost scroll position: %q", copied)
	}
	m.record(Event{ChatID: "one", Kind: "reset"})
	m.record(Event{ChatID: "one", Kind: "text", Text: "a猫z"})
	m.mouse(tea.MouseMsg{X: 3, Y: transcriptTop, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	cmd = m.mouse(tea.MouseMsg{X: 4, Y: transcriptTop, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	if cmd == nil {
		t.Fatal("wide selection did not copy on release")
	}
	m.Update(cmd())
	if copied != "猫" {
		t.Fatal("wide rune selected incorrectly")
	}
}

func TestCopyShortcutDuringDragAndCancel(t *testing.T) {
	var copied string
	m := testUI(Actions{CopyText: func(s string) error { copied = s; return nil }})
	m.Update(tea.WindowSizeMsg{Width: 46, Height: 12})
	m.record(Event{ChatID: "one", Kind: "text", Text: "abcdef"})
	mouse := func(action tea.MouseAction, x int) tea.Cmd {
		return m.mouse(tea.MouseMsg{X: x, Y: transcriptTop, Button: tea.MouseButtonLeft, Action: action})
	}
	mouse(tea.MouseActionPress, 2)
	if mouse(tea.MouseActionRelease, 2) != nil {
		t.Fatal("click without selection copied text")
	}
	mouse(tea.MouseActionPress, 2)
	mouse(tea.MouseActionMotion, 4)
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if mouse(tea.MouseActionRelease, 4) != nil || m.selection != nil {
		t.Fatal("cancelled selection copied text")
	}
	mouse(tea.MouseActionPress, 2)
	mouse(tea.MouseActionMotion, 4)
	cmd := m.key(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("no Ctrl+C copy during drag")
	}
	m.Update(cmd())
	if copied != "abc" || mouse(tea.MouseActionRelease, 4) != nil {
		t.Fatalf("wrong or duplicate copy: %q", copied)
	}
	m.threads["one"].busy = true
	if m.key(tea.KeyMsg{Type: tea.KeyCtrlC}) != nil || m.dialog.kind != "" || !m.threads["one"].busy {
		t.Fatal("Ctrl+C interrupted the turn or triggered quit")
	}
	m.key(tea.KeyMsg{Type: tea.KeyCtrlQ})
	if m.dialog.kind != "quit" {
		t.Fatal("Ctrl+Q must still offer to quit during a turn")
	}
}
