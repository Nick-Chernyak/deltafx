package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestSidebarColumnsAndPlainFocusFallback(t *testing.T) {
	previousProfile, previousMarkers := lipgloss.ColorProfile(), asciiMarkers
	lipgloss.SetColorProfile(termenv.Ascii)
	t.Cleanup(func() {
		lipgloss.SetColorProfile(previousProfile)
		asciiMarkers = previousMarkers
	})
	m := testUI(Actions{})
	m.state.Workspaces[0].Chats[1].Title = "e\u0301" + strings.Repeat("界я", 20)
	m.threads["two"].busy = true
	for _, mode := range []struct {
		ascii                                   bool
		open, closed, active, running, ellipsis string
	}{
		{false, "▾", "▸", "▎", "◌", "…"},
		{true, "-", "+", "|", "~", "..."},
	} {
		asciiMarkers = mode.ascii
		for _, width := range []int{18, 26, 40} {
			workspace := m.sidebarItem(navItem{wi: 0, ci: -1}, width, false)
			current := m.sidebarItem(navItem{wi: 0, ci: 0}, width, false)
			truncated := m.sidebarItem(navItem{wi: 0, ci: 1}, width, false)
			if !strings.HasPrefix(workspace, "  "+mode.open+" alpha") || !strings.HasPrefix(current, "    "+mode.active+" One") || !strings.HasPrefix(truncated, "      e\u0301界") {
				t.Fatal(workspace, current, truncated)
			}
			if ansi.StringWidth(truncated) != width || ansi.Cut(truncated, width-2, width-1) != mode.running || !strings.Contains(truncated, mode.ellipsis) {
				t.Fatalf("width=%d: %q", width, truncated)
			}
			focused := m.sidebarItem(navItem{wi: 0, ci: 1}, width, true)
			if ansi.StringWidth(focused) != width || ansi.Cut(focused, 5, 6) != "[" || ansi.Cut(focused, width-3, width-1) != "]"+mode.running || !strings.HasPrefix(ansi.Cut(focused, 6, width-3), "e\u0301界") {
				t.Fatalf("focus displaced label or status: %q", focused)
			}
		}
		m.fold(0, true)
		group := m.sidebarItem(navItem{wi: 0, ci: -1}, 18, true)
		if !strings.HasPrefix(group, mode.active+" "+mode.closed+"[alpha") || !strings.HasSuffix(group, "]"+mode.running+" ") {
			t.Fatalf("missing active child, focus or descendant state: %q", group)
		}
		m.fold(0, false)
	}
}

func TestSidebarStatusPriorityIncludesActiveChatAndFoldedChildren(t *testing.T) {
	m := testUI(Actions{})
	active := m.threads["one"]
	active.draft.insert("unsent")
	other := m.threads["two"]
	other.busy = true
	assert := func(wantActive, wantFolded string) {
		t.Helper()
		m.fold(0, false)
		activeRow := ansi.Strip(m.sidebarItem(navItem{wi: 0, ci: 0}, 24, false))
		m.fold(0, true)
		foldedRow := ansi.Strip(m.sidebarItem(navItem{wi: 0, ci: -1}, 24, false))
		if ansi.Cut(activeRow, 22, 23) != wantActive || ansi.Cut(foldedRow, 22, 23) != wantFolded {
			t.Fatal(activeRow, foldedRow)
		}
	}
	assert("*", "◌")
	active.failed = true
	assert("×", "×")
	other.pending = []Event{{RequestID: "req"}}
	assert("×", "!")
	m.nav.focus = true
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	if view := ansi.Strip(m.View()); !strings.Contains(view, "Two") || !strings.Contains(view, "Awaiting input") {
		t.Fatalf("missing status details: %s", view)
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	active.question = &questionPage{}
	assert("!", "!")
}
