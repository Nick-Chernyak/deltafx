package ui

import (
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// Return the source heading and the number of source lines it occupies.
// The reader and fragment navigation use the same heading rules.
func documentHeading(lines []string, i int) (string, int, int) {
	raw := lines[i]
	s := strings.TrimLeft(raw, " ")
	if s == "" || len(raw)-len(s) > 3 {
		return "", 0, 0
	}
	n := len(s) - len(strings.TrimLeft(s, "#"))
	if n >= 1 && n <= 6 && (n == len(s) || s[n] == ' ') {
		title := strings.TrimSpace(s[n:])
		if end := strings.TrimRight(title, "#"); len(end) == 0 || strings.HasSuffix(end, " ") {
			title = strings.TrimSpace(end)
		}
		return title, n, 1
	}
	if i+1 < len(lines) && s[0] != '>' && !listMarker.MatchString(s) && !documentRule(s) {
		underline := strings.TrimSpace(lines[i+1])
		if underline != "" && strings.Trim(underline, "=") == "" {
			return s, 1, 2
		}
		if underline != "" && strings.Trim(underline, "-") == "" {
			return s, 2, 2
		}
	}
	return "", 0, 0
}

func documentRule(s string) bool {
	s = strings.ReplaceAll(s, " ", "")
	return len(s) >= 3 && strings.ContainsRune("-*_", rune(s[0])) && strings.Trim(s, s[:1]) == ""
}

type documentRenderer struct {
	*documentBody
	columns int
	mono    bool
	code    lipgloss.Style
}

func (b *documentBody) renderMarkdown(width int, theme string) {
	width = min(width, 92)
	if theme == "editorial" {
		width = min(width, 88)
	}
	r := documentRenderer{documentBody: b, columns: max(1, width)}
	r.mono = theme == "off" || os.Getenv("NO_COLOR") != "" || lipgloss.ColorProfile() == termenv.Ascii
	if !r.mono {
		// Choose foreground and background together in terminals where the
		// canvas color is unknown. Editorial already has a matched palette.
		fg, bg := "#27322D", "#EDF1EE"
		if darkCanvas() {
			fg, bg = "#DDE6E0", "#202522"
		}
		r.code = r.code.Foreground(lipgloss.Color(fg)).Background(lipgloss.Color(bg))
		if theme == "editorial" {
			r.code = composerSurface.Foreground(inlineCode.GetForeground())
		}
	}

	fence := ""
	for i := 0; i < len(b.lines); i++ {
		s := b.lines[i]
		marker, info := fenceMarker(s)
		switch {
		case fence != "":
			if strings.HasPrefix(marker, fence) && info == "" {
				r.row(i, 0, r.codeBorder(false, ""))
				fence = ""
			} else {
				r.codeRows(i, s)
			}
		case marker != "":
			fence = marker
			language, _, _ := strings.Cut(info, " ")
			r.row(i, 0, r.codeBorder(true, language))
		case strings.TrimSpace(s) == "":
			start := i
			for i+1 < len(b.lines) && strings.TrimSpace(b.lines[i+1]) == "" {
				i++
			}
			if len(b.rows) > 0 && i+1 < len(b.lines) {
				r.row(start, 0, "")
			}
		default:
			if i+1 < len(b.lines) && strings.Contains(s, "|") {
				if table, end := parsePipeTable(b.lines, i); table != nil {
					offset := 0
					for _, row := range table.renderCells(r.columns, r.inline) {
						r.row(i, offset, row)
						offset += documentTextLength(row)
					}
					i = end - 1
					continue
				}
			}
			if title, level, count := documentHeading(b.lines, i); level != 0 {
				r.headingRows(i, title, level, count)
				i += count - 1
			} else if documentRule(s) {
				r.row(i, 0, rule.Render(strings.Repeat(uiLabel("─"), r.columns)))
			} else {
				r.prose(i, s)
			}
		}
	}
}

func (r documentRenderer) inline(s string) string {
	return (*documentLinks)(nil).renderInlineText(s, r.mono)
}

func (r documentRenderer) row(line, offset int, row string) {
	r.rows = append(r.rows, row)
	r.starts = append(r.starts, documentPosition{line, offset})
}

// Only count text, excluding code borders, hanging indents and whitespace
// dropped at wrap boundaries, so positions survive a change of window width.
func documentTextLength(s string) int {
	n := 0
	for _, c := range ansi.Strip(s) {
		if !unicode.IsSpace(c) {
			n++
		}
	}
	return max(1, n)
}

func (r documentRenderer) wrap(line int, first, next, styled string) int {
	w := r.columns - ansi.StringWidth(first)
	if w <= 0 {
		first, next, w = "", "", r.columns
	}
	offset := 0
	for row := range strings.SplitSeq(wrapInline(styled, w), "\n") {
		r.row(line, offset, first+crop(row, w))
		offset += documentTextLength(row)
		first = next
	}
	return offset
}

func (r documentRenderer) headingRows(line int, title string, level, count int) {
	prefix := ""
	style := iris.Bold(true)
	if level >= 3 {
		if r.mono {
			prefix = low.Render(strings.Repeat("#", level) + " ")
		} else {
			prefix = strings.Repeat(" ", min((level-3)*2, r.columns/4))
			style = accent.Bold(level <= 4).Italic(level >= 4)
		}
	}
	styled := r.inline(title)
	offset := r.wrap(line, prefix, strings.Repeat(" ", ansi.StringWidth(prefix)), style.Render(styled))
	if level <= 2 {
		mark := uiLabel("─")
		if level == 1 {
			mark = "═"
			if asciiMarkers {
				mark = "="
			}
		}
		length := min(r.columns, max(3, ansi.StringWidth(styled)))
		if count == 2 {
			line, offset = line+1, 0
		}
		r.row(line, offset, accent.Render(strings.Repeat(mark, length)))
	}
}

func (r documentRenderer) prose(line int, s string) {
	depth := 0
	for content := strings.TrimLeft(s, " "); strings.HasPrefix(content, ">"); content = strings.TrimLeft(s, " ") {
		depth++
		s = strings.TrimPrefix(content[1:], " ")
	}
	rail := accent.Render(strings.Repeat(uiLabel("┃ "), min(depth, max(1, r.columns/8))))
	first, next := rail, rail
	if m := listMarker.FindStringSubmatch(s); m != nil {
		mark := m[2]
		s = m[3]
		if len(mark) == 1 {
			mark = uiLabel("•")
		}
		if len(s) >= 3 && (len(s) == 3 || s[3] == ' ') && (s[:3] == "[ ]" || strings.EqualFold(s[:3], "[x]")) {
			checkbox := strings.ToLower(s[:3])
			if !asciiMarkers {
				if checkbox == "[ ]" {
					checkbox = "☐"
				} else {
					checkbox = "☑"
				}
			}
			if len(m[2]) == 1 {
				mark = checkbox
			} else {
				mark += " " + checkbox
			}
			s = strings.TrimLeft(s[3:], " ")
		}
		prefix := strings.Repeat(" ", min(len(m[1]), r.columns/3)) + mark + " "
		first += accent.Render(prefix)
		next += strings.Repeat(" ", ansi.StringWidth(prefix))
	}
	content := r.inline(s)
	if depth > 0 {
		content = lipgloss.NewStyle().Italic(true).Render(content)
	}
	r.wrap(line, first, next, content)
}

func (r documentRenderer) codeBorder(top bool, language string) string {
	left, right, bar := "└", "┘", uiLabel("─")
	if top {
		left, right = "┌", "┐"
	}
	if asciiMarkers {
		left, right = "+", "+"
	}
	if r.columns < 4 {
		return rule.Render(strings.Repeat(bar, r.columns))
	}
	label := ""
	if language != "" && r.columns >= 7 {
		label = " " + crop(language, r.columns-6) + " "
	}
	length := r.columns - ansi.StringWidth(label) - 3
	return rule.Render(left+bar) + accent.Render(label) + rule.Render(strings.Repeat(bar, length)+right)
}

func (r documentRenderer) codeRows(line int, src string) {
	left, right, w := "", "", r.columns
	if w >= 6 {
		left, right, w = rule.Render(uiLabel("│")), rule.Render(uiLabel("│")), w-4
	}
	offset := 0
	for row := range strings.SplitSeq(ansi.Hardwrap(src, w, true), "\n") {
		text := crop(row, w)
		if left != "" {
			text = " " + text + strings.Repeat(" ", max(0, w-ansi.StringWidth(text))+1)
		}
		r.row(line, offset, left+r.code.Render(text)+right)
		offset += max(1, utf8.RuneCountInString(row))
	}
}
