package ui

import (
	"deltafx/internal/engine"

	tea "github.com/charmbracelet/bubbletea"
)

// Use the same targets as the mouse hit map. A wrapped or repeated link
// appears once; separate headings in the same file remain separate choices.
func (m *Model) documentLinkPicker(id string, t *thread, query string) tea.Cmd {
	o := ConfigOption{ID: "document-link", Name: "Open a workspace document"}
	seen := make(map[documentTarget]bool)
	width := m.chatWidth()
	for i := len(t.entries) - 1; i >= 0; i-- {
		e := &t.entries[i]
		if e.Role != "assistant" && e.Role != "text" {
			continue
		}
		for row := range e.rows(width) {
			for _, span := range e.documentSpans(row) {
				target := span.target
				if seen[target] {
					continue
				}
				seen[target] = true
				name := target.path
				if target.anchor != "" {
					name += "#" + target.anchor
				}
				o.Options = append(o.Options, engine.ConfigValue{Name: name, Value: target.path + "\x00" + target.anchor})
			}
		}
	}
	if len(o.Options) == 0 {
		t.status = "No workspace Markdown links in this chat."
		return nil
	}
	m.chooseSetting(id, o)
	m.dialog.input.insert(query)
	return nil
}
