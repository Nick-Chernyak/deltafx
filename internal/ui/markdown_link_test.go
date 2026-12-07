package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func testTerminalLinks(t *testing.T, enabled bool) {
	t.Helper()
	prev := terminalLinks
	terminalLinks = enabled
	t.Cleanup(func() { terminalLinks = prev })
}

func TestMarkdownLinkTerminalSupport(t *testing.T) {
	if !supportsLinks(true, "", "session-id", "") || !supportsLinks(true, "xterm", "", "WezTerm") ||
		supportsLinks(false, "", "id", "") || supportsLinks(true, "dumb", "id", "") || supportsLinks(true, "", "", "") {
		t.Fatal("terminal capabilities must account for redirects, dumb terminals and an ordinary conhost")
	}
}

func TestMarkdownLinkSyntaxAndFallback(t *testing.T) {
	testTerminalLinks(t, false)
	for _, tc := range []struct{ input, want string }{
		{`use [**docs**](https://a.test/F_(x) "title").`, "use docs (https://a.test/F_(x))."},
		{`[a \[test\]](https://a.test/x\(b\))`, "a [test] (https://a.test/x(b))"},
		{`\[not a link\](example)`, "[not a link](example)"},
		{`[src](<C:/my repo/a.go:12>)`, "src (C:/my repo/a.go:12)"},
		{`<https://a.test/path>`, "https://a.test/path"},
		{`[live](https://a.test`, "[live](https://a.test"},
		{"``link ` [test](https://example.com)``", "link ` [test](https://example.com)"},
	} {
		line := renderInline(tc.input)
		if got := ansi.Strip(line); got != tc.want || strings.Contains(line, "\x1b]") {
			t.Errorf("%q => %q, want %q", tc.input, line, tc.want)
		}
	}
}

func TestMarkdownLinksSurvivePhysicalWrapping(t *testing.T) {
	testTerminalLinks(t, true)
	for _, url := range []string{"https://example.com/F_(x)", "https://example.com/?colors=a;b"} {
		open, close := ansi.SetHyperlink(url), ansi.ResetHyperlink()
		for _, row := range []string{
			"after [read the long document here](" + url + ") please",
			"- [read the long document here](" + url + ")",
			"Name | Value\n---|---\nx | [read the long document here](" + url + ")",
			"url " + url + ".",
		} {
			for _, width := range []int{8, 14, 23, 80} {
				lines := markdownRows(row, width)
				if got := strings.Join(lines, "\n"); !strings.Contains(got, open) {
					t.Errorf("missing valid link at %d: %q", width, got)
				}
				for _, s := range lines {
					if ansi.StringWidth(s) > width || strings.Count(s, open) != strings.Count(s, close) {
						t.Errorf("truncated or unbalanced link at width %d: %q", width, s)
					}
					if strings.Contains(ansi.Strip(s), "document") && !strings.Contains(s, open) {
						t.Errorf("wrapped label has lost its link: %q", s)
					}
				}
			}
		}
	}
}

func TestMarkdownLinkControlCharactersAndCode(t *testing.T) {
	testTerminalLinks(t, true)
	for _, source := range []string{
		"[open](javascript:alert(1))", "[run](file:///C:/test.cmd)", "[broken](https://)",
		"[unsafe](https://example.com/&#27;]52;c;x&#7;)",
		"\x1b]8;;https://forged.test\x07injected\x1b]8;;\x07 [x](data:abc)",
		"```md\n[doc](https://example.com)\n```",
		"before ``literal ` [doc](https://example.com)`` after",
	} {
		s := strings.Join(markdownRows(source, 80), "\n")
		if strings.Contains(s, "\x1b]") || strings.ContainsAny(ansi.Strip(s), "\x1b\a") {
			t.Fatalf("unexpected control sequence in %q: %q", source, s)
		}
	}
}

func TestMarkdownLinkClipboard(t *testing.T) {
	testTerminalLinks(t, true)
	const source = "[Read docs](https://example.com)"
	row := renderInline(source)
	if !strings.Contains(row, ansi.SetHyperlink("https://example.com")) {
		t.Fatalf("missing OSC hyperlink in %q", row)
	}
	s := selection{lines: []selectableLine{{display: row}}, end: cell{0, 3}}
	if got := s.text(); got != "Read" {
		t.Fatalf("partial selection copied %q", got)
	}
	var clipboard string
	m := testUI(Actions{CopyText: func(s string) error { clipboard = s; return nil }})
	m.copyChatText("one", source)()
	if clipboard != source {
		t.Fatalf("message copy lost original Markdown: %q", clipboard)
	}
}
