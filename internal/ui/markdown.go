package ui

import (
	"github.com/charmbracelet/x/ansi"
	"regexp"
	"strings"
)

var listMarker = regexp.MustCompile(`^( *)([-*+]|[0-9]{1,9}[.)]) +(.+)$`)

func fenceMarker(s string) (marker, info string) {
	line := strings.TrimLeft(s, " ")
	if len(s)-len(line) > 3 || len(line) < 3 || (line[0] != '`' && line[0] != '~') {
		return "", ""
	}
	n := 0
	for n < len(line) && line[n] == line[0] {
		n++
	}
	if n < 3 {
		return "", ""
	}
	return line[:n], strings.TrimSpace(line[n:])
}

// All model text passes through plain before we add any terminal styling.
// Incomplete fences are normal while streaming and stay open to the last row.
func markdownRows(text string, width int) []string {
	return (*documentLinks)(nil).rows(text, width)
}

func (links *documentLinks) rows(text string, width int) []string {
	width = max(1, width)
	var rows []string
	fence := ""
	lines := strings.Split(plain(text), "\n")
	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		marker, info := fenceMarker(raw)
		if fence != "" {
			if len(marker) >= len(fence) && marker[0] == fence[0] && info == "" {
				fence = ""
				continue
			}
			bar := rule.Render(uiLabel("│ "))
			if width < 4 {
				bar = ""
			}
			bodyWidth := width - ansi.StringWidth(bar)
			for row := range strings.SplitSeq(ansi.Hardwrap(raw, bodyWidth, true), "\n") {
				rows = append(rows, bar+crop(row, bodyWidth))
			}
			continue
		}
		if marker != "" {
			fence = marker
			if info != "" {
				rows = append(rows, crop(low.Render(uiLabel("┌ ")+info), width))
			}
			continue
		}
		if strings.TrimSpace(raw) == "" {
			for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) == "" {
				i++
			}
			if len(rows) > 0 && i+1 < len(lines) {
				rows = append(rows, "")
			}
			continue
		}
		if i+1 < len(lines) && strings.Contains(raw, "|") {
			if table, end := parsePipeTable(lines, i); table != nil {
				rows = append(rows, table.render(width, links)...)
				i = end - 1
				continue
			}
		}
		text := raw
		prefix := ""
		heading := false
		if n := len(raw) - len(strings.TrimLeft(raw, "#")); n >= 1 && n <= 6 && len(raw) > n && raw[n] == ' ' {
			heading = true
			text = strings.TrimSpace(raw[n:])
		} else if m := listMarker.FindStringSubmatch(raw); m != nil {
			mark := m[2]
			if len(mark) == 1 {
				mark = uiLabel("•")
			}
			prefix = m[1] + mark + " "
			text = m[3]
		}
		styled := links.renderInline(text)
		if heading {
			styled = iris.Bold(!editorial).Render(styled)
		}
		proseWidth := min(width, 92)
		if editorial {
			proseWidth = min(width, 88)
		}
		if ansi.StringWidth(prefix) >= proseWidth {
			prefix = ""
		}
		bodyWidth := proseWidth - ansi.StringWidth(prefix)
		indent := strings.Repeat(" ", ansi.StringWidth(prefix))
		for row := range strings.SplitSeq(wrapInline(styled, bodyWidth), "\n") {
			rows = append(rows, prefix+crop(row, bodyWidth))
			prefix = indent
		}
	}
	return rows
}
