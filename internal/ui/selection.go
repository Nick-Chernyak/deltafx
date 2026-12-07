package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type cell struct{ row, col int }
type selectableLine struct {
	display string
	inset   int
}
type selection struct {
	id            string
	width, scroll int
	lines         []selectableLine
	start, end    cell
	dragging      bool
}

func (s *selection) rangeCells() (cell, cell) {
	a, b := s.start, s.end
	if a.row > b.row || (a.row == b.row && a.col > b.col) {
		return b, a
	}
	return a, b
}
func (s *selection) bounds(row int) (int, int, bool) {
	a, b := s.rangeCells()
	if row < a.row || row > b.row || a == b {
		return 0, 0, false
	}
	l := 0
	r := ansi.StringWidth(s.lines[row].display)
	if row == a.row {
		l = min(r, a.col)
	}
	if row == b.row {
		r = min(r, b.col+1)
	}
	return l, r, true
}
func (s *selection) text() string {
	a, b := s.rangeCells()
	if a == b {
		return ""
	}
	lines := make([]string, 0, b.row-a.row+1)
	for i := a.row; i <= b.row; i++ {
		start, end, _ := s.bounds(i)
		row := s.lines[i]
		start = max(start, row.inset)
		part := ""
		if end > start {
			part = ansi.Cut(ansi.Strip(row.display), start, end)
		}
		lines = append(lines, part)
	}
	return strings.Join(lines, "\n")
}
func (s *selection) top(height int) int { return max(0, len(s.lines)-s.scroll-height) }
func (s *selection) visible(height int) []string {
	top := s.top(height)
	rows := make([]string, 0, height)
	for i := top; i < min(len(s.lines), top+height); i++ {
		row := s.lines[i].display
		if left, right, ok := s.bounds(i); ok && right > left {
			row = ansi.Cut(row, 0, left) + lipgloss.NewStyle().Reverse(true).Render(ansi.Strip(ansi.Cut(row, left, right))) + ansi.Cut(row, right, ansi.StringWidth(row))
		}
		rows = append(rows, row)
	}
	return rows
}

func newSelection(id string, t *thread, width int) *selection {
	s := &selection{id: id, width: width, scroll: t.scroll, dragging: true}
	for i := range t.entries {
		e := &t.entries[i]
		for _, row := range e.rows(width, t.expanded) {
			prefix := 2
			switch e.Role {
			case "user", "error":
				prefix = 4
			case "tool", "thought":
				prefix = 3
				if strings.HasPrefix(ansi.Strip(row), "     │ ") {
					prefix = 7
				}
			}
			s.lines = append(s.lines, selectableLine{row, prefix})
		}
	}
	return s
}

// Snapshot the rendered rows at press time so streaming or concurrent updates
// cannot change the text under the pointer. Account for wide Unicode cells.
func (m *Model) selectMouse(v tea.MouseMsg) (bool, tea.Cmd) {
	c := activeChat(m.workspace())
	if c == nil || m.nav.focus && m.width < splitAt {
		return false, nil
	}
	t := m.threads[c.ID]
	width := m.chatWidth()
	s := m.selection
	if s != nil && (s.id != c.ID || s.width != width) {
		m.selection = nil
		s = nil
	}
	x := v.X
	if rw := m.railWidth(); rw > 0 {
		x -= rw + 1
	}
	if s != nil && !s.dragging && v.Action == tea.MouseActionPress && !tea.MouseEvent(v).IsWheel() {
		m.selection = nil
		s = nil
	}
	if tea.MouseEvent(v).IsWheel() {
		if s == nil || x < 0 {
			return false, nil
		}
	} else if s == nil {
		if x < 0 || v.Button != tea.MouseButtonLeft || v.Action != tea.MouseActionPress || v.Y < 3 {
			return false, nil
		}
	} else if !s.dragging {
		return false, nil
	}

	// Calculate the same available transcript area used for the rendered pane.
	pane := *m
	pane.width = width
	height := m.height - 4 - len(pane.composer(c, t))
	if height <= 0 {
		return false, nil
	}
	if s == nil {
		if v.Y >= 3+height {
			return false, nil
		}
		s = newSelection(c.ID, t, width)
		if len(s.lines) == 0 || v.Y-3 >= len(s.lines) {
			return false, nil
		}
		m.selection = s
		m.nav.focus = false
	}
	if tea.MouseEvent(v).IsWheel() {
		switch v.Button {
		case tea.MouseButtonWheelUp:
			s.scroll += 3
		case tea.MouseButtonWheelDown:
			s.scroll -= 3
		}
		s.scroll = min(max(0, len(s.lines)-height), max(0, s.scroll))
		if !s.dragging {
			return true, nil
		}
	}
	visibleRow := min(max(0, v.Y-3), height-1)
	row := min(len(s.lines)-1, s.top(height)+visibleRow)
	pos := cell{row, min(max(0, x), ansi.StringWidth(s.lines[row].display))}
	switch {
	case tea.MouseEvent(v).IsWheel() || v.Action == tea.MouseActionMotion:
		s.end = pos
	case v.Action == tea.MouseActionPress:
		s.start = pos
		s.end = pos
	case v.Action == tea.MouseActionRelease:
		s.end = pos
		s.dragging = false
		if s.start == s.end {
			m.selection = nil
		}
	}
	return true, nil
}
