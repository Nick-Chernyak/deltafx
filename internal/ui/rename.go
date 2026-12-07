package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"deltafx/internal/images"
)

type tabRef struct{ workspace, chat string }

func (w Workspace) displayName() string {
	if name := strings.TrimSpace(line(w.Title)); name != "" {
		return name
	}
	return line(workName(w.Path))
}

// Keep IDs through the edit. A worker or another tab can refresh the catalog
// while the form is open, changing the position of the highlighted row.
func (target tabRef) name(s State) (field *string, displayed string) {
	for i := range s.Workspaces {
		w := &s.Workspaces[i]
		if w.ID != target.workspace {
			continue
		}
		if target.chat == "" {
			return &w.Title, w.displayName()
		}
		for j := range w.Chats {
			c := &w.Chats[j]
			if c.ID == target.chat {
				return &c.Title, navChatTitle(*c)
			}
		}
		break
	}
	return nil, ""
}

type renameForm struct {
	target           tabRef
	selected, saving bool
}

type renameResult struct {
	serial int
	state  State
	err    error
}

func (m *Model) beginRename(target tabRef, title string) tea.Cmd {
	field, current := target.name(m.state)
	if field == nil {
		return nil
	}
	m.begin("rename")
	m.dialog.rename = renameForm{target: target, selected: true}
	m.dialog.input.insert(current)
	if title == "" {
		return nil
	}
	m.insertName(title)
	return m.saveName()
}

func (m *Model) insertName(text string) {
	text = line(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	if text == "" {
		return
	}
	d := &m.dialog
	if d.rename.selected {
		d.input = editor{}
		d.rename.selected = false
	}
	d.input.insert(text)
	m.status = ""
}

func (m *Model) renameKey(k tea.KeyMsg) tea.Cmd {
	d := &m.dialog
	if d.rename.saving {
		return nil
	}
	switch {
	case k.Paste:
		m.insertName(string(k.Runes))
	case k.String() == "enter":
		return m.saveName()
	case k.String() == "esc":
		m.status, m.dialog = "", dialog{}
	case k.Type == tea.KeyRunes:
		m.insertName(string(k.Runes))
	case k.Type == tea.KeySpace:
		m.insertName(" ")
	default:
		switch k.String() {
		case "ctrl+a":
			d.rename.selected = true
			return nil
		case "f4", "ctrl+v", "ctrl+p", "shift+insert":
			serial := d.serial
			return func() tea.Msg { s, err := images.ClipboardText(); return pathPaste{serial, s, err} }
		case "left", "right", "home", "end", "backspace", "delete", "ctrl+h", "ctrl+w", "alt+backspace", "ctrl+e":
			if d.rename.selected {
				d.rename.selected = false
				switch k.String() {
				case "left", "home":
					d.input.pos = 0
				case "right", "end", "ctrl+e":
					d.input.pos = len(d.input.text)
				default:
					d.input = editor{}
				}
			} else {
				d.input.key(k)
			}
			m.status = ""
		}
	}
	return nil
}

func (m *Model) saveName() tea.Cmd {
	d := &m.dialog
	title := strings.TrimSpace(string(d.input.text))
	if title == "" {
		m.status = "Enter a name."
		return nil
	}
	target := d.rename.target
	if _, current := target.name(m.state); current == title {
		m.status, m.dialog = "", dialog{}
		return nil
	}
	if m.act.Rename == nil {
		m.status = "Renaming is unavailable."
		return nil
	}
	d.rename.saving = true
	serial, rename := d.serial, m.act.Rename
	return func() tea.Msg {
		state, err := rename(target.workspace, target.chat, title)
		return renameResult{serial, state, err}
	}
}

func (m *Model) renamed(v renameResult) {
	d := &m.dialog
	if d.kind != "rename" || d.serial != v.serial {
		return
	}
	if v.err != nil {
		d.rename.saving = false
		m.status = v.err.Error()
		return
	}
	// Apply only the committed label. Other state may already have moved on
	// (e.g. background titles, live drafts or an incoming approval).
	target := d.rename.target
	old, _ := target.name(m.state)
	saved, _ := target.name(v.state)
	m.status, m.dialog = "", dialog{}
	if old != nil && saved != nil {
		*old = *saved
	}
}

func (m *Model) renamePanel() []string {
	d := &m.dialog
	title := " Rename workspace"
	if d.rename.target.chat != "" {
		title = " Rename chat"
	}
	rows := []string{mint.Bold(true).Render(title), ""}
	caret := uiLabel("▏")
	if d.rename.selected {
		caret = ""
	}
	for _, row := range renderEditor(d.input, m.width, 3, caret) {
		if d.rename.selected {
			row = chatOn.Reverse(true).Render(row)
		}
		rows = append(rows, uiLabel(" › ")+row)
	}
	if m.status != "" {
		rows = append(rows, alert.Render(" ! "+line(m.status)))
	}
	if d.rename.saving {
		return append(rows, "", low.Render(" Saving…"))
	}
	return append(rows, "", low.Render(uiLabel(" Enter save · Esc cancel")))
}
