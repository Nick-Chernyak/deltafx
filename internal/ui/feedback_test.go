package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestCompletionSettlesOnExistingToolGroup(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("NO_COLOR", "")
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
	m := testUI(Actions{})
	m.reducedMotion = false
	at := time.Now()
	m.clock = func() time.Time { return at }
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	th := m.threads["one"]
	m.record(Event{ChatID: "one", Kind: "busy"})
	th.promptActive = true
	tool := func(id, status string) {
		m.record(Event{ChatID: "one", Kind: "tool", ToolID: id, Text: id, Status: status})
	}
	tool("read", "running")
	at = at.Add(300 * time.Millisecond)
	tool("list", "running")
	at = at.Add(time.Second)
	tool("list", "finished")
	at = at.Add(500 * time.Millisecond)
	tool("read", "finished")
	m.record(Event{ChatID: "one", Kind: "text", Text: "Here is the result."})
	m.record(Event{ChatID: "one", Kind: "done"})
	flash := ansi.Strip(m.View())
	if th.busy || !strings.Contains(flash, "Δ 2 tool calls · 1.8s") || !strings.Contains(flash, "Here is the result.") {
		t.Fatal(flash)
	}
	compRow := func(view string) int { return strings.Count(strings.SplitN(view, "› ▏", 2)[0], "\n") }
	m.reuseTranscript = true
	at = at.Add(successHold)
	fading := ansi.Strip(m.View())
	at = at.Add(settleStep * settledStage)
	settled := ansi.Strip(m.View())
	if !strings.Contains(settled, "▸ 2 tool calls · 1.8s") || settled != fading || compRow(flash) != compRow(settled) || th.feedbackDelay(at, true) != 0 {
		t.Fatal(settled)
	}
	m.key(tea.KeyMsg{Type: tea.KeyF7})
	if !strings.Contains(ansi.Strip(m.View()), "list") || len(th.entries) != 3 {
		t.Fatal("completion changed inspection or journal order")
	}
}

func TestFeedbackClockProfilesAndEligibility(t *testing.T) {
	finish := time.Now()
	f := turnFeedback{finished: finish}
	for _, tt := range []struct {
		elapsed   time.Duration
		trueColor bool
		stage     int
		next      time.Duration
	}{
		{0, true, holdStage, successHold},
		{successHold - 1, false, holdStage, 1},
		{successHold, false, settledStage, 0},
		{successHold, true, 0, settleStep},
		{successHold + 7*settleStep, true, 7, settleStep},
		{successHold + 8*settleStep, true, settledStage, 0},
	} {
		if stage, next := f.stage(finish.Add(tt.elapsed), tt.trueColor); stage != tt.stage || next != tt.next {
			t.Fatalf("%+v: got stage %d, next frame %v", tt, stage, next)
		}
	}
	m := testUI(Actions{})
	th := m.threads["one"]
	record := func(kind, status string) { m.record(Event{ChatID: "one", Kind: kind, Status: status}) }
	record("busy", "")
	record("done", "") // A local operation has a separate command result.
	if !th.feedback.finished.IsZero() {
		t.Fatal("unconfirmed command reported success")
	}
	record("busy", "")
	th.promptActive = true
	record("done", "")
	if th.feedback.finished.IsZero() || th.feedback.tool != 0 {
		t.Fatal("a completed text-only turn should use the existing status")
	}
	m.reducedMotion = true
	if mark, _ := m.readyFeedback(th); mark != "" {
		t.Fatal("reduced motion flashed the ready status")
	}
	for _, status := range []string{"failed", "cancelled"} {
		record("busy", "")
		th.promptActive = true
		record("done", status)
		if !th.feedback.finished.IsZero() || th.cancelled != (status == "cancelled") {
			t.Fatalf("%s produced incorrect feedback", status)
		}
	}
	record("reset", "")
	for _, id := range []string{"saved1", "saved2"} {
		for _, s := range []string{"running", "finished"} {
			m.record(Event{ChatID: "one", Kind: "tool", ToolID: id, Text: id, Status: s})
		}
	}
	summary := ansi.Strip(th.blockBefore(2, 80).rows[0])
	if th.entries[0].timing != nil || summary != "  ▸ 2 tool calls" {
		t.Fatal("replay gained a duration", summary)
	}
}

func TestSettleVisibilityFollowsScrollAndCachesUnchangedRows(t *testing.T) {
	m := testUI(Actions{})
	m.width, m.height = 65, 16
	th := m.threads["one"]
	m.record(Event{ChatID: "one", Kind: "tool", ToolID: "a", Text: "read", Status: "finished"})
	m.record(Event{ChatID: "one", Kind: "text", Text: strings.Repeat("prose\n", 50)})
	th.feedback = turnFeedback{tool: 1, finished: m.now()}
	m.View()
	m.reuseTranscript = true
	if m.feedbackVisible(th) {
		t.Fatal("a completed tool above the viewport scheduled a settle frame")
	}
	// A tick reuses the already rendered Markdown. Clearing the entry cache
	// makes any unexpected call back into the paragraph renderer observable.
	th.entries[1].cacheLines = nil
	m.View()
	if th.entries[1].cacheLines != nil {
		t.Fatal("an animation tick laid out the transcript again")
	}
	m.reuseTranscript = false
	th.scroll = 100
	if !m.feedbackVisible(th) || th.scroll != 100 {
		t.Fatal("visibility check lost the requested scroll position")
	}
}
