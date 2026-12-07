package ui

import (
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type turnActivity struct {
	started time.Time
	phase   string
}
type activityTick time.Time
type caretTick time.Time

const blinkInterval = 530 * time.Millisecond

func blinkTimer() tea.Cmd {
	return tea.Tick(blinkInterval, func(at time.Time) tea.Msg { return caretTick(at) })
}

func (t *thread) startActivity() {
	t.failed = false
	if !t.busy || t.work.started.IsZero() {
		t.work = turnActivity{started: time.Now(), phase: "Preparing turn"}
	}
}
func (w turnActivity) indicator() string {
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	if asciiMarkers {
		frames = []string{"|", "/", "-", "\\"}
	}
	return frames[int(time.Since(w.started)/(150*time.Millisecond))%len(frames)]
}
func (w turnActivity) label() string {
	if w.started.IsZero() {
		return "Working"
	}
	return fmt.Sprintf("%s · %ds", w.phase, int(time.Since(w.started)/time.Second))
}
func (m *Model) activityTimer() tea.Cmd {
	if m.timerRunning {
		return nil
	}
	for _, t := range m.threads {
		if t.busy {
			m.timerRunning = true
			return tea.Tick(150*time.Millisecond, func(at time.Time) tea.Msg { return activityTick(at) })
		}
	}
	return nil
}
