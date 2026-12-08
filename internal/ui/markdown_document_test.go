package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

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
