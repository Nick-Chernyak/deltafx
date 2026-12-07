package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestDeferredToolShowsProjectRulesInCollapsedRow(t *testing.T) {
	m := testUI(Actions{})
	m.Update(tea.WindowSizeMsg{Width: 75, Height: 20})
	m.record(Event{ChatID: "one", Kind: "tool", ToolID: "write", Status: "running", Text: "Write main.go"})
	m.record(Event{ChatID: "one", Kind: "tool", ToolID: "write", Status: "deferred", Text: "Review the scoped instructions before reissuing."})
	if view := ansi.Strip(m.View()); !strings.Contains(view, "↺ Write main.go · waiting for project rules") || strings.Contains(view, "✓ Write main.go") {
		t.Fatal(view)
	}
}

func TestComposerFollowsTranscriptAndCompactToolExpands(t *testing.T) {
	m := testUI(Actions{})
	m.Update(tea.WindowSizeMsg{Width: 65, Height: 20})
	rows := strings.Split(ansi.Strip(m.View()), "\n")
	if len(rows) < 4 || !strings.Contains(rows[3], "┃ ▏") {
		t.Fatalf("first composer: %q", rows)
	}
	m.record(Event{ChatID: "one", Kind: "user", Text: "Look at the config"})
	m.record(Event{ChatID: "one", Kind: "tool", ToolID: "read", Status: "running", Text: "Read config.yml"})
	m.record(Event{ChatID: "one", Kind: "tool", ToolID: "read", Status: "finished", Text: "port: 8000\nmode: local"})
	view := ansi.Strip(m.View())
	if strings.Index(view, "Look at the config") >= strings.Index(view, "✓ Read config.yml") || strings.Index(view, "✓ Read config.yml") >= strings.Index(view, "┃ ▏") || strings.Contains(view, "mode: local") {
		t.Fatal(view)
	}
	m.key(tea.KeyMsg{Type: tea.KeyCtrlD})
	if !strings.Contains(ansi.Strip(m.View()), "mode: local") {
		t.Fatal(m.View())
	}
	m.key(tea.KeyMsg{Type: tea.KeyCtrlD})
	if strings.Contains(ansi.Strip(m.View()), "mode: local") {
		t.Fatal(m.View())
	}
	m.threads["one"].draft.insert("/hist")
	if !strings.Contains(ansi.Strip(m.View()), "/history") {
		t.Fatal(m.View())
	}
}

func TestSidebarRuleAndActionBarAlignAcrossWidths(t *testing.T) {
	m := testUI(Actions{})
	m.record(Event{ChatID: "one", Kind: "tool", ToolID: "read", Text: "read_file · file.go", Status: "finished"})
	for _, w := range []int{24, 42, 68, 96, 124} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 16})
		rows := strings.Split(ansi.Strip(m.View()), "\n")
		if len(rows) != 16 || !strings.Contains(rows[3], "✓ read_file · file.go") {
			t.Fatalf("width %d: call must remain visible, %q", w, rows)
		}
		for _, row := range rows {
			if ansi.StringWidth(row) > w {
				t.Fatalf("width %d: overflow in %q", w, row)
			}
		}
		if rail := m.railWidth(); rail > 0 {
			if ansi.Cut(rows[2], rail-1, rail+2) != "─┼─" || !strings.Contains(rows[1], "WORKSPACES") {
				t.Fatalf("width %d: header rules failed to meet: %q", w, rows[:3])
			}
		}
		if w >= 42 {
			if strings.Count(strings.Join(rows, "\n"), toolsButton) != 1 || !strings.Contains(rows[len(rows)-1], toolsButton) {
				t.Fatalf("width %d: duplicate or missing tool inspector shortcut", w)
			}
			before, _, _ := strings.Cut(rows[len(rows)-1], toolsButton)
			m.mouse(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: ansi.StringWidth(before) + 1, Y: len(rows) - 1})
			if m.dialog.kind != "tool-log" {
				t.Fatalf("width %d: inspector shortcut did not respond", w)
			}
			m.key(tea.KeyMsg{Type: tea.KeyEsc})
		}
	}
	m.mouse(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: m.railWidth() - 3, Y: 1})
	if m.dialog.kind != "workspace" {
		t.Fatal("workspace add target did not move with its label")
	}
}

func TestReadingEarlierRowsWhileStreamGrows(t *testing.T) {
	m := testUI(Actions{})
	m.Update(tea.WindowSizeMsg{Width: 52, Height: 16})
	for i := 0; i < 32; i++ {
		m.record(Event{ChatID: "one", Kind: "text", MessageID: fmt.Sprint(i), Text: fmt.Sprintf("Line number %02d", i)})
	}
	m.key(tea.KeyMsg{Type: tea.KeyPgUp})
	body := func() string {
		rows := strings.Split(ansi.Strip(m.View()), "\n")
		if len(rows) != 16 {
			t.Fatalf("height %d: %s", len(rows), m.View())
		}
		for _, row := range rows {
			if ansi.StringWidth(row) > 52 {
				t.Fatal(row)
			}
		}
		return strings.Join(rows[4:11], "\n")
	}
	before := body()
	m.record(Event{ChatID: "one", Kind: "text", MessageID: "31", Text: "\ncontinued\ntext"})
	m.record(Event{ChatID: "one", Kind: "text", MessageID: "next", Text: "Latest response"})
	if after := body(); after != before {
		t.Fatalf("reading moved:\n%s\n=>\n%s", before, after)
	}
	m.key(tea.KeyMsg{Type: tea.KeyCtrlEnd})
	if !strings.Contains(ansi.Strip(m.View()), "Latest response") {
		t.Fatal(m.View())
	}
}

func TestSavedConversationPickerFiltersResumesAndDropsStaleLoads(t *testing.T) {
	var selected string
	m := testUI(Actions{})
	m.act.History = func(id string) ([]HistoryItem, error) {
		if id != "A" {
			t.Fatal(id)
		}
		return []HistoryItem{{ID: "first", Title: "Refactor", Provider: "codex"}, {ID: "second", Title: "Pixel maps", Provider: "claude"}}, nil
	}
	m.act.Resume = func(ws, id string) (State, error) { selected = ws + "/" + id; return m.state, nil }
	stale := m.key(tea.KeyMsg{Type: tea.KeyCtrlY})()
	m.key(tea.KeyMsg{Type: tea.KeyEsc})
	fresh := m.historyCommand("")
	m.Update(stale)
	if !m.historyView.loading {
		t.Fatal("old result replaced a new search")
	}
	m.Update(fresh())
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("PiXeL")})
	view := ansi.Strip(m.View())
	if strings.Contains(view, "Refactor") || !strings.Contains(view, "Pixel maps") {
		t.Fatal(view)
	}
	m.Update(m.key(tea.KeyMsg{Type: tea.KeyEnter})())
	if selected != "A/second" {
		t.Fatal(selected)
	}
	m.Update(m.historyCommand("first")())
	if selected != "A/first" {
		t.Fatal(selected)
	}
}
