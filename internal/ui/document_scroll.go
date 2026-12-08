package ui

import (
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Keep long prose readable when the document is expanded. The final terminal
// column belongs to the scrollbar in both split and full-width layouts.
func documentPageWidth(width int) int {
	return min(88, max(1, width-2))
}

type documentScrollbar struct {
	first, size, track int
	top, maxTop        int
}

func (d *documentPane) scrollbar(width, height int, theme string) documentScrollbar {
	track := height - 2
	if track <= 0 || d.problem != "" {
		return documentScrollbar{}
	}
	d.body.reflow(documentPageWidth(width), theme)
	total := len(d.body.rows)
	if total <= track {
		return documentScrollbar{}
	}
	maxTop := total - track
	top := d.body.top(track)
	size := max(1, track*track/total)
	first := (top*(track-size) + maxTop/2) / maxTop
	return documentScrollbar{first: first, size: size, track: track, top: top, maxTop: maxTop}
}

func (m *Model) drawDocumentPage(rows []string, d *documentPane, width int) {
	bar := d.scrollbar(width, len(rows), m.themeName)
	pageWidth := documentPageWidth(width)
	margin := strings.Repeat(" ", max(1, (width-pageWidth)/2))
	for i, row := range d.body.visible(pageWidth, len(rows)-2, m.themeName) {
		rows[i+2] = margin + crop(row, pageWidth)
	}
	if bar.maxTop == 0 {
		return
	}
	percent := strconv.Itoa(bar.top*100/bar.maxTop) + "%"
	path := crop(line(d.path), width-len(percent)-3)
	rows[0] = padBetween(" "+bold.Render(path), low.Render(percent)+" ", width)
	hint := uiLabel("Alt+↑/↓")
	if d.focused {
		hint = "PgUp/PgDn"
	}
	if ansi.StringWidth(rows[1])+ansi.StringWidth(hint)+3 <= width {
		rows[1] = padBetween(rows[1], low.Render(hint)+" ", width)
	}
	track := rule.Render(oneCellGlyph("│", "|"))
	thumb := accent.Render(oneCellGlyph("▐", "#"))
	for i := 0; i < bar.track; i++ {
		mark := track
		if i >= bar.first && i < bar.first+bar.size {
			mark = thumb
		}
		rows[i+2] = fill(rows[i+2], width-1) + mark
	}
}

func (m *Model) documentScrollMouse(d *documentPane, v tea.MouseMsg, width, height int) bool {
	if d.scrollDragOffset == 0 {
		if v.X != m.width-1 || v.Y < 2 || v.Y >= height || v.Button != tea.MouseButtonLeft || v.Action != tea.MouseActionPress {
			return false
		}
	}
	bar := d.scrollbar(width, height, m.themeName)
	if bar.maxTop == 0 {
		d.scrollDragOffset = 0
		return false
	}
	row := v.Y - 2
	top := bar.top
	if d.scrollDragOffset > 0 {
		if v.Action != tea.MouseActionRelease && v.Action != tea.MouseActionMotion {
			d.scrollDragOffset = 0
			return false
		}
		travel := bar.track - bar.size
		if travel > 0 && v.Y != d.scrollDragY {
			start := min(travel, max(0, row-d.scrollDragOffset+1))
			top = (start*bar.maxTop + travel/2) / travel
			d.scrollDragY = v.Y
		}
		if v.Action == tea.MouseActionRelease {
			d.scrollDragOffset = 0
		}
	} else {
		switch {
		case row < bar.first:
			top = max(0, top-max(1, bar.track-1))
		case row >= bar.first+bar.size:
			top = min(bar.maxTop, top+max(1, bar.track-1))
		default:
			d.scrollDragOffset = row - bar.first + 1
			d.scrollDragY = v.Y
		}
	}
	d.body.position = d.body.starts[top]
	return true
}
