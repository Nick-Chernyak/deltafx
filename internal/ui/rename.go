package ui

import (
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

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
	inline           bool
	scroll           int // terminal cells to the left of the inline name field
}

type renameResult struct {
	serial int
	state  State
	err    error
}

func (m *Model) beginRename(target tabRef, title string) tea.Cmd {
	if !m.startRename(target, false) || title == "" {
		return nil
	}
	m.insertName(title)
	return m.saveName()
}

func (m *Model) startRename(target tabRef, inline bool) bool {
	field, current := target.name(m.state)
	if field == nil {
		return false
	}
	m.begin("rename")
	m.dialog.rename = renameForm{target: target, selected: true, inline: inline}
	m.dialog.input.insert(current)
	return true
}

func (m *Model) beginSidebarRename(target tabRef) tea.Cmd {
	if m.startRename(target, true) {
		m.nav.focus = true
		m.pointNavigator(target)
	}
	return nil
}

func (m *Model) inlineRename() bool {
	return m.dialog.kind == "rename" && m.dialog.rename.inline
}

func (m *Model) finishRename() {
	if m.inlineRename() {
		m.nav.focus = true
		m.pointNavigator(m.dialog.rename.target)
	}
	m.status, m.dialog = "", dialog{}
}

func (m *Model) insertName(text string) {
	text = line(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	if text == "" {
		return
	}
	d := &m.dialog
	if d.rename.selected {
		d.rename.scroll = 0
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
		m.finishRename()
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
			} else if !d.rename.inline || !editNameCluster(&d.input, k.String()) {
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
		m.finishRename()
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
	m.finishRename()
	if old != nil && saved != nil {
		if target.chat == "" {
			*old = *saved
		} else {
			m.setChatTitle(target.chat, *saved)
		}
	}
}

// An explicit rename and an incoming title event both update one label. Keep
// the rest of the live tab state, including edits that arrived in the meantime.
func (m *Model) setChatTitle(id, title string) {
	for wi := range m.state.Workspaces {
		w := &m.state.Workspaces[wi]
		for i := range w.Chats {
			c := &w.Chats[i]
			if c.ID != id {
				continue
			}
			if c.Title == title {
				return
			}
			var selected tabRef
			if m.nav.focus {
				items := m.navItems()
				if m.nav.cursor >= 0 && m.nav.cursor < len(items) {
					selected = items[m.nav.cursor].target(m.state)
				}
			}
			c.Title = title
			w.updateBranchPaths(c)
			if selected.workspace != "" {
				// Changing a title can reorder siblings.
				m.pointNavigator(selected)
			}
			return
		}
	}
}

func (w *Workspace) updateBranchPaths(renamed *Chat) {
	if renamed.SessionID == "" {
		return
	}
	children := make(map[string][]*Chat)
	var parent *Chat
	for i := 0; i < len(w.Chats)+len(w.SavedBranchChats); i++ {
		c := w.navChat(i)
		if c.BranchParentID != "" {
			children[c.BranchParentID] = append(children[c.BranchParentID], c)
		}
		if c.SessionID != "" && c.SessionID == renamed.BranchParentID {
			parent = c
		}
	}
	path := navChatTitle(*renamed)
	if parent != nil {
		base := parent.BranchPath
		if base == "" {
			base = navChatTitle(*parent)
		}
		path = base + " › " + path
		renamed.BranchPath = path
	}
	var visit func(string, string)
	visit = func(id, path string) {
		next := children[id]
		delete(children, id)
		for _, c := range next {
			c.BranchPath = path + " › " + navChatTitle(*c)
			visit(c.SessionID, c.BranchPath)
		}
	}
	visit(renamed.SessionID, path)
}

// Treat a combined accent or a joined emoji as one character under the caret.
func editNameCluster(e *editor, key string) bool {
	forward := key == "right" || key == "delete"
	if !forward && key != "left" && key != "backspace" && key != "ctrl+h" {
		return false
	}
	to := 0
	for rest := string(e.text); rest != ""; {
		cluster, _ := ansi.FirstGraphemeCluster(rest, ansi.GraphemeWidth)
		next := to + utf8.RuneCountInString(cluster)
		if !forward && next >= e.pos {
			break
		}
		to = next
		if forward && to > e.pos {
			break
		}
		rest = rest[len(cluster):]
	}
	if key == "delete" || key == "backspace" || key == "ctrl+h" {
		start, end := min(e.pos, to), max(e.pos, to)
		e.text = append(e.text[:start], e.text[end:]...)
		to = start
	}
	e.pos = to
	return true
}

// Include both fixed gaps around the label. They double as selection
// delimiters on output devices which cannot draw reverse video.
func (m *Model) inlineNameField(width int) string {
	d := &m.dialog
	if d.rename.selected {
		text := ansi.Truncate(string(d.input.text), width, "")
		pad := strings.Repeat(" ", width-ansi.StringWidth(text))
		if lipgloss.ColorProfile() == termenv.Ascii {
			return "[" + text + "]" + pad
		}
		return " " + navSurface.Reverse(true).Render(text) + pad + " "
	}
	before, after := string(d.input.text[:d.input.pos]), string(d.input.text[d.input.pos:])
	left := ansi.StringWidth(before)
	maxScroll := max(0, left+ansi.StringWidth(after)+1-width)
	offset := min(left, maxScroll, max(d.rename.scroll, left+1-width))
	d.rename.scroll = 0
	for d.rename.scroll < offset && before != "" {
		cluster, cells := ansi.FirstGraphemeCluster(before, ansi.GraphemeWidth)
		before = before[len(cluster):]
		d.rename.scroll += cells
	}
	caret := accent.Render(oneCellGlyph("▏", "|"))
	after = ansi.Truncate(after, max(0, width-1-ansi.StringWidth(before)), "")
	return " " + fill(before+caret+after, width) + " "
}

func (m *Model) inlineNameHints(width int) [3]string {
	label := "Rename workspace"
	if m.dialog.rename.target.chat != "" {
		label = "Rename chat"
	}
	hints := [3]string{"  " + label, "  Enter save", "  Esc cancel"}
	if m.dialog.rename.saving {
		hints = [3]string{"  " + label, "  Saving", ""}
	}
	for i := range hints {
		hints[i] = fill(navMuted.Render(hints[i]), width)
	}
	if m.status != "" {
		rows := strings.Split(ansi.Wrap("! "+line(m.status), width-2, ""), "\n")
		for i := range min(len(rows), len(hints)) {
			hints[i] = fill(alert.Render("  "+rows[i]), width)
		}
	}
	return hints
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
		rows = append(rows, " "+focusMarker()+" "+row)
	}
	if m.status != "" {
		rows = append(rows, alert.Render(" ! "+line(m.status)))
	}
	if d.rename.saving {
		return append(rows, "", low.Render(" Saving…"))
	}
	return append(rows, "", low.Render(uiLabel(" Enter save · Esc cancel")))
}
