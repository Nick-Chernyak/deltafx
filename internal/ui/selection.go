package ui

import (
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type cell struct{ row, col int }
type selectableLine struct {
	display string
	inset   int
	group   int // entry index plus one for a clickable summary
	links   []documentSpan
}
type selection struct {
	id            string
	width, scroll int
	lines         []selectableLine
	start, end    cell
	dragged       bool    // don't follow a link after a drag back to the press cell
	entries       []entry // the same content can be repainted after a theme switch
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
	s := &selection{id: id, width: width, scroll: t.scroll, lines: selectableRows(t, width)}
	s.entries = slices.Clone(t.entries)
	return s
}

func selectableRows(t *thread, width int) []selectableLine {
	var lines []selectableLine
	for end := len(t.entries); end > 0; {
		b := t.blockBefore(end, width)
		e := &t.entries[b.start]
		for i, row := range slices.Backward(b.rows) {
			l := selectableLine{display: row, inset: 2}
			if e.Role == "assistant" || e.Role == "text" {
				l.links = e.documentSpans(i)
			}
			switch e.Role {
			case "user", "error", "tool", "thought":
				l.inset = 4
			}
			if b.end-b.start > 1 {
				if i == 0 {
					l.group = b.start + 1
				} else {
					l.inset = 6
				}
			}
			lines = append(lines, l)
		}
		end = b.start
	}
	slices.Reverse(lines)
	return lines
}

// Snapshot the rendered rows at press time so streaming or concurrent updates
// cannot change the text under the pointer. Account for wide Unicode cells.
func (m *Model) selectMouse(v tea.MouseMsg) (bool, tea.Cmd) {
	c := activeChat(m.workspace())
	if c == nil || m.railWidth() == m.width {
		return false, nil
	}
	t := m.threads[c.ID]
	left, width := m.paneGeometry()
	s := m.selection
	if s != nil && (s.id != c.ID || s.width != width) {
		m.selection = nil
		s = nil
	}
	x := v.X - left
	if tea.MouseEvent(v).IsWheel() {
		if s == nil || x < 0 {
			return false, nil
		}
	} else if s == nil {
		if x < 0 || x >= width || v.Button != tea.MouseButtonLeft || v.Action != tea.MouseActionPress || v.Y < transcriptTop {
			return false, nil
		}
	} else if v.Button != tea.MouseButtonLeft && v.Button != tea.MouseButtonNone {
		return false, nil
	}

	// Calculate the same available transcript area used for the rendered pane.
	pane := *m
	pane.width = width
	height := pane.transcriptHeight(c, t)
	if height <= 0 {
		return false, nil
	}
	if s == nil {
		if v.Y >= transcriptTop+height {
			return false, nil
		}
		s = newSelection(c.ID, t, width)
		if len(s.lines) == 0 || v.Y-transcriptTop >= len(s.lines) {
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
		t.scroll = s.scroll
	}
	visibleRow := min(max(0, v.Y-transcriptTop), height-1)
	row := min(len(s.lines)-1, s.top(height)+visibleRow)
	pos := cell{row, min(max(0, x), ansi.StringWidth(s.lines[row].display))}
	switch {
	case tea.MouseEvent(v).IsWheel() || v.Action == tea.MouseActionMotion:
		s.dragged = s.dragged || tea.MouseEvent(v).IsWheel() || pos != s.start
		s.end = pos
	case v.Action == tea.MouseActionPress:
		s.dragged = false
		s.start = pos
		s.end = pos
	case v.Action == tea.MouseActionRelease:
		s.end = pos
		m.selection = nil
		if s.start == s.end {
			if !s.dragged && x >= 0 && x < width && v.Y >= transcriptTop && v.Y < transcriptTop+height && s.top(height)+v.Y-transcriptTop == row {
				for _, span := range s.lines[row].links {
					if span.start <= x && x < span.end {
						return true, m.openDocument(span.target.path, span.target.anchor, false)
					}
				}
			}
			group := s.lines[row].group - 1
			if group >= 0 && group < len(t.entries) && t.entries[group].groupable() && x >= 2 && x < ansi.StringWidth(s.lines[row].display) {
				t.entries[group].groupOpen = !t.entries[group].groupOpen
			}
		} else if text := s.text(); text != "" {
			return true, m.copyChatText(s.id, text)
		}
	}
	return true, nil
}
