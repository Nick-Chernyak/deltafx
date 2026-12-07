package ui

import (
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// Leave a useful transcript width before making the navigator a permanent column.
const splitAt = 68
const sidebarLabelRow = 2
const sidebarFirstRow = 4

type sidebar struct {
	focus, hidden  bool
	cursor, offset int
	folded         map[string]bool
	renameClick    sidebarSelection
}

type sidebarSelection struct {
	target tabRef
	at     time.Time
}

func (s *sidebar) clearRenameClick() { s.renameClick = sidebarSelection{} }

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
	focused := m.nav.focus && (m.dialog.kind == "" || m.inlineRename())
	if m.width < splitAt {
		if !focused {
			return 0
		}
		// An 18-cell tree and its divider still leave a usable 22-cell chat.
		if m.width < 18+1+22 {
			return m.width
		}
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
		m.nav.clearRenameClick()
		if m.width < splitAt {
			m.nav.focus = !m.nav.focus
		} else {
			m.nav.hidden = m.railWidth() > 0
			m.nav.focus = false
		}
		return true, nil
	case "ctrl+n":
		m.nav.clearRenameClick()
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
		m.nav.clearRenameClick()
		m.nav.focus = false
		return false, nil
	}
	items := m.navItems()
	m.showNavCursor(items)
	switch k.String() {
	case "esc", "tab", "shift+tab":
		m.nav.clearRenameClick()
		m.nav.focus = false
		return true, nil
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
			return true, m.beginSidebarRename(items[m.nav.cursor].target(m.state))
		}
		return true, nil
	case "i", "I":
		if len(items) > 0 {
			item := items[m.nav.cursor]
			w := m.state.Workspaces[item.wi]
			details := line(w.Path)
			if w.Title != "" {
				details = w.displayName() + "\n" + details
			}
			if item.ci >= 0 {
				c := w.Chats[item.ci]
				t := m.threads[c.ID]
				details += "\n\n" + navChatTitle(c)
				if _, state, _ := chatSidebarState(t).badge(); state != "" {
					details += "\n" + state
				}
				if t != nil && t.openState != "" && t.status != "" {
					details += "\n" + line(t.status)
				}
			} else if m.nav.folded[w.ID] {
				if state, chat := m.foldedState(w); chat != nil {
					_, label, _ := state.badge()
					details += "\n\n" + navChatTitle(*chat) + " · " + label
				}
			}
			m.showOutput("Workspace / chat", details)
		}
		return true, nil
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
			return true, m.openSidebarItem(item)
		}
		items = m.navItems()
	case "delete":
		if len(items) > 0 {
			item := items[m.nav.cursor]
			if item.ci >= 0 {
				id := m.state.Workspaces[item.wi].Chats[item.ci].ID
				return true, m.confirmDelete(id)
			}
		}
		return true, nil
	case "f4", "ctrl+p", "ctrl+v", "alt+v", "shift+insert":
		m.nav.clearRenameClick()
		m.nav.focus = false
		return false, nil
	case "f7", "ctrl+d", "ctrl+t", "ctrl+o", "ctrl+y", "ctrl+q", "ctrl+c", "ctrl+k", "ctrl+g", "f1":
		return false, nil
	default:
		return true, nil
	}
	m.showNavCursor(items)
	if len(items) > 0 {
		m.nav.renameClick = sidebarSelection{items[m.nav.cursor].target(m.state), m.now()}
	}
	return true, nil
}

func (m *Model) openSidebarItem(item navItem) tea.Cmd {
	target := item.target(m.state)
	m.nav.focus = true
	cmd := m.choose(item.wi, item.ci)
	// Choosing a workspace opens its active chat, but its own row stays selected.
	m.pointNavigator(target)
	m.nav.renameClick = sidebarSelection{target, m.now()}
	return cmd
}

var (
	navSurface = lipgloss.NewStyle()
	navMuted   = navSurface.Faint(true)
	navBrand   = navSurface.Bold(true)
	navGroup   = navSurface
	navActive  = navSurface.Bold(true)
)

// Ordering also determines which child's status a folded workspace displays.
type sidebarState int

const (
	sidebarIdle sidebarState = iota
	sidebarDraft
	sidebarRunning
	sidebarFailed
	sidebarInput
)

func chatSidebarState(t *thread) sidebarState {
	switch {
	case t == nil:
		return sidebarIdle
	case needsInput(t):
		return sidebarInput
	case t.failed || t.openState == "unavailable":
		return sidebarFailed
	case t.busy:
		return sidebarRunning
	case t.hasDraft():
		return sidebarDraft
	default:
		return sidebarIdle
	}
}

