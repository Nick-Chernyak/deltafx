package ui

import (
	"strings"
	"testing"

	"deltafx/internal/themes"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestDocumentMarkdownStructureAndPalette(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("DFX_BACKGROUND", "dark")
	profile, ascii := lipgloss.ColorProfile(), asciiMarkers
	m := testUI(Actions{})
	t.Cleanup(func() {
		lipgloss.SetColorProfile(profile)
		asciiMarkers = ascii
		m.setTheme("fx", themes.Palette{})
	})
	for _, mode := range []string{"fx", "editorial", "NO_COLOR", "ascii"} {
		t.Run(mode, func(t *testing.T) {
			mono := mode == "NO_COLOR" || mode == "ascii"
			t.Setenv("NO_COLOR", "")
			lipgloss.SetColorProfile(termenv.TrueColor)
			asciiMarkers = mode == "ascii"
			if mono {
				t.Setenv("NO_COLOR", "1")
			}
			if asciiMarkers {
				lipgloss.SetColorProfile(termenv.Ascii)
			}
			theme := "editorial"
			if mode == "fx" {
				theme = "fx"
			}
			p, err := themes.Resolve(theme, false)
			if err != nil {
				t.Fatal(err)
			}
			m.setTheme(theme, p)
			var b documentBody
			b.setText("# Title\n## Section\n### Detail\n> A quote\n- [x] Tested\n1. [ ] Review\n\n***\n\n**bold** and `inline`\n```go\n   a := \"# literal\"\n```\n| Result | Count |\n| --- | ---: |\n| Pass | 2 |")
			b.reflow(34, theme)
			rows := strings.Split(ansi.Strip(strings.Join(b.rows, "\n")), "\n")
			doc := strings.Join(rows, "\n")
			titleRule, sectionRule, quote, checked, todo := "═════", "───────", "┃ A quote", "☑ Tested", "1. ☐ Review"
			corner, end, side := "┌─ go ", "┘", "│"
			if asciiMarkers {
				titleRule, sectionRule, quote, checked, todo = "=====", "-------", "| A quote", "[x] Tested", "1. [ ] Review"
				corner, end, side = "+- go ", "+", "|"
			}
			detail := "\nDetail\n"
			if mono {
				detail = "\n### Detail\n"
			}
			for _, want := range []string{"Title\n" + titleRule, "Section\n" + sectionRule, detail, quote, checked, todo, corner, side + "    a := \"# literal\"", "Result", "Count", "Pass"} {
				if !strings.Contains(doc, want) {
					t.Errorf("missing %q in:\n%s", want, doc)
				}
			}
			if !strings.Contains(doc, strings.Repeat(uiLabel("─"), 34)) {
				t.Errorf("missing horizontal rule in:\n%s", doc)
			}
			for i, row := range rows {
				if !strings.Contains(row, "a :=") {
					continue
				}
				if ansi.StringWidth(row) != 34 || !strings.HasSuffix(row, side) || !strings.HasSuffix(rows[i+1], end) {
					t.Errorf("malformed code frame:\n%s", doc)
				}
				if got := strings.Contains(b.rows[i], "48;2;"); got == mono {
					t.Errorf("unexpected code background in %q", b.rows[i])
				}
			}
			if mono && !strings.Contains(doc, "**bold** and `inline`") {
				t.Errorf("inline structure lost in monochrome:\n%s", doc)
			}
		})
	}
}

func TestDocumentMarkdownNarrowLayoutAndSourcePositions(t *testing.T) {
	var b documentBody
	b.setText("~~~md\n# Ignored\n~~~\nTitle **here**\n======\n  ## Reading ###\n> - [ ] " +
		strings.Repeat("wide 界 ", 14) + "\n```go\n  " + strings.Repeat("0123456789", 10) +
		"\n```\n| Label | Number |\n| --- | --- |\n| 界 | 12 |\n" + strings.Repeat("end\n", 12))
	for _, size := range []int{45, 16, 7, 2, 1} {
		b.reflow(size, "off")
		for i, row := range b.rows {
			if ansi.StringWidth(row) > size {
				t.Fatalf("width %d overflow on line %d: %q", size, i, row)
			}
			if i > 0 {
				p, q := b.starts[i-1], b.starts[i]
				if p.line > q.line || (p.line == q.line && p.offset >= q.offset) {
					t.Fatalf("source positions out of order: %v, %v", p, q)
				}
			}
		}
	}
	b.jump("ignored")
	if b.position != (documentPosition{}) {
		t.Fatal("matched heading inside code")
	}
	b.jump("title-here")
	if b.position.line != 3 {
		t.Fatalf("missed Setext heading: %v", b.position)
	}
	b.jump("reading")
	if b.position.line != 5 || !strings.Contains(ansi.Strip(b.visible(20, 1, "off")[0]), "Reading") {
		t.Fatalf("anchor missed the first heading row: %v", b.position)
	}
	b.position = documentPosition{line: 8, offset: 45}
	for _, width := range []int{18, 27, 16} {
		b.reflow(width, "off")
		i := b.top(1)
		p := b.starts[i]
		if p.line != 8 || p.offset > 45 || 45-p.offset >= width-4 {
			t.Fatalf("resize (%d columns) lost code position: %v", width, p)
		}
	}
}
