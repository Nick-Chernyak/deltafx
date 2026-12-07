package ui

import (
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestMain(m *testing.M) {
	// Layout fixtures describe the default Unicode interface, including on CI
	// hosts whose non-interactive shell sets TERM=dumb.
	if os.Getenv("DFX_UI_CONSOLE_FIXTURE") == "" {
		asciiMarkers = false
	}
	os.Exit(m.Run())
}

func TestASCIIMarkersPreserveTranscriptAndTargets(t *testing.T) {
	if !asciiMode("1", "") || !asciiMode("", "dumb") || asciiMode("0", "dumb") || asciiMode("", "xterm") {
		t.Fatal("terminal marker selection")
	}
	previous := asciiMarkers
	asciiMarkers = true
	t.Cleanup(func() { asciiMarkers = previous })
	m := testUI(Actions{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	payload := "ёж › ▸ ✓ × ◌ │"
	m.record(Event{ChatID: "one", Kind: "user", Text: payload})
	m.record(Event{ChatID: "one", Kind: "text", Text: "~~~\n" + payload + "\n~~~"})
	for _, id := range []string{"a", "b"} {
		m.record(Event{ChatID: "one", Kind: "tool", ToolID: id, Text: id, Status: "running"})
		m.record(Event{ChatID: "one", Kind: "tool", ToolID: id, Text: payload, Status: "finished"})
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"> " + payload, "| " + payload, "> 2 tool calls", "| One", "> |", "- alpha", "-----"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q:\n%s", want, view)
		}
	}
	for y, row := range strings.Split(view, "\n") {
		if x, _, ok := strings.Cut(row, toolsButton); ok {
			m.mouse(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: ansi.StringWidth(x), Y: y})
			break
		}
	}
	if m.dialog.kind != "tool-log" || !strings.Contains(ansi.Strip(m.View()), payload) {
		t.Fatal("inspector target or Unicode output lost")
	}
}
