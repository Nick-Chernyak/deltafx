package ui

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"deltafx/internal/engine"
	"deltafx/internal/images"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type copyResult struct {
	id  string
	err error
}

func (m *Model) copyChatText(id, text string) tea.Cmd {
	copyFn := m.act.CopyText
	if copyFn == nil {
		copyFn = images.CopyText
	}
	// Keep original Markdown, code indentation and newlines when copying a message.
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' {
			return -1
		}
		return r
	}, ansi.Strip(text))
	return func() tea.Msg { return copyResult{id, copyFn(text)} }
}
func (m *Model) copyPicker(id string) tea.Cmd {
	t := m.threads[id]
	if t == nil || len(t.entries) == 0 {
		m.status = "No messages to copy."
		return nil
	}
	opt := ConfigOption{ID: "copy-choice", Name: "Copy from chat"}
	for i := len(t.entries) - 1; i >= 0; i-- {
		e := t.entries[i]
		if e.Text == "" {
			continue
		}
		role := e.Role
		switch role {
		case "assistant", "text":
			role = "Δf"
		case "user":
			role = "Prompt"
		case "tool":
			role = "Action"
		}
		preview := []rune(strings.Join(strings.Fields(plain(e.Text)), " "))
		if len(preview) > 90 {
			preview = append(preview[:89], '…')
		}
		opt.Options = append(opt.Options, engine.ConfigValue{Value: strconv.Itoa(i), Name: role + "  " + string(preview)})
	}
	opt.Options = append(opt.Options, engine.ConfigValue{Value: "all", Name: "Entire conversation"})
	m.chooseSetting(id, opt)
	return nil
}
func (m *Model) copyChosen(id, value string) tea.Cmd {
	m.dialog = dialog{}
	t := m.threads[id]
	if t == nil {
		return nil
	}
	if value == "all" {
		var messages []string
		for _, e := range t.entries {
			if e.Text != "" {
				messages = append(messages, e.Text)
			}
		}
		return m.copyChatText(id, strings.Join(messages, "\n\n"))
	}
	i, err := strconv.Atoi(value)
	if err != nil || i < 0 || i >= len(t.entries) {
		return nil
	}
	return m.copyChatText(id, t.entries[i].Text)
}

func (m *Model) confirmDelete(id string) tea.Cmd {
	if t := m.threads[id]; t != nil && (t.busy || t.loading) {
		m.status = "Finish or cancel the turn before deleting the chat."
		return nil
	}
	for _, w := range m.state.Workspaces {
		for _, c := range w.Chats {
			if c.ID == id {
				m.chooseSetting(id, ConfigOption{ID: "confirm-delete", Name: fmt.Sprintf("Delete “%s”?", line(c.Title)), Options: []engine.ConfigValue{{Value: "keep", Name: "Keep chat"}, {Value: "delete", Name: "Delete permanently", Description: "Remove this chat, its history and all of its worker conversations. Forks are kept."}}})
				return nil
			}
		}
	}
	return nil
}
