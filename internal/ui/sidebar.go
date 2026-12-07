package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Leave a useful transcript width before making the navigator a permanent column.
const splitAt = 68
const sidebarFirstRow = 3

type sidebar struct {
	focus          bool
	cursor, offset int
	folded         map[string]bool
}

type navItem struct{ wi, ci int }

func (m *Model) railWidth() int {
	if m.width < splitAt {
		if m.nav.focus && m.dialog.kind == "" {
			return m.width
		}
		return 0
	}
	return min(31, max(21, m.width/4))
}

func (m *Model) chatWidth() int {
	if m.width < splitAt {
		return m.width
	}
	return m.width - m.railWidth() - 1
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
	items := m.navItems()
	m.nav.cursor = 0
	for i, item := range items {
		w := m.state.Workspaces[item.wi]
		if w.ID == m.state.ActiveWorkspace && (item.ci < 0 || w.Chats[item.ci].ID == w.ActiveChat) {
			m.nav.cursor = i
		}
	}
	m.showNavCursor(len(items))
}

func (m *Model) navCapacity() int { return max(1, m.height-sidebarFirstRow-3) }

func (m *Model) showNavCursor(count int) {
	m.nav.cursor = max(0, min(max(0, count-1), m.nav.cursor))
	page := m.navCapacity()
	m.nav.offset = max(0, min(m.nav.offset, m.nav.cursor))
	if m.nav.cursor >= m.nav.offset+page {
		m.nav.offset = m.nav.cursor - page + 1
	}
	m.nav.offset = min(m.nav.offset, max(0, count-page))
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
	m.showNavCursor(len(items))
}

func (m *Model) navKey(k tea.KeyMsg) (bool, tea.Cmd) {
	switch k.String() {
	case "f3", "ctrl+n":
		m.nav.focus = !m.nav.focus
		if m.nav.focus {
			m.syncNavigator()
		}
		return true, nil
	}
	if !m.nav.focus {
		return false, nil
	}
	items := m.navItems()
	m.showNavCursor(len(items))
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
	case "left", "h", "right", "l", "enter":
		if len(items) == 0 {
			return true, nil
		}
		item := items[m.nav.cursor]
		switch k.String() {
		case "left", "h":
			m.fold(item.wi, item.ci < 0)
		case "right", "l":
			if item.ci < 0 {
				m.fold(item.wi, false)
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
				m.nav.focus = false
				return true, m.confirmDelete(id)
			}
		}
	case "f4", "f7", "ctrl+d", "ctrl+p", "ctrl+v", "ctrl+t", "ctrl+o", "ctrl+y", "ctrl+q", "ctrl+c", "ctrl+k", "ctrl+g", "f1":
		m.nav.focus = false
		return false, nil
	}
	m.showNavCursor(len(m.navItems()))
	return true, nil
}

var (
	navBackground = lipgloss.AdaptiveColor{Light: "#F1F4F4", Dark: "#171C24"}
	navSurface    = lipgloss.NewStyle().Background(navBackground)
	navMuted      = navSurface.Foreground(lipgloss.AdaptiveColor{Light: "#59666F", Dark: "#9AA9B3"})
	navBrand      = navSurface.Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#1B604E", Dark: "#B6F3CE"})
	navGroup      = navSurface.Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#333F46", Dark: "#CFD9DB"})
	navActive     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#174C40", Dark: "#BAEFD8"}).Background(lipgloss.AdaptiveColor{Light: "#D3E7DF", Dark: "#273D37"})
	navCursor     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#4A365F", Dark: "#EEE0FC"}).Background(lipgloss.AdaptiveColor{Light: "#E5DCF1", Dark: "#3B3248"})
)

func fill(s string, width int) string {
	s = crop(s, width)
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}

func (m *Model) sidebarRows(width int) []string {
	rows := make([]string, m.height)
	for i := range rows {
		rows[i] = navSurface.Render(strings.Repeat(" ", width))
	}
	rows[0] = navBrand.Render(fill(padBetween("  Δf", "=^.^=  ", width), width))
	rows[1] = rule.Background(navSurface.GetBackground()).Render(strings.Repeat("─", width))
	rows[2] = navMuted.Render(fill(padBetween("  WORKSPACES", "+  ", width), width))
	items := m.navItems()
	capacity := m.navCapacity()
	offset := min(m.nav.offset, max(0, len(items)-capacity))
	for i := offset; i < min(len(items), offset+capacity); i++ {
		item := items[i]
		w := m.state.Workspaces[item.wi]
		var name, tag string
		style := navMuted
		if item.ci < 0 {
			arrow := "▾"
			if m.nav.folded[w.ID] {
				arrow = "▸"
			}
			name = " " + arrow + " " + line(workName(w.Path))
			style = navGroup
		} else {
			c := w.Chats[item.ci]
			active := m.state.ActiveWorkspace == w.ID && w.ActiveChat == c.ID
			name = strings.TrimSpace(line(c.Title))
			if name == "" {
				name = "New chat"
			}
			if active {
				style = navActive
				name = " ┃ " + name
			} else {
				name = "   · " + name
			}
			if t := m.threads[c.ID]; t != nil {
				switch {
				case len(t.pending) > 0 || t.question != nil:
					tag = " ! "
				case t.busy:
					tag = " ● "
				case t.hasDraft():
					tag = " * "
				}
			}
		}
		if m.nav.focus && i == m.nav.cursor {
			style = navCursor
			name = "›" + strings.TrimPrefix(name, " ")
		}
		left := fill(name, max(0, width-ansi.StringWidth(tag)))
		rows[sidebarFirstRow+i-offset] = style.Render(left + tag)
	}
	rows[m.height-3] = rule.Background(navSurface.GetBackground()).Render(strings.Repeat("─", width))
	rows[m.height-2] = navGroup.Render(fill(padBetween("  + New chat", "Ctrl+T  ", width), width))
	rows[m.height-1] = navMuted.Render(fill(padBetween("  History", "Ctrl+Y  ", width), width))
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
		m.nav.offset = min(max(0, m.nav.offset+delta), max(0, len(items)-m.navCapacity()))
		return true, nil
	}
	if v.Button != tea.MouseButtonLeft || v.Action != tea.MouseActionPress {
		return true, nil
	}
	switch v.Y {
	case 2:
		if v.X >= width-4 {
			m.nav.focus = false
			m.begin("workspace")
		}
	case m.height - 2:
		m.nav.focus = false
		if m.workspace() == nil {
			m.begin("workspace")
		} else {
			return true, m.providerPicker()
		}
	case m.height - 1:
		m.nav.focus = false
		return true, m.historyCommand("")
	default:
		i := min(m.nav.offset, max(0, len(items)-m.navCapacity())) + v.Y - sidebarFirstRow
		if v.Y < sidebarFirstRow || v.Y >= sidebarFirstRow+m.navCapacity() || i < 0 || i >= len(items) {
			return true, nil
		}
		item := items[i]
		w := m.state.Workspaces[item.wi]
		if item.ci < 0 && v.X < 3 {
			m.fold(item.wi, !m.nav.folded[w.ID])
			return true, nil
		}
		m.nav.focus = false
		return true, m.choose(item.wi, item.ci)
	}
	return true, nil
}
