package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestInlineGroupsKeepOrderAndInspectorOutput(t *testing.T) {
	m := testUI(Actions{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	record := func(id, text, status string) {
		m.record(Event{ChatID: "one", Kind: "tool", ToolID: id, Text: text, Status: status})
	}
	for _, id := range []string{"a", "b", "broken", "c", "d", "active"} {
		record(id, "read "+id, "running")
		switch id {
		case "active":
		case "broken":
			record(id, "file unavailable", "failed")
		default:
			record(id, "result "+id, "completed")
		}
	}
	view := ansi.Strip(m.View())
	if strings.Count(view, "▸ 2 tool calls") != 2 || !strings.Contains(view, "× read broken") || !strings.Contains(view, "file unavailable") || !strings.Contains(view, "◌ read active") || strings.Contains(view, "✓ read b") {
		t.Fatal(view)
	}
	// Toggle just the older group with the mouse, then expand both from the keyboard.
	point := tea.MouseMsg{Button: tea.MouseButtonLeft, X: m.railWidth() + 3, Y: transcriptTop, Action: tea.MouseActionPress}
	m.mouse(point)
	point.Action = tea.MouseActionRelease
	m.mouse(point)
	view = ansi.Strip(m.View())
	if !strings.Contains(view, "✓ read b") || strings.Contains(view, "✓ read d") || strings.Contains(view, "result b") {
		t.Fatal(view)
	}
	m.key(tea.KeyMsg{Type: tea.KeyF9})
	view = ansi.Strip(m.View())
	if strings.Count(view, "⌄ 2 tool calls") != 2 || strings.Index(view, "✓ read b") >= strings.Index(view, "× read broken") || strings.Index(view, "× read broken") >= strings.Index(view, "✓ read c") {
		t.Fatal(view)
	}
	m.key(tea.KeyMsg{Type: tea.KeyF7})
	m.key(tea.KeyMsg{Type: tea.KeyLeft})
	if got := ansi.Strip(m.View()); !strings.Contains(got, "result d") || strings.Contains(got, "result c") {
		t.Fatal(got)
	}
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	m.key(tea.KeyMsg{Type: tea.KeyF9})
	if got := ansi.Strip(m.View()); strings.Count(got, "▸ 2 tool calls") != 2 {
		t.Fatal(got)
	}
	// When output equals the displayed call label, the inspector still retains it.
	record("active", "read active", "finished")
	m.key(tea.KeyMsg{Type: tea.KeyF7})
	if got := ansi.Strip(m.View()); strings.Count(got, "read active") != 2 {
		t.Fatal(got)
	}
}

func TestTranscriptAnchorSurvivesToolGroupingAndViewportChanges(t *testing.T) {
	m := testUI(Actions{})
	thread := m.threads["one"]
	for i := 0; i < 30; i++ {
		m.record(Event{ChatID: "one", Kind: "text", MessageID: fmt.Sprint(i), Text: fmt.Sprintf("Line %02d", i)})
	}
	for _, id := range []string{"a", "b", "c"} {
		m.record(Event{ChatID: "one", Kind: "tool", ToolID: id, Status: "running", Text: id})
	}
	thread.scroll = 14
	first := strings.Join(history(thread, 60, 7)[:3], "\n")
	for _, id := range []string{"a", "b", "c"} {
		m.record(Event{ChatID: "one", Kind: "tool", ToolID: id, Status: "finished", Text: "output"})
	}
	m.record(Event{ChatID: "one", Kind: "text", MessageID: "0", Text: "\nchanged far above the viewport"})
	m.record(Event{ChatID: "one", Kind: "text", MessageID: "last", Text: "Final reply"})
	if got := strings.Join(history(thread, 50, 5)[:3], "\n"); got != first {
		t.Fatalf("reader moved: %q => %q", first, got)
	}
	m.key(tea.KeyMsg{Type: tea.KeyCtrlEnd})
	if got := strings.Join(history(thread, 50, 5), "\n"); !strings.Contains(got, "Final reply") {
		t.Fatal(got)
	}
}

func TestProseMeasureLeavesWideCodeIntact(t *testing.T) {
	phrase := strings.Repeat("слово ", 30)
	code := strings.Repeat("界", 62)
	rows := markdownRows(phrase+"\n~~~diff\n"+code+"\n~~~", 150)
	if len(rows) < 4 || ansi.StringWidth(rows[0]) > 92 || !strings.Contains(ansi.Strip(rows[len(rows)-1]), code) {
		t.Fatal(rows)
	}
}

func TestInspectorKeepsFirstArrivalAndFollowsReset(t *testing.T) {
	m := testUI(Actions{})
	m.key(tea.KeyMsg{Type: tea.KeyF7})
	record := func(chat, id string) {
		m.record(Event{ChatID: chat, Kind: "tool", ToolID: id, Text: id, Status: "finished"})
	}
	record("two", "other chat")
	record("one", "first")
	record("one", "second")
	if got := ansi.Strip(m.View()); !strings.Contains(got, "first") || strings.Contains(got, "second") {
		t.Fatal(got)
	}
	m.key(tea.KeyMsg{Type: tea.KeyRight})
	if got := ansi.Strip(m.View()); !strings.Contains(got, "second") {
		t.Fatal(got)
	}
	m.record(Event{ChatID: "one", Kind: "reset"})
	record("one", "replacement")
	if got := ansi.Strip(m.View()); !strings.Contains(got, "replacement") {
		t.Fatal(got)
	}
}
