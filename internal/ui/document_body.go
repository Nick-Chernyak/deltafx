package ui

import (
	"sort"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// documentPosition identifies a source line (the header for a table) and a
// reading offset within its rendered content, independent of terminal width.
type documentPosition struct{ line, offset int }

type documentBody struct {
	text     string
	lines    []string
	position documentPosition

	width  int
	theme  string
	rows   []string
	starts []documentPosition
}

func (b *documentBody) setText(text string) {
	if text == b.text {
		return
	}
	lines := strings.Split(plain(text), "\n")
	old, p := b.lines, b.position.line
	// Keep the same line in the unchanged prefix or suffix. Inside a
	// replacement, prefer the nearest surviving copy of the line being read.
	prefix := 0
	for prefix < min(len(old), len(lines)) && old[prefix] == lines[prefix] {
		prefix++
	}
	a, z := len(old), len(lines)
	for a > prefix && z > prefix && old[a-1] == lines[z-1] {
		a--
		z--
	}
	switch {
	case b.text == "" || text == "":
		b.position = documentPosition{}
	case p < prefix:
	case p >= a:
		b.position.line = z + p - a
	default:
		target := min(p, max(prefix, z-1))
		nearest := -1
		for i := prefix; i < z; i++ {
			if lines[i] == old[p] && (nearest < 0 || max(i-target, target-i) < max(nearest-target, target-nearest)) {
				nearest = i
			}
		}
		if nearest >= 0 {
			target = nearest
		} else if z == prefix {
			b.position.offset = 0
		}
		b.position.line = min(target, len(lines)-1)
	}
	b.text, b.lines = text, lines
	b.width = 0
	b.rows, b.starts = nil, nil
}

func documentSlug(s string) string {
	var slug strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case unicode.IsLetter(r), unicode.IsNumber(r), unicode.IsMark(r), r == '_', r == '-':
			slug.WriteRune(r)
		case unicode.IsSpace(r):
			slug.WriteByte('-')
		}
	}
	return slug.String()
}

func (b *documentBody) jump(anchor string) {
	key := documentSlug(strings.TrimLeft(strings.TrimSpace(anchor), "#"))
	if key == "" {
		return
	}
	fence := ""
	for i, s := range b.lines {
		marker, info := fenceMarker(s)
		if fence != "" {
			if strings.HasPrefix(marker, fence) && info == "" {
				fence = ""
			}
			continue
		}
		if marker != "" {
			fence = marker
			continue
		}
		heading, level, _ := documentHeading(b.lines, i)
		if level == 0 {
			continue
		}
		if key == documentSlug(ansi.Strip(renderInline(heading))) || key == documentSlug(heading) {
			b.position = documentPosition{line: i}
			return
		}
	}
}

func (b *documentBody) reflow(width int, theme string) {
	if b.width == width && b.theme == theme {
		return
	}
	b.width, b.theme = width, theme
	b.rows, b.starts = nil, nil
	b.renderMarkdown(width, theme)
}

func (b *documentBody) top(height int) int {
	p := b.position
	i := sort.Search(len(b.starts), func(i int) bool {
		s := b.starts[i]
		return s.line > p.line || s.line == p.line && s.offset > p.offset
	})
	if i > 0 && b.starts[i-1].line == p.line {
		i--
	}
	return min(i, max(0, len(b.rows)-height))
}

func (b *documentBody) visible(width, height int, theme string) []string {
	if width <= 0 || height <= 0 {
		return nil
	}
	b.reflow(width, theme)
	top := b.top(height)
	return b.rows[top : top+min(height, len(b.rows)-top)]
}

func (b *documentBody) scrollBy(delta, width, height int, theme string) {
	if width <= 0 || height <= 0 || delta == 0 {
		return
	}
	b.reflow(width, theme)
	if len(b.rows) == 0 {
		return
	}
	top := b.top(height)
	bottom := max(0, len(b.rows)-height)
	b.position = b.starts[top+min(max(delta, -top), bottom-top)]
}
