package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

func TestReviewStaysWithTheRightTool(t *testing.T) {
	m := testUI(Actions{})
	m.Update(tea.WindowSizeMsg{Width: 106, Height: 30})
	m.record(Event{ChatID: "one", Kind: "mode", Text: "auto"})
	m.record(Event{ChatID: "one", Kind: "busy"})
	for _, id := range []string{"parent", "worker/child"} {
		m.record(Event{ChatID: "one", Kind: "tool", ToolID: id, ToolName: "shell", Status: "running", Text: "shell · " + id})
	}
	m.record(Event{ChatID: "one", Kind: "review", ToolID: "worker/child", Status: "checking"})
	if got := ansi.Strip(m.View()); !strings.Contains(got, "Auto review") || !strings.Contains(got, "shell · worker/child · reviewing") {
		t.Fatal(got)
	}
	m.record(Event{ChatID: "one", Kind: "review", ToolID: "worker/child", Status: "held", Text: "No matching user request."})
	m.record(Event{ChatID: "one", Kind: "tool", ToolID: "worker/child", Status: "failed", Text: "Tool held."})
	m.key(tea.KeyMsg{Type: tea.KeyF7})
	if got := ansi.Strip(m.View()); !strings.Contains(got, "No matching user request.") {
		t.Fatal(got)
	}
	m.key(tea.KeyMsg{Type: tea.KeyLeft})
	if strings.Contains(ansi.Strip(m.View()), "No matching user request.") {
		t.Fatal("wrong call's review")
	}
}