func (s sidebarState) badge() (string, string, lipgloss.Style) {
	switch s {
	case sidebarInput:
		return "!", "Awaiting input", alert
	case sidebarFailed:
		return oneCellGlyph("×", "x"), "Error", failure
	case sidebarRunning:
		return oneCellGlyph("◌", "~"), "Working", accent
	case sidebarDraft:
		return "*", "Unsent draft", navMuted
	default:
		return " ", "", navSurface
	}
}

func (m *Model) foldedState(w Workspace) (sidebarState, *Chat) {
	var highest sidebarState
	var source *Chat
	for i := range w.Chats {
		c := &w.Chats[i]
		if state := chatSidebarState(m.threads[c.ID]); state > highest {
			highest, source = state, c
			if state == sidebarInput {
				break
			}
		}
	}
	return highest, source
}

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

// Drawing and pointer hit testing share the same truncated label.
func (m *Model) sidebarName(item navItem, width int) (text string, start, available int) {
	w := m.state.Workspaces[item.wi]
	text, start = w.displayName(), 4
	if item.ci >= 0 {
		text, start = navChatTitle(w.Chats[item.ci]), 6
	}
	available = max(0, width-start-3) // closing gap, status, outer padding
	ellipsis := "…"
	if asciiMarkers {
		ellipsis = "..."
	}
	return ansi.Truncate(text, available, ellipsis), start, available
}

func (m *Model) sidebarNameHit(item navItem, width, x int) bool {
	name, start, _ := m.sidebarName(item, width)
	return x >= start && x < start+ansi.StringWidth(name)
}

func (m *Model) sidebarItem(item navItem, width int, focused bool) string {
	w := m.state.Workspaces[item.wi]
	indent := "  "
	mark := oneCellGlyph("▾", "-")
	markStyle, nameStyle := navDisclosure, navGroup
	name, _, nameWidth := m.sidebarName(item, width)
	state := sidebarIdle
	plainTerminal := lipgloss.ColorProfile() == termenv.Ascii
	activeMark := oneCellGlyph("▎", oneCellGlyph("│", "|"))
	if item.ci < 0 {
		if m.nav.folded[w.ID] {
			mark = oneCellGlyph("▸", "+")
			state, _ = m.foldedState(w)
			if w.ID == m.state.ActiveWorkspace && activeChat(&w) != nil {
				nameStyle = accent.Bold(true)
				if plainTerminal || !m.motionColors() || (focused && navFocusTint == nil) {
					indent = activeMark + " "
				}
			}
		}
	} else {
		c := w.Chats[item.ci]
		t := m.threads[c.ID]
		indent, mark = "    ", " "
		nameStyle, state = navMuted, chatSidebarState(t)
		if w.ID == m.state.ActiveWorkspace && c.ID == w.ActiveChat {
			mark, markStyle, nameStyle = activeMark, accent, navActive
		}
		if t != nil && t.openState == "unavailable" {
			nameStyle = navMuted
		}
	}
	// The disclosure/marker, gaps and trailing status keep fixed columns.
	// On a plain stream without selection attributes, use the gaps for focus.
	open, close := " ", " "
	if focused && plainTerminal {
		open, close = "[", "]"
	}
	tag, _, tagStyle := state.badge()
	span := func(style lipgloss.Style, text string) string {
		return navRowStyle(style, focused).Render(text)
	}
	nameField := span(nameStyle, open+fill(name, nameWidth)+close)
	if m.inlineRename() && item.target(m.state) == m.dialog.rename.target {
		nameField = m.inlineNameField(nameWidth)
	}
	return span(navSurface, indent) + span(markStyle, mark) + nameField + span(tagStyle, tag) + span(navSurface, " ")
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
		focused := m.nav.focus && m.dialog.kind == "" && !m.blurred && i == m.nav.cursor
		rows[sidebarFirstRow+row] = m.sidebarItem(items[i], width, focused)
	}
	if m.inlineRename() {
		hints := m.inlineNameHints(width)
		copy(rows[m.height-3:], hints[:])
		return rows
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
		m.nav.clearRenameClick()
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
	if v.Action != tea.MouseActionPress {
		return true, nil
	}
	previous := m.nav.renameClick
	m.nav.clearRenameClick()
	if v.Button != tea.MouseButtonLeft {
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
		target := item.target(m.state)
		if item.ci < 0 && v.X < 4 {
			m.nav.focus = true
			m.fold(item.wi, !m.nav.folded[w.ID])
			m.nav.renameClick = sidebarSelection{target, m.now()}
			return true, nil
		}
		if m.nav.focus && m.nav.cursor == i && previous.target == target &&
			m.sidebarNameHit(item, width, v.X) && m.now().Sub(previous.at) > doubleClickInterval() {
			return true, m.beginSidebarRename(target)
		}
		return true, m.openSidebarItem(item)
	}
	return true, nil
}
