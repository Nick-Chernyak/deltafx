package ui

import (
	"fmt"
	"slices"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	successHold  = 350 * time.Millisecond
	settleStep   = 100 * time.Millisecond
	holdStage    = -1
	settledStage = 8
)

type toolTiming struct {
	started, finished time.Time
}

func (e *entry) timeTool(status string, now time.Time) {
	switch status {
	case "running", "in_progress":
		if e.timing == nil {
			e.timing = &toolTiming{started: now}
		}
	case "completed", "finished":
		if e.timing != nil && e.timing.finished.IsZero() {
			e.timing.finished = now
		}
	}
}

// Show the observed wall time of this group only when every call has a
// live start and result. Parallel calls overlap. Replayed calls have no clock.
func toolDuration(group []entry) string {
	var first, last time.Time
	for i := range group {
		pair := group[i].timing
		if pair == nil || pair.finished.IsZero() {
			return ""
		}
		if first.IsZero() || pair.started.Before(first) {
			first = pair.started
		}
		if pair.finished.After(last) {
			last = pair.finished
		}
	}
	return fmt.Sprintf("%s%.1fs", uiLabel(" · "), last.Sub(first).Seconds())
}

type turnFeedback struct {
	firstEntry int
	tool       int // one-based index; zero uses the ready status
	finished   time.Time
	failed     bool
}

func (t *thread) completeFeedback(status string, now time.Time) {
	// A prompt's done event reports its outcome. Other busy operations, such
	// as /compact, emit done on both failure and success.
	if status != "" {
		t.feedback.finished = time.Time{}
		return
	}
	if !t.busy || !t.promptActive || t.loading || t.feedback.failed {
		return
	}
	for i := len(t.entries) - 1; i >= t.feedback.firstEntry; i-- {
		e := &t.entries[i]
		if e.Role != "tool" {
			continue
		}
		if !e.groupable() {
			return
		}
		t.feedback.tool = i + 1
		break
	}
	t.feedback.finished = now
}

// The hold uses a delta. During the fade the regular glyph returns, then
// the settled stage restores the original rendering and needs no wakeups.
func (f turnFeedback) stage(now time.Time, trueColor bool) (int, time.Duration) {
	if f.finished.IsZero() {
		return settledStage, 0
	}
	elapsed := max(time.Duration(0), now.Sub(f.finished))
	if elapsed < successHold {
		return holdStage, successHold - elapsed
	}
	if !trueColor || elapsed >= successHold+settledStage*settleStep {
		return settledStage, 0
	}
	fade := elapsed - successHold
	return int(fade / settleStep), settleStep - fade%settleStep
}

func (t *thread) feedbackDelay(now time.Time, trueColor bool) time.Duration {
	_, after := t.feedback.stage(now, trueColor)
	return after
}

func (m *Model) readyFeedback(t *thread) (string, lipgloss.Style) {
	if t == nil || t.feedback.tool != 0 || t.feedback.finished.IsZero() || m.blurred || m.nav.focus || m.selection != nil || m.dialog.kind != "" || !m.motionEnabled() {
		return "", low
	}
	step, _ := t.feedback.stage(m.now(), m.trueColorMotion())
	if step == settledStage {
		return "", low
	}
	mark := uiLabel("·")
	if step == holdStage {
		mark = oneCellGlyph("Δ", "+")
	}
	return mark, settleStyle(step)
}

type visibleTranscript struct {
	thread                *thread
	width, height, scroll int
	rows                  []string
	tool, toolRow         int
}

func (v visibleTranscript) matches(t *thread, width, height int) bool {
	return v.thread == t && v.width == width && v.height == height && v.scroll == t.scroll && v.tool == t.feedback.tool
}

func (m *Model) transcript(t *thread, width, height int) []string {
	v := &m.transcriptCache
	if !m.reuseTranscript || !v.matches(t, width, height) {
		rows, toolRow := visibleHistory(t, width, height, t.feedback.tool)
		*v = visibleTranscript{thread: t, width: width, height: height, scroll: t.scroll,
			rows: rows, tool: t.feedback.tool, toolRow: toolRow}
	}
	if v.toolRow < 0 || t.feedback.finished.IsZero() || m.blurred || m.dialog.kind != "" || !m.motionEnabled() {
		return v.rows
	}
	step, _ := t.feedback.stage(m.now(), m.trueColorMotion())
	if step == settledStage {
		return v.rows
	}
	rows := slices.Clone(v.rows)
	row := ansi.Strip(rows[v.toolRow])
	if step == holdStage {
		row = "  " + oneCellGlyph("Δ", "+") + ansi.Cut(row, 3, ansi.StringWidth(row))
	}
	rows[v.toolRow] = settleStyle(step).Render(row)
	return rows
}

// Called only for an active settle interval. Navigation may have changed
// since the last paint; measure that new viewport without touching its anchor.
func (m *Model) feedbackVisible(t *thread) bool {
	if t.feedback.tool == 0 {
		return activeStatus(t) == "ready" && !m.nav.focus
	}
	pane := *m
	pane.width = m.chatWidth()
	height := pane.transcriptHeight(activeChat(m.workspace()), t)
	if m.reuseTranscript && m.transcriptCache.matches(t, pane.width, height) {
		return m.transcriptCache.toolRow >= 0
	}
	preview := *t
	_, row := visibleHistory(&preview, pane.width, height, t.feedback.tool)
	return row >= 0
}
