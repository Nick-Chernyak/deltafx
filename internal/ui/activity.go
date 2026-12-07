package ui

import (
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const frameInterval = 180 * time.Millisecond

type turnActivity struct {
	started time.Time
	phase   string
}

func (t *thread) startActivity(now time.Time) {
	t.failed = false
	t.cancelled = false
	if !t.busy || t.work.started.IsZero() {
		t.work = turnActivity{started: now, phase: "Preparing turn"}
		t.feedback = turnFeedback{firstEntry: len(t.entries)}
	}
}

var deltaFrames = [...]string{"▵", "▹", "▿", "◃"}
var asciiFrames = [...]string{"|", "/", "-", "\\"}

var deltaFramesFit = func() bool {
	for _, glyph := range deltaFrames {
		if ansi.StringWidth(glyph) != 1 {
			return false
		}
	}
	return true
}()

func oneCellGlyph(glyph, fallback string) string {
	if asciiMarkers || ansi.StringWidth(glyph) != 1 {
		return fallback
	}
	return glyph
}

func (w turnActivity) indicator(now time.Time, animate bool) string {
	frame := 0
	if animate && !w.started.IsZero() {
		frame = int(max(0, now.Sub(w.started)) / frameInterval % 4)
	}
	if asciiMarkers || !deltaFramesFit {
		return asciiFrames[frame]
	}
	return deltaFrames[frame]
}

func (w turnActivity) label(now time.Time) string {
	if w.started.IsZero() {
		return "Working"
	}
	return fmt.Sprintf("%s%s%ds", w.phase, uiLabel(" · "), max(0, now.Sub(w.started))/time.Second)
}

func approvalGlyph() string { return oneCellGlyph("Δ", "!") }

// Ten quiet color steps per cycle. The glyph and its position stay fixed.
func (m *Model) approvalPulse(t *thread, now time.Time) int {
	if m.blurred || m.reducedMotion || !m.trueColorMotion() || t.approvalSince.IsZero() {
		return 0
	}
	step := int(max(0, now.Sub(t.approvalSince)) / frameInterval % 10)
	return min(step, 10-step)
}

func (m *Model) motionEnabled() bool { return !m.blurred && !m.reducedMotion && m.motionColors() }
func (m *Model) now() time.Time      { return m.clock() }

type motionAlarm struct {
	chat *thread
	due  time.Time
	stop chan struct{}
}

type activityTick struct{ alarm *motionAlarm }

func (m *Model) stopMotion() {
	if m.alarm != nil {
		close(m.alarm.stop)
		m.alarm = nil
	}
}

func (m *Model) nextFrame(now time.Time) (*thread, time.Time) {
	if m.blurred || m.width < 22 || m.height < 12 || m.dialog.kind != "" || m.railWidth() == m.width {
		return nil, time.Time{}
	}
	c := activeChat(m.workspace())
	if c == nil {
		return nil, time.Time{}
	}
	t := m.threads[c.ID]
	if t == nil || t.loading || t.question != nil {
		return nil, time.Time{}
	}
	var start time.Time
	switch {
	case len(t.pending) > 0:
		if m.reducedMotion || !m.trueColorMotion() {
			return nil, time.Time{}
		}
		start = t.approvalSince
	case t.busy:
		if !m.motionEnabled() {
			return nil, time.Time{}
		}
		start = t.work.started
	default:
		if m.selection == nil && m.motionEnabled() {
			if delay := t.feedbackDelay(now, m.trueColorMotion()); delay > 0 && m.feedbackVisible(t) {
				return t, now.Add(delay)
			}
		}
		return nil, time.Time{}
	}
	if start.IsZero() || (!m.reuseTranscript && m.height < 24 && m.activityClipped(c, t)) {
		return nil, time.Time{}
	}
	elapsed := max(0, now.Sub(start))
	return t, now.Add(frameInterval - elapsed%frameInterval)
}

// On short screens paneRows crops the top of an overflowing composer. Check
// the same layout after input or a resize; a motion tick cannot resize it.
func (m *Model) activityClipped(c *Chat, t *thread) bool {
	pane := *m
	pane.width = m.chatWidth()
	preview := *t
	rows := pane.composer(c, &preview)
	first := 0
	if m.backgroundInput() > 0 {
		first++
	}
	if m.status != "" {
		first++
	}
	if len(t.pending) > 0 {
		first++ // the permission heading follows the composer divider
	}
	return len(rows)-first > m.height-transcriptTop
}

// A pending frame is shared by all sources of activity. Reconcile it after
// input, streaming, dialog and navigation events so hidden chats never tick.
func (m *Model) scheduleMotion() tea.Cmd {
	now := m.now()
	chat, due := m.nextFrame(now)
	if m.alarm != nil && m.alarm.chat == chat && m.alarm.due.Equal(due) {
		return nil
	}
	m.stopMotion()
	if chat == nil {
		return nil
	}
	alarm := &motionAlarm{chat: chat, due: due, stop: make(chan struct{})}
	m.alarm = alarm
	delay := due.Sub(now)
	return func() tea.Msg {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
			return activityTick{alarm}
		case <-alarm.stop:
			return nil
		}
	}
}
