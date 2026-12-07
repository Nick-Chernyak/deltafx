package ui

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var inlineMarkdown = regexp.MustCompile("\\\\[\\\\`*_]|`[^`]+`|\\*\\*[^*]+\\*\\*|__[^_]+__|\\*[^*]+\\*|_[^_]+_")
var listMarker = regexp.MustCompile(`^( *)([-*+]|[0-9]{1,9}[.)]) +(.+)$`)

func renderInline(s string) string {
	var out strings.Builder
	last := 0
	for _, at := range inlineMarkdown.FindAllStringIndex(s, -1) {
		out.WriteString(s[last:at[0]])
		raw := s[at[0]:at[1]]
		last = at[1]
		delimiter := 1
		style := lipgloss.NewStyle().Italic(true)
		switch raw[0] {
		case '\\':
			out.WriteString(raw[1:])
			continue
		case '`':
			style = inlineCode
		default:
			if len(raw) > 1 && raw[0] == raw[1] {
				delimiter = 2
				style = bold
			}
			// Leading/trailing whitespace or underscores inside identifiers
			// belong to the source text (e.g. src/main_test_file.go).
			inner := raw[delimiter : len(raw)-delimiter]
			prev, _ := utf8.DecodeLastRuneInString(s[:at[0]])
			next, _ := utf8.DecodeRuneInString(s[at[1]:])
			if inner != strings.TrimSpace(inner) || raw[0] == '_' && (unicode.IsLetter(prev) || unicode.IsDigit(prev) || unicode.IsLetter(next) || unicode.IsDigit(next)) {
				out.WriteString(raw)
				continue
			}
		}
		out.WriteString(style.Render(raw[delimiter : len(raw)-delimiter]))
	}
	out.WriteString(s[last:])
	return out.String()
}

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
				rows = append(rows, table.render(width)...)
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
		styled := renderInline(text)
		if heading {
			styled = iris.Bold(true).Render(styled)
		}
		proseWidth := min(width, 92)
		if ansi.StringWidth(prefix) >= proseWidth {
			prefix = ""
		}
		bodyWidth := proseWidth - ansi.StringWidth(prefix)
		indent := strings.Repeat(" ", ansi.StringWidth(prefix))
		for row := range strings.SplitSeq(ansi.Wrap(styled, bodyWidth, ""), "\n") {
			rows = append(rows, prefix+crop(row, bodyWidth))
			prefix = indent
		}
	}
	return rows
}
