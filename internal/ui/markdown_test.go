package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestAssistantMarkdownPreservesCodeAndRemovesMarkup(t *testing.T) {
	body := "## Notes\nUse **bold**, *italics*, and `snake_case`.\n  - inspect _this_\n~~~go\n    a := \"**literal**\"\n~~~\n10. done"
	rendered := ansi.Strip(strings.Join(markdownRows(body, 70), "\n"))
	for _, s := range []string{"Notes", "Use bold, italics, and snake_case.", "  • inspect this", "┌ go", "│     a := \"**literal**\"", "10. done"} {
		if !strings.Contains(rendered, s) {
			t.Fatalf("missing %q:\n%s", s, rendered)
		}
	}
	for _, s := range []string{"##", "~~~", "*italics*", "`snake_case`"} {
		if strings.Contains(rendered, s) {
			t.Fatalf("visible markup %q:\n%s", s, rendered)
		}
	}
	user := entry{Message: Message{Role: "user", Text: "literal **word**"}}
	if !strings.Contains(ansi.Strip(strings.Join(user.rows(70, "claude", false), "\n")), "**word**") {
		t.Fatal("user input was reformatted")
	}
	if got := ansi.Strip(renderInline("src/main_test_file.go and \\*literal\\*")); got != "src/main_test_file.go and *literal*" {
		t.Fatal(got)
	}
}

func TestMarkdownRowsWrapWithoutTerminalEscapes(t *testing.T) {
	body := "- a long list entry with some words\n```\n  indented\n```\n\x1b]0;change title\a**ok**\n```go\n世界世界世界"
	for _, width := range []int{1, 2, 6, 12, 22} {
		rows := markdownRows(body, width)
		content := ansi.Strip(strings.Join(rows, "\n"))
		if strings.Contains(content, "change title") || strings.ContainsAny(content, "\x1b\a") {
			t.Fatal(content)
		}
		if !strings.Contains(strings.ReplaceAll(content, "\n", ""), "ok") {
			t.Fatal(content)
		}
		for _, row := range rows {
			if ansi.StringWidth(row) > width {
				t.Errorf("%q exceeds %d", row, width)
			}
		}
	}
	rows := markdownRows("- one two three", 7)
	if len(rows) < 2 || !strings.HasPrefix(ansi.Strip(rows[1]), "  ") {
		t.Fatalf("wrapped bullet indentation: %q", rows)
	}
}
