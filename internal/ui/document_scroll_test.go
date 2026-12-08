package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestDocumentScrollbarTracksTheVisiblePage(t *testing.T) {
	m := testUI(Actions{})
	m.width, m.height = 130, 32
	d := m.prepareDocument("notes.md", "", false)
	var text strings.Builder
	for i := 1; i <= 350; i++ {
		fmt.Fprintf(&text, "Line %03d\n", i)
	}
	d.body.setText(text.String())
	for _, expanded := range []bool{false, true} {
		d.expanded = expanded
		d.body.position = documentPosition{}
		divider, width, _ := m.documentGeometry()
		h := m.documentHeight(divider)
		rows := func() []string { return strings.Split(ansi.Strip(m.View()), "\n") }
		if !strings.HasSuffix(strings.TrimSpace(rows()[0]), "0%") {
			t.Fatal("missing initial position", rows()[0])
		}
		// Clicking the track pages once. A click on the thumb itself must
		// preserve the precise row, even when it represents many lines.
		previewClick(m, m.width-1, h-1)
		bar := d.scrollbar(width, h, m.themeName)
		if bar.top != bar.track-1 {
			t.Fatalf("page click moved to %d, want %d", bar.top, bar.track-1)
		}
		previewClick(m, m.width-1, 2+bar.first)
		if d.body.top(bar.track) != bar.top {
			t.Fatal("clicking the thumb changed the reading position")
		}
		v := tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: m.width - 1, Y: 2 + bar.first}
		m.mouse(v)
		v.Action, v.X, v.Y = tea.MouseActionMotion, m.width-4, h+1
		m.mouse(v)
		v.Action = tea.MouseActionRelease
		m.mouse(v)
		screen := rows()
		if d.scrollDragOffset != 0 || !strings.Contains(screen[h-1], "Line 350") || !strings.HasSuffix(strings.TrimSpace(screen[0]), "100%") {
			t.Fatalf("drag did not reach the last line (expanded %v):\n%s", expanded, strings.Join(screen, "\n"))
		}
		if got := ansi.StringWidth(screen[h-1]); got != m.width {
			t.Fatalf("scrollbar at wrong column: rendered %d of %d cells", got, m.width)
		}
	}
	d.body.setText("Everything fits")
	if got := d.scrollbar(m.width, m.height, m.themeName); got.maxTop != 0 {
		t.Fatal("short document has a scrollbar", got)
	}
}
