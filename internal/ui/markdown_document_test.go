package ui

import (
	"strings"
	"testing"

	"deltafx/internal/themes"
	"github.com/charmbracelet/lipgloss"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestStyledDocumentLabelsRemainTextAndKeepTheirClickTargets(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("NO_COLOR", "")
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	m := testUI(Actions{})
	t.Cleanup(func() {
		lipgloss.SetColorProfile(previous)
		m.setTheme("fx", themes.Palette{})
	})
	p, err := themes.Resolve("editorial", false)
	if err != nil {
		t.Fatal(err)
	}
	m.setTheme("editorial", p)
	const path = "noa-health/references/platform.md"
	for _, tc := range []struct{ source, label string }{
		{"`" + path + "`", path},
		{"[**A** `B` C](" + path + ")", "A B C"},
		{"Name | File\n---|---\nref | [`platform.md`](" + path + ")", "platform.md"},
	} {
		for _, width := range []int{20, 100} {
			e := entry{Message: Message{Role: "assistant", Text: tc.source}}
			var linked strings.Builder
			for i, row := range e.rows(width) {
				cells := uv.NewStyledString(row).Lines(ansi.GraphemeWidth)
				for _, span := range e.documentSpans(i) {
					if span.target.path != path {
						t.Fatalf("width %d: unexpected target %+v", width, span)
					}
					for _, cell := range cells[0][span.start:span.end] {
						linked.WriteString(cell.Content)
						if cell.Style.Underline != uv.UnderlineSingle || cell.Content == "A" && cell.Style.Attrs&uv.AttrBold == 0 {
							t.Fatalf("width %d: lost style on %q in %q", width, cell.Content, row)
						}
					}
				}
			}
			if got := linked.String(); got != tc.label {
				t.Fatalf("width %d: clicked label %q, want %q", width, got, tc.label)
			}
		}
	}
}

func TestDocumentSpansUseRenderedCells(t *testing.T) {
	const source = "界 [**同名**](docs/one.md#一), 同名 `docs/two.md#part`."
	e := entry{Message: Message{Role: "assistant", Text: source}}
	rows := e.rows(100)
	spans := e.documentSpans(0)
	first := ansi.StringWidth("  界 ")
	second := ansi.StringWidth("  界 同名, 同名 ")
	if len(spans) != 2 || spans[0] != (documentSpan{first, first + 4, documentTarget{"docs/one.md", "一"}}) || spans[1] != (documentSpan{second, second + len("docs/two.md#part"), documentTarget{"docs/two.md", "part"}}) {
		t.Fatalf("spans %v on %q", spans, rows)
	}
	for _, width := range []int{14, 9, 100} {
		parts := map[string]string{}
		for i, row := range e.rows(width) {
			if strings.Contains(row, documentMarker) {
				t.Fatalf("internal link escaped: %q", row)
			}
			for _, span := range e.documentSpans(i) {
				parts[span.target.path] += ansi.Cut(ansi.Strip(row), span.start, span.end)
			}
		}
		if parts["docs/one.md"] != "同名" || parts["docs/two.md"] != "docs/two.md#part" {
			t.Fatalf("width %d: %v", width, parts)
		}
	}
}

func TestDocumentPathsInProseOnly(t *testing.T) {
	e := entry{Message: Message{Role: "text", Text: "See (docs/guide.md#start), `cat docs/no.md` and https://example.com/no.md.\n```md\ndocs/no.md\n```"}}
	count := 0
	for i, row := range e.rows(30) {
		for _, span := range e.documentSpans(i) {
			if span.target != (documentTarget{"docs/guide.md", "start"}) {
				t.Fatalf("unexpected target %v on %q", span, row)
			}
			count++
		}
	}
	if count == 0 {
		t.Fatal("missing plain path")
	}
}
