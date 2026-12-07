package ui

import (
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Leave a useful transcript width before making the navigator a permanent column.
const splitAt = 68
const sidebarLabelRow = 2
const sidebarFirstRow = 4

type sidebar struct {
	focus, hidden  bool
	cursor, offset int
	folded         map[string]bool
}

type navItem struct{ wi, ci int }

func (item navItem) target(s State) tabRef {
	w := s.Workspaces[item.wi]
	target := tabRef{workspace: w.ID}
	if item.ci >= 0 {
		target.chat = w.Chats[item.ci].ID
	}
	return target
}

func (m *Model) railWidth() int {
	focused := m.nav.focus && m.dialog.kind == ""
	if m.width < splitAt {
		if focused {
			return m.width
		}
		return 0
	}
	if m.nav.hidden && !focused {
		return 0
	}
	return min(26, max(18, m.width/4))
}

func (m *Model) chatWidth() int {
	rail := m.railWidth()
	if rail == 0 || rail == m.width {
		return m.width
	}
	return m.width - rail - 1
}

func (m *Model) navItems() []navItem {
	var items []navItem
	for wi, w := range m.state.Workspaces {
		items = append(items, navItem{wi, -1})
		if !m.nav.folded[w.ID] {
			for ci := range w.Chats {
				items = append(items, navItem{wi, ci})
			}
		}
	}
	return items
}

func (m *Model) syncNavigator() {
	var target tabRef
	if w := m.workspace(); w != nil {
		target = tabRef{w.ID, w.ActiveChat}
	}
	m.pointNavigator(target)
}

func (m *Model) pointNavigator(target tabRef) {
	items := m.navItems()
	m.nav.cursor = 0
	for i, item := range items {
		row := item.target(m.state)
		if row.workspace == target.workspace && (row.chat == "" || row.chat == target.chat) {
			m.nav.cursor = i
		}
	}
	m.showNavCursor(items)
}

func (m *Model) navCapacity() int { return max(1, m.height-sidebarFirstRow-3) }

// Workspace groups have one spacer row between them. The cursor addresses
// selectable items; the scroll offset and mouse address displayed rows.
func navRow(items []navItem, i int) int { return i + items[i].wi }

func navItemAtOrAfter(items []navItem, row int) int {
	return sort.Search(len(items), func(i int) bool { return navRow(items, i) >= row })
}

func (m *Model) maxNavOffset(items []navItem) int {
	if len(items) == 0 {
		return 0
	}
	return max(0, navRow(items, len(items)-1)+1-m.navCapacity())
}

func (m *Model) showNavCursor(items []navItem) {
	if len(items) == 0 {
		m.nav.cursor, m.nav.offset = 0, 0
		return
	}
	m.nav.cursor = max(0, min(len(items)-1, m.nav.cursor))
	row := navRow(items, m.nav.cursor)
	m.nav.offset = min(max(0, m.nav.offset), min(row, m.maxNavOffset(items)))
	m.nav.offset = max(m.nav.offset, row-m.navCapacity()+1)
}

func (m *Model) fold(wi int, closed bool) {
	w := m.state.Workspaces[wi]
	if m.nav.folded == nil {
		m.nav.folded = map[string]bool{}
	}
	m.nav.folded[w.ID] = closed
	items := m.navItems()
	for i, item := range items {
		if item.wi == wi && item.ci < 0 {
			m.nav.cursor = i
			break
		}
	}
	m.showNavCursor(items)
}

func (m *Model) navKey(k tea.KeyMsg) (bool, tea.Cmd) {
	switch k.String() {
	case "f3":
		if m.width < splitAt {
			m.nav.focus = !m.nav.focus
		} else {
			m.nav.hidden = m.railWidth() > 0
			m.nav.focus = false
		}
		return true, nil
	case "ctrl+n":
		m.nav.focus = !m.nav.focus
		if m.nav.focus {
			m.syncNavigator()
		}
		return true, nil
	}
	if !m.nav.focus {
		return false, nil
	}
	if k.Paste {
		m.nav.focus = false
		return false, nil
	}
	items := m.navItems()
	m.showNavCursor(items)
	switch k.String() {
	case "esc", "tab", "shift+tab":
		m.nav.focus = false
	case "up", "k":
		m.nav.cursor--
	case "down", "j":
		m.nav.cursor++
	case "home":
		m.nav.cursor = 0
	case "end":
		m.nav.cursor = len(items) - 1
	case "pgup":
		m.nav.cursor -= m.navCapacity()
	case "pgdown":
		m.nav.cursor += m.navCapacity()
	case "f2", "r", "R":
		if len(items) > 0 {
			return true, m.beginRename(items[m.nav.cursor].target(m.state), "")
		}
	case "i", "I":
		if len(items) > 0 {
			item := items[m.nav.cursor]
			w := m.state.Workspaces[item.wi]
			details := line(w.Path)
			if w.Title != "" {
				details = w.displayName() + "\n" + details
			}
			if item.ci >= 0 {
				details += "\n\n" + navChatTitle(w.Chats[item.ci])
			}
			m.showOutput("Workspace / chat", details)
		}
	case "left", "h", "right", "l", "enter":
		if len(items) == 0 {
			return true, nil
		}
		item := items[m.nav.cursor]
		switch k.String() {
		case "left", "h":
			m.fold(item.wi, item.ci < 0)
			return true, nil
		case "right", "l":
			if item.ci < 0 {
				m.fold(item.wi, false)
				return true, nil
			}
		case "enter":
			m.nav.focus = false
			return true, m.choose(item.wi, item.ci)
		}
	case "delete":
		if len(items) > 0 {
			item := items[m.nav.cursor]
			if item.ci >= 0 {
				id := m.state.Workspaces[item.wi].Chats[item.ci].ID
				return true, m.confirmDelete(id)
			}
		}
	case "f4", "ctrl+p", "ctrl+v", "alt+v", "shift+insert":
		m.nav.focus = false
		return false, nil
	case "f7", "ctrl+d", "ctrl+t", "ctrl+o", "ctrl+y", "ctrl+q", "ctrl+c", "ctrl+k", "ctrl+g", "f1":
		return false, nil
	}
	m.showNavCursor(items)
	return true, nil
}

var (
	navSurface = lipgloss.NewStyle()
	navMuted   = navSurface.Faint(true)
	navBrand   = navSurface.Bold(true)
	navGroup   = navSurface
	navActive  = navSurface.Bold(true)
	navCursor  = navSurface.Underline(true)
)

func navChatTitle(c Chat) string {
	if name := strings.TrimSpace(line(c.Title)); name != "" {
		return name
	}
	return "New chat"
}

func needsInput(t *thread) bool {
	return t != nil && (len(t.pending) > 0 || t.question != nil)
}

func (m *Model) backgroundInput() int {
	current := activeChat(m.workspace())
	count := 0
	for id, t := range m.threads {
		if (current == nil || id != current.ID) && needsInput(t) {
			count++
		}
	}
	return count
}

func fill(s string, width int) string {
	s = crop(s, width)
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}

func (m *Model) sidebarRows(width int) []string {
	rows := make([]string, m.height)
	for i := range rows {
		rows[i] = strings.Repeat(" ", width)
	}
	rows[0] = padBetween(navBrand.Render("  Δf"), navMuted.Render(uiLabel("‹  ")), width)
	rows[sidebarLabelRow] = padBetween(navMuted.Render("  workspaces"), "+  ", width)
	items := m.navItems()
	capacity := m.navCapacity()
	offset := min(m.nav.offset, m.maxNavOffset(items))
	for i := navItemAtOrAfter(items, offset); i < len(items); i++ {
		row := navRow(items, i) - offset
		if row >= capacity {
			break
		}
		item := items[i]
		w := m.state.Workspaces[item.wi]
		var name, tag string
		style := navMuted
		if item.ci < 0 {
			arrow := uiLabel("⌄")
			if m.nav.folded[w.ID] {
				arrow = uiLabel("▸")
				for _, c := range w.Chats {
					if needsInput(m.threads[c.ID]) {
						tag = "! "
						break
					}
				}
			}
			name = "  " + arrow + " " + w.displayName()
			style = navGroup
		} else {
			c := w.Chats[item.ci]
			active := m.state.ActiveWorkspace == w.ID && w.ActiveChat == c.ID
			name = navChatTitle(c)
			if active {
				style = navActive
				name = uiLabel("   › ") + name
			} else {
				name = "     " + name
			}
			if t := m.threads[c.ID]; t != nil && (!active || m.nav.focus) {
				switch {
				case needsInput(t):
					tag = " ! "
				case t.busy:
					tag = uiLabel(" ◌ ")
				case t.hasDraft():
					tag = " * "
				}
			}
		}
		if m.nav.focus && i == m.nav.cursor {
			style = navCursor
			name = ">" + strings.TrimPrefix(name, " ")
		}
		textWidth := width - ansi.StringWidth(tag) - 1
		left := crop(name, textWidth)
		rows[sidebarFirstRow+row] = fill(style.Render(left), textWidth) + tag + " "
	}
	if m.nav.focus {
		hint := "  F2 rename"
		if width >= 23 {
			hint += " · I details"
		}
		rows[m.height-3] = fill(navMuted.Render(uiLabel(hint)), width)
	}
	rows[m.height-2] = navMuted.Render(fill(padBetween("  + New chat", "Ctrl+T ", width), width))
	rows[m.height-1] = navMuted.Render(fill(padBetween("  History", "Ctrl+Y ", width), width))
	return rows
}

func (m *Model) navMouse(v tea.MouseMsg) (bool, tea.Cmd) {
	width := m.railWidth()
	if width == 0 || v.X >= width || v.X < 0 {
		return false, nil
	}
	items := m.navItems()
	if tea.MouseEvent(v).IsWheel() {
		delta := 0
		switch v.Button {
		case tea.MouseButtonWheelUp:
			delta = -3
		case tea.MouseButtonWheelDown:
			delta = 3
		}
		m.nav.offset = min(max(0, m.nav.offset+delta), m.maxNavOffset(items))
		return true, nil
	}
	if v.Button != tea.MouseButtonLeft || v.Action != tea.MouseActionPress {
		return true, nil
	}
	switch v.Y {
	case 0:
		if v.X >= width-4 {
			m.navKey(tea.KeyMsg{Type: tea.KeyF3})
		}
	case sidebarLabelRow:
		if v.X >= width-4 {
			m.begin("workspace")
		}
	case m.height - 2:
		if m.workspace() == nil {
			m.begin("workspace")
		} else {
			return true, m.providerPicker()
		}
	case m.height - 1:
		return true, m.historyCommand("")
	default:
		if v.Y < sidebarFirstRow || v.Y >= sidebarFirstRow+m.navCapacity() {
			return true, nil
		}
		row := min(m.nav.offset, m.maxNavOffset(items)) + v.Y - sidebarFirstRow
		i := navItemAtOrAfter(items, row)
		if i >= len(items) || navRow(items, i) != row {
			return true, nil
		}
		item := items[i]
		w := m.state.Workspaces[item.wi]
		if item.ci < 0 && v.X < 4 {
			m.fold(item.wi, !m.nav.folded[w.ID])
			return true, nil
		}
		m.nav.focus = false
		return true, m.choose(item.wi, item.ci)
	}
	return true, nil
}
