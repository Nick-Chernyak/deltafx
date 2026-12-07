package ui

import (
	"encoding/json"
	"fmt"
	"strings"

	"deltafx/internal/engine"
	"deltafx/internal/images"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type Question = engine.Question

type questionPage struct {
	request             string
	items               []Question
	values              []string
	index, pick, scroll int
	editing, reveal     bool
	input               editor
	notice              string
}
type questionPaste struct {
	chat, request, text string
	index               int
	err                 error
}

func newQuestion(ev Event) *questionPage {
	return &questionPage{request: ev.RequestID, items: ev.Questions, values: make([]string, len(ev.Questions)), pick: -1}
}
func (q *questionPage) goTo(n int) {
	q.index = n
	q.pick = -1
	q.notice = ""
	q.editing = false
	q.scroll = 0
	q.input = editor{}
	value := q.values[n]
	if value != "" {
		q.pick = len(q.items[n].Options)
		q.input.insert(value)
		for i, o := range q.items[n].Options {
			if o.Label == value {
				q.pick = i
				q.input = editor{}
				break
			}
		}
	}
}
func (m *Model) questionKey(chat string, t *thread, key tea.KeyMsg) tea.Cmd {
	q := t.question
	item := q.items[q.index]
	other := len(item.Options)
	submit := func(raw string) {
		if m.act.Answer == nil {
			q.notice = "Answer unavailable."
			return
		}
		if err := m.act.Answer(chat, q.request, raw); err != nil {
			q.notice = err.Error()
			return
		}
		t.question = nil
	}
	answer := func(value string) {
		if strings.TrimSpace(value) == "" {
			q.notice = "Type an answer first."
			return
		}
		q.values[q.index] = value
		if q.index+1 < len(q.items) {
			q.goTo(q.index + 1)
			return
		}
		b, _ := json.Marshal(q.values)
		submit(string(b))
	}
	if q.editing {
		switch key.String() {
		case "esc":
			if len(q.input.text) == 0 {
				return m.cancelRequest(chat, t, q.request)
			}
			if accepted, cmd := m.pressEscape(t, true); !accepted {
				return cmd
			}
			q.input, q.notice = editor{}, ""
		case "enter":
			answer(string(q.input.text))
		case "ctrl+p", "ctrl+v", "f4":
			id, index := q.request, q.index
			return func() tea.Msg { text, err := images.ClipboardText(); return questionPaste{chat, id, text, index, err} }
		default:
			if key.Paste {
				q.input.insert(plain(string(key.Runes)))
			} else {
				q.input.key(key)
			}
			q.notice = ""
		}
		return nil
	}
	switch key.String() {
	case "up":
		q.pick = max(0, q.pick-1)
		q.reveal = true
	case "down":
		q.pick = min(other, q.pick+1)
		q.reveal = true
	case "pgup":
		q.scroll = max(0, q.scroll-max(1, m.height/3))
		q.reveal = false
	case "pgdown":
		q.scroll += max(1, m.height/3)
		q.reveal = false
	case "left":
		if q.index > 0 {
			q.goTo(q.index - 1)
		}
	case "esc":
		return m.cancelRequest(chat, t, q.request)
	case "enter":
		if q.pick < 0 {
			return nil
		}
		if q.pick == other {
			q.editing = true
			q.notice = ""
			return nil
		}
		answer(item.Options[q.pick].Label)
	default:
		if key.Paste || key.Type == tea.KeyRunes {
			q.pick = other
			q.editing = true
			q.reveal = true
			q.input = editor{}
			q.input.insert(plain(string(key.Runes)))
		}
	}
	return nil
}

func (m *Model) questionRows(q *questionPage, height int) []string {
	item := q.items[q.index]
	heading := iris.Bold(true).Render(fmt.Sprintf(uiLabel("  ◇  Question %d/%d"), q.index+1, len(q.items)))
	textWidth := max(4, m.width-6)
	var lines []string
	for _, s := range markdownRows(item.Question, textWidth) {
		lines = append(lines, "   "+s)
	}
	lines = append(lines, "")
	pickAt := -1
	for i := 0; i <= len(item.Options); i++ {
		label, description := "Write an answer…", ""
		if i < len(item.Options) {
			label = item.Options[i].Label
			description = item.Options[i].Description
		}
		prefix := "     "
		style := low
		if i == q.pick {
			pickAt = len(lines)
			prefix = "   " + focusMarker() + " "
			style = mint.Bold(true)
		}
		for _, s := range strings.Split(ansi.Wrap(line(label), textWidth, ""), "\n") {
			lines = append(lines, prefix+style.Render(s))
			prefix = "     "
		}
		if i == q.pick && description != "" && !q.editing {
			for _, s := range markdownRows(description, textWidth) {
				lines = append(lines, "     "+s)
			}
		}
	}
	if q.editing {
		for _, s := range editLines(q.input, m.width-3, 3) {
			lines = append(lines, "   "+accent.Render(uiLabel("┃ "))+s)
		}
	}
	hint := uiLabel("↑↓ choose   Enter answer   Esc stop turn")
	if q.index > 0 {
		hint += uiLabel("   ← previous")
	}
	if q.editing {
		hint = "Enter answer   Ctrl+J newline   Esc stop turn"
		if len(q.input.text) > 0 {
			hint = "Enter answer   Ctrl+J newline   Esc twice to clear"
			if g := m.stopGesture; g.clear && g.thread.question == q && !m.now().After(g.until) {
				hint = "Esc again to clear answer"
			}
		}
	}
	tail := strings.Split(ansi.Wrap("  "+hint, max(1, m.width-1), ""), "\n")
	if q.notice != "" {
		tail = append([]string{alert.Render("  " + line(q.notice))}, tail...)
	}
	capacity := max(1, height-1-len(tail))
	if q.editing {
		q.scroll = len(lines) - capacity
	} else if q.reveal && pickAt >= 0 {
		if pickAt < q.scroll {
			q.scroll = pickAt
		} else if pickAt >= q.scroll+capacity {
			q.scroll = pickAt - capacity + 1
		}
	}
	q.scroll = max(0, min(max(0, len(lines)-capacity), q.scroll))
	q.reveal = false
	if len(lines) > capacity {
		heading += low.Render("  PgUp/PgDn")
	}
	rows := append([]string{heading}, lines[q.scroll:min(len(lines), q.scroll+capacity)]...)
	for _, s := range tail {
		rows = append(rows, low.Render(s))
	}
	return rows
}
