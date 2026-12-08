package ui

import (
	"sort"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type tableAlignment int

const (
	leftColumn tableAlignment = iota
	centerColumn
	rightColumn
)

type pipeTable struct {
	rows  [][]string
	align []tableAlignment
}

func tableCells(line string) []string {
	s := strings.TrimSpace(line)
	var cells []string
	var cell strings.Builder
	lastPipe := -1
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && i+1 < len(s) && (s[i+1] == '|' || s[i+1] == '\\'):
			if s[i+1] == '\\' {
				cell.WriteByte('\\')
			}
			i++
			cell.WriteByte(s[i])
		case s[i] == '|':
			if i != 0 {
				cells = append(cells, strings.TrimSpace(cell.String()))
			}
			cell.Reset()
			lastPipe = i
		default:
			cell.WriteByte(s[i])
		}
	}
	if lastPipe < 0 {
		return nil
	}
	if lastPipe < len(s)-1 {
		cells = append(cells, strings.TrimSpace(cell.String()))
	}
	return cells
}

func parsePipeTable(lines []string, start int) (*pipeTable, int) {
	header := tableCells(lines[start])
	separator := tableCells(lines[start+1])
	if len(header) == 0 || len(separator) != len(header) {
		return nil, start
	}
	t := &pipeTable{rows: [][]string{header}, align: make([]tableAlignment, len(header))}
	for col, sep := range separator {
		dashes := strings.TrimSuffix(strings.TrimPrefix(sep, ":"), ":")
		if len(dashes) == 0 || strings.Trim(dashes, "-") != "" {
			return nil, start
		}
		switch {
		case strings.HasPrefix(sep, ":") && strings.HasSuffix(sep, ":"):
			t.align[col] = centerColumn
		case strings.HasSuffix(sep, ":"):
			t.align[col] = rightColumn
		}
	}
	end := start + 2
	for end < len(lines) {
		if len(strings.TrimSpace(lines[end])) == 0 {
			break
		}
		if mark, _ := fenceMarker(lines[end]); mark != "" {
			break
		}
		cells := tableCells(lines[end])
		if cells == nil {
			break
		}
		t.rows = append(t.rows, cells[:min(len(cells), len(header))])
		end++
	}
	return t, end
}

func (t *pipeTable) render(width int, links *documentLinks) []string {
	return t.renderCells(width, links.renderInline)
}

func (t *pipeTable) renderCells(width int, inline func(string) string) []string {
	n := len(t.align)
	widths := make([]int, n)
	for _, row := range t.rows {
		for col, s := range row {
			row[col] = inline(s)
			widths[col] = max(1, widths[col], ansi.StringWidth(row[col]))
		}
	}
	available := width - 3*(n-1)
	minimum := 0
	for _, w := range widths {
		minimum += min(7, w)
	}
	if minimum > available {
		return t.stacked(width)
	}
	// Give narrow columns their natural width and share remaining space
	// between wide columns. Reflow cell text when the terminal is resized.
	maxWidth := sort.Search(available+1, func(cap int) bool {
		total := 0
		for _, w := range widths {
			total += min(cap, w)
		}
		return total > available
	}) - 1
	used := 0
	natural := append([]int(nil), widths...)
	for i, w := range natural {
		widths[i] = min(w, maxWidth)
		used += widths[i]
	}
	for i, w := range natural {
		if used < available && widths[i] < w {
			widths[i]++
			used++
		}
	}
	sep := rule.Render(uiLabel(" │ "))
	var result []string
	for idx, row := range t.rows {
		cells := make([][]string, n)
		height := 1
		for i, s := range row {
			cells[i] = strings.Split(wrapInline(s, widths[i]), "\n")
			height = max(height, len(cells[i]))
		}
		for line := 0; line < height; line++ {
			parts := make([]string, n)
			for i, cell := range cells {
				s := ""
				if line < len(cell) {
					s = crop(cell[line], widths[i])
				}
				pad := max(0, widths[i]-ansi.StringWidth(s))
				before := 0
				if idx == 0 {
					s = bold.Render(s)
				} else {
					switch t.align[i] {
					case centerColumn:
						before = pad / 2
					case rightColumn:
						before = pad
					}
				}
				parts[i] = strings.Repeat(" ", before) + s + strings.Repeat(" ", pad-before)
			}
			result = append(result, strings.TrimRight(strings.Join(parts, sep), " "))
		}
		if idx == 0 {
			parts := make([]string, n)
			for i, w := range widths {
				parts[i] = strings.Repeat(uiLabel("─"), w)
			}
			result = append(result, rule.Render(strings.Join(parts, uiLabel("─┼─"))))
		}
	}
	return result
}

func (t *pipeTable) stacked(width int) []string {
	var result []string
	wrap := func(s string, w int) []string {
		rows := strings.Split(wrapInline(s, w), "\n")
		for i, row := range rows {
			rows[i] = crop(row, w)
		}
		return rows
	}
	header := t.rows[0]
	if len(t.rows) == 1 {
		for _, h := range header {
			result = append(result, wrap(bold.Render(h), width)...)
		}
		return result
	}
	for j, row := range t.rows[1:] {
		if j > 0 {
			result = append(result, rule.Render(strings.Repeat(uiLabel("─"), min(width, 16))))
		}
		for i, h := range header {
			value := ""
			if i < len(row) {
				value = row[i]
			}
			label := bold.Render(h)
			if value == "" {
				result = append(result, wrap(label, width)...)
				continue
			}
			if h == "" {
				result = append(result, wrap(value, width)...)
				continue
			}
			if ansi.StringWidth(h)+2+ansi.StringWidth(value) <= width {
				result = append(result, label+"  "+value)
				continue
			}
			result = append(result, wrap(label, width)...)
			indent := min(2, width/4)
			for _, line := range wrap(value, width-indent) {
				result = append(result, strings.Repeat(" ", indent)+line)
			}
		}
	}
	return result
}
