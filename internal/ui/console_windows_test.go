package ui

import (
	"os"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"deltafx/internal/engine"
	"deltafx/internal/images"
)

// Opt-in ConPTY fixture. Drive this compiled test with terminal input. It
// captures copy results in a private test directory, leaving the clipboard alone.
func TestNativeConsoleInteraction(t *testing.T) {
	dir := os.Getenv("DFX_UI_CONSOLE_FIXTURE")
	if dir == "" {
		t.Skip("requires external Windows ConPTY driver")
	}
	events := make(chan Event, 8)
	m := testUI(Actions{
		Events:   events,
		CopyText: func(text string) error { return os.WriteFile(filepath.Join(dir, "copied.txt"), []byte(text), 0600) },
		Send: func(id, text string, _ []images.Image) error {
			events <- Event{ChatID: id, Kind: "question", RequestID: "sample", Questions: []Question{{Question: "Which colour?", Options: []engine.QuestionOption{{Label: "Blue"}, {Label: "Green"}}}}}
			return nil
		},
		Answer: func(id, req, reply string) error {
			if err := os.WriteFile(filepath.Join(dir, "answered.json"), []byte(reply), 0600); err != nil {
				return err
			}
			events <- Event{ChatID: id, Kind: "done"}
			return nil
		},
	})
	m.record(Event{ChatID: "one", Kind: "text", MessageID: "from-engine", Text: "before cat\nafter cat"})
	_, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
	if err != nil {
		t.Fatal(err)
	}
}
