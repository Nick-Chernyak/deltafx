package ui

import (
	"strings"
	"testing"
	"time"

	"deltafx/internal/images"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestDeltaFramesUseOneCellAndMonotonicRunTime(t *testing.T) {
	start := time.Now()
	w := turnActivity{started: start, phase: "Reading journal.go"}
	old := asciiMarkers
	t.Cleanup(func() { asciiMarkers = old })
	for _, mode := range []bool{false, true} {
		asciiMarkers = mode
		expected := deltaFrames
		if mode {
			expected = asciiFrames
		}
		for i := 0; i < 9; i++ {
			at := start.Add(time.Duration(i) * frameInterval)
			if glyph := w.indicator(at, true); glyph != expected[i%4] || ansi.StringWidth(glyph) != 1 {
				t.Fatalf("frame %d in ASCII=%v: %q", i, mode, glyph)
			}
			if glyph := w.indicator(at, false); glyph != expected[0] {
				t.Fatalf("static frame changed to %q", glyph)
			}
		}
	}
	if oneCellGlyph("wide", "!") != "!" || approvalGlyph() != "!" {
		t.Fatal("invalid cell or unavailable Unicode needs ASCII fallback")
	}
	if !strings.HasSuffix(w.label(start.Add(2400*time.Millisecond)), "2s") {
		t.Fatal(w.label(start.Add(2400 * time.Millisecond)))
	}
}

func TestVisibleMotionSchedulerLifecycle(t *testing.T) {
	previous := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Setenv("NO_COLOR", "")
	t.Setenv("DFX_BACKGROUND", "dark")
	t.Setenv("DFX_REDUCED_MOTION", "0")
	m := testUI(Actions{})
	m.themeName = "fx"
	now := time.Now()
	start := now
	m.clock = func() time.Time { return now }
	t.Cleanup(m.stopMotion)
	if m.Init() != nil {
		t.Fatal("idle chat scheduled a frame")
	}
	_, first := m.Update(streamEvent{Event{ChatID: "one", Kind: "busy"}})
	alarm := m.alarm
	if first == nil || alarm == nil || !alarm.due.Equal(start.Add(frameInterval)) {
		t.Fatal("no frame scheduled for the active turn")
	}
	now = now.Add(frameInterval / 2)
	_, extra := m.Update(streamEvent{Event{ChatID: "one", Kind: "phase", Text: "Reading"}})
	if m.alarm != alarm || extra != nil {
		t.Fatal("an incoming event started a second timer")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyF7})
	if m.alarm != nil || first() != nil {
		t.Fatal("hidden activity left its timer running")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.alarm == nil || m.alarm == alarm {
		t.Fatal("closing the inspector did not resume the visible run")
	}
	fresh := m.alarm
	m.Update(activityTick{alarm})
	if fresh != m.alarm || m.reuseTranscript {
		t.Fatal("a stale timer touched a newer frame")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(streamEvent{Event{ChatID: "one", Kind: "phase", Text: "Writing"}})
	if m.alarm != nil {
		t.Fatal("a background chat scheduled a frame")
	}
	now = now.Add(2 * time.Second)
	m.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	if m.alarm == nil || !m.threads["one"].work.started.Equal(start) {
		t.Fatal("switching tabs reset the run clock")
	}
	m.Update(tea.BlurMsg{})
	if m.alarm != nil || m.motionEnabled() {
		t.Fatal("unfocused terminal kept scheduling work")
	}
	m.Update(tea.FocusMsg{})
	if m.alarm == nil {
		t.Fatal("focus did not restore visible motion")
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	m.Update(tea.KeyMsg{Type: tea.KeyF3})
	if m.alarm != nil {
		t.Fatal("full-width sidebar hid activity but retained its timer")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyF3})
	m.Update(tea.WindowSizeMsg{Width: 24, Height: 12})
	th := m.threads["one"]
	th.draft.insert("/")
	th.steering = []savedDraft{{}}
	th.reading = 1
	th.pics = []images.Image{{Name: "clip.png"}}
	th.waiting = []savedDraft{{}}
	th.status = "Earlier draft"
	m.Update(tea.FocusMsg{})
	if m.alarm != nil || strings.Contains(ansi.Strip(m.View()), "Writing") {
		t.Fatal("a clipped running row kept animating")
	}
	th.steering, th.waiting, th.pics, th.reading, th.status, th.draft = nil, nil, nil, 0, "", editor{}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	m.Update(streamEvent{Event{ChatID: "one", Kind: "permission", RequestID: "choose"}})
	thread := m.threads["one"]
	if m.alarm == nil || m.approvalPulse(thread, now) != 0 || m.approvalPulse(thread, now.Add(5*frameInterval)) != 5 || m.approvalPulse(thread, now.Add(10*frameInterval)) != 0 {
		t.Fatal("approval pulse has the wrong timing")
	}
	for _, profile := range []termenv.Profile{termenv.ANSI256, termenv.ANSI, termenv.Ascii} {
		lipgloss.SetColorProfile(profile)
		m.Update(tea.FocusMsg{})
		if m.alarm != nil || m.approvalPulse(thread, now.Add(5*frameInterval)) != 0 {
			t.Fatal("approval should remain steady with a limited palette")
		}
	}
	lipgloss.SetColorProfile(termenv.TrueColor)
	m.reducedMotion = true
	m.Update(streamEvent{Event{ChatID: "one", Kind: "request-ended", RequestID: "choose"}})
	if m.alarm != nil || m.motionEnabled() {
		t.Fatal("reduced motion started a running timer")
	}
	m.reducedMotion = false
	t.Setenv("NO_COLOR", "1")
	m.Update(tea.FocusMsg{})
	if m.alarm != nil || m.motionEnabled() {
		t.Fatal("NO_COLOR should render a static status")
	}
	t.Setenv("NO_COLOR", "")
	for _, outcome := range []string{"failed", "cancelled"} {
		m.Update(streamEvent{Event{ChatID: "one", Kind: "busy"}})
		old := m.alarm
		m.Update(streamEvent{Event{ChatID: "one", Kind: "done", Status: outcome}})
		if old == nil || m.alarm != nil || thread.busy {
			t.Fatalf("timer or turn still active after %s", outcome)
		}
		m.Update(activityTick{old})
		if m.alarm != nil {
			t.Fatal("a stale frame revived a finished run")
		}
	}
}
