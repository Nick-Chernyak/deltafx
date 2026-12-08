package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"deltafx/internal/themes"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestAuthorTintFollowsTranscriptRole(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("NO_COLOR", "")
	t.Setenv("DFX_BACKGROUND", "dark")
	testTerminalLinks(t, true)
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	m := New(State{ActiveWorkspace: "w", Workspaces: []Workspace{{ID: "w", ActiveChat: "chat", Chats: []Chat{{
		ID: "chat", Messages: []Message{
			{"user", "Привет 界 👋🏽\nследующая строка с переносом"},
			{"assistant", "› цитата **важно** [docs](https://example.com)"},
		},
	}}}}}, Actions{})
	t.Cleanup(func() {
		lipgloss.SetColorProfile(profile)
		m.setTheme("fx", themes.Palette{})
	})
	th := m.threads["chat"]
	m.startPrompt(th, savedDraft{editor: editor{text: []rune("новый промпт")}})
	m.record(Event{ChatID: "chat", Kind: "user", MessageID: "replayed", Text: "восстановлен"})
	m.record(Event{ChatID: "chat", Kind: "text", MessageID: "stream", Text: "› фрагмент"})
	m.record(Event{ChatID: "chat", Kind: "text", MessageID: "stream", Text: " два"})
	m.record(Event{ChatID: "chat", Kind: "tool", ToolID: "read", Status: "failed", Text: "read_file\n› отказ"})
	m.record(Event{ChatID: "chat", Kind: "error", Text: "› сбой"})
	p := themes.Palette{}
	m.setTheme("custom", p)
	const width = 24
	base := make([][]string, len(th.entries))
	for i := range th.entries {
		base[i] = slices.Clone(th.entries[i].rows(width))
	}
	if !strings.HasPrefix(base[0][0], "  "+accent.Render(uiLabel("›"))+" "+bold.Render("Привет 界 👋🏽")) ||
		!strings.Contains(strings.Join(base[1], ""), ansi.SetHyperlink("https://example.com")) {
		t.Fatal("legacy prompt or Markdown link missing", base[:2])
	}
	for _, tint := range []string{"#A5BCCF", "#CCA4A8"} {
		p.UserForeground = tint
		sequence := termenv.TrueColor.Color(tint).Sequence(false)
		m.setTheme("custom", p)
		for i := range th.entries {
			e := &th.entries[i]
			rows := e.rows(width)
			if e.Role != "user" {
				if !slices.Equal(rows, base[i]) {
					t.Fatalf("%s changed when only the author tint changed: %q", e.Role, rows)
				}
				continue
			}
			for j, row := range rows {
				plainRow := ansi.Strip(row)
				if plainRow != ansi.Strip(base[i][j]) {
					t.Fatalf("wrap, glyph or content changed: %q vs %q", row, base[i][j])
				}
				if row == "" {
					continue
				}
				wantSpans := 1
				if j == 0 {
					wantSpans++ // prompt glyph and body
				}
				if strings.Count(row, sequence) != wantSpans || !strings.HasSuffix(row, "\x1b[0m") {
					t.Fatalf("missing tint or row reset: %q", row)
				}
			}
		}
	}
}

func TestAuthorTintRepaintsFrozenSelectionAndViewport(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("DFX_BACKGROUND", "dark")
	t.Setenv("NO_COLOR", "")
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	m := testUI(Actions{})
	t.Cleanup(func() {
		lipgloss.SetColorProfile(profile)
		m.setTheme("fx", themes.Palette{})
	})
	const first, second = "#A5BCCF", "#CCA4A8"
	previous := termenv.TrueColor.Color(first).Sequence(false)
	current := termenv.TrueColor.Color(second).Sequence(false)
	m.setTheme("custom", themes.Palette{UserForeground: first})
	th := m.threads["one"]
	m.record(Event{ChatID: "one", Kind: "user", Text: "Привет"})
	m.record(Event{ChatID: "one", Kind: "text", Text: "принято", MessageID: "reply"})
	m.reuseTranscript = true
	m.transcript(th, 60, 12)
	s := newSelection("one", th, 60)
	m.selection = s
	s.start, s.end = cell{0, 4}, cell{0, 6}
	text := s.text()
	m.record(Event{ChatID: "one", Kind: "text", Text: " позже", MessageID: "reply"})
	m.setTheme("custom", themes.Palette{UserForeground: second})
	frame := strings.Join(s.visible(12), "\n")
	if m.selection != s || s.text() != text || text != "При" ||
		!strings.Contains(frame, current) || strings.Contains(frame, previous) ||
		strings.Contains(frame, "позже") || !strings.Contains(frame, "\x1b[7mПри") {
		t.Fatalf("selected text or frozen view changed: %q, %q", s.text(), frame)
	}
	live := strings.Join(m.transcript(th, 60, 12), "\n")
	if !strings.Contains(live, current) || !strings.Contains(live, "принято позже") {
		t.Fatalf("cached viewport did not repaint: %q", live)
	}
}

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
