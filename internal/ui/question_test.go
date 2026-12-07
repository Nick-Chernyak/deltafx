package ui

import (
	"deltafx/internal/engine"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

func TestQuestionChoicesFreeformTabSwitchAndCancel(t *testing.T) {
	var got []string
	m := testUI(Actions{Answer: func(id, req, value string) error {
		if id != "one" || req != "q" {
			t.Fatalf("wrong chat or question %s %s", id, req)
		}
		got = append(got, value)
		return nil
	}})
	t1 := m.threads["one"]
	t1.draft.insert("keep this")
	items := []Question{{Question: "Which view?", Options: []engine.QuestionOption{{Label: "List", Description: "Line per entry"}, {Label: "Grid"}}}, {Question: "Colour?", Options: []engine.QuestionOption{{Label: "Blue"}, {Label: "Red"}}}}
	ev := Event{ChatID: "one", Kind: "question", RequestID: "q", Questions: items}
	m.record(ev)
	if !strings.Contains(ansi.Strip(m.View()), "Which view?") {
		t.Fatal(m.View())
	}
	press := func(key tea.KeyType) { m.key(tea.KeyMsg{Type: key}) }
	press(tea.KeyEnter)
	if t1.question.index != 0 {
		t.Fatal("accepted before choosing")
	}
	press(tea.KeyDown)
	if !strings.Contains(ansi.Strip(m.View()), "Line per entry") {
		t.Fatal(m.View())
	}
	press(tea.KeyEnter)
	press(tea.KeyTab)
	if strings.Contains(ansi.Strip(m.View()), "Colour?") {
		t.Fatal("question leaked to wrong chat")
	}
	press(tea.KeyShiftTab)
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("sea green"), Paste: true})
	press(tea.KeyEnter)
	if len(got) != 1 || got[0] != `["List","sea green"]` || t1.question != nil || string(t1.draft.text) != "keep this" {
		t.Fatalf("answers %q", got)
	}
	m.record(ev)
	press(tea.KeyEsc)
	if len(got) != 2 || got[1] != "" || t1.question != nil {
		t.Fatal("cancel failed")
	}
}
