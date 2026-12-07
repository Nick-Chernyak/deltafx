package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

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
