package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestPipeTableFitsAndAligns(t *testing.T) {
	text := "**Name** | Rate | State\n:--- | ---: | :---:\nAlpha | 7 | go\nB | 200 | yes\n\nAfter"
	rows := markdownRows(text, 60)
	strip := func(i int) string { return ansi.Strip(rows[i]) }
	if strip(0) != "Name  │ Rate │ State" || strip(1) != "──────┼──────┼──────" || strip(2) != "Alpha │    7 │  go" || strip(3) != "B     │  200 │  yes" || strip(5) != "After" {
		t.Fatalf("table:\n%s", ansi.Strip(strings.Join(rows, "\n")))
	}
}
func TestPipeTableResizeEscapesAndStreaming(t *testing.T) {
	text := "| Key | Details |\n| --- | :--- |\n| 界面 | `a\\|b` and many words |\n| β | short |\n| only |"
	for _, width := range []int{9, 14, 19, 24, 80} {
		rows := markdownRows(text, width)
		out := ansi.Strip(strings.Join(rows, "\n"))
		for _, row := range rows {
			if ansi.StringWidth(row) > width {
				t.Errorf("%q exceeds %d", row, width)
			}
		}
		if !strings.Contains(out, "界面") || !strings.Contains(out, "only") || !strings.Contains(out, "short") || !strings.Contains(out, "a|b") {
			t.Errorf("cell text lost at %d:\n%s", width, out)
		}
		if width == 9 && (strings.Contains(out, "┼") || strings.Count(out, "Details") != 3) {
			t.Errorf("narrow fallback:\n%s", out)
		}
	}
	for _, raw := range []string{"a | b\n| --- |", "a | b\n-- | nope", "~~~\na | b\n---|---\n~~~", "x \\| y\n--- | ---"} {
		if s := ansi.Strip(strings.Join(markdownRows(raw, 40), "\n")); strings.Contains(s, "┼") {
			t.Fatalf("recognized spurious table: %s", s)
		}
	}
}
