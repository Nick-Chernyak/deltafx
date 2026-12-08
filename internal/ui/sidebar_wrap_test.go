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

func TestWrappedInlineCodeAndLinkStayInTranscript(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("DFX_BACKGROUND", "dark")
	t.Setenv("NO_COLOR", "")
	testTerminalLinks(t, true)
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	m := testUI(Actions{})
	t.Cleanup(func() {
		lipgloss.SetColorProfile(previous)
		m.setTheme("fx", themes.Palette{})
	})
	m.width, m.height = 80, 24
	const url = "https://example.com/doc"
	code := strings.Repeat("Z", 410)
	m.record(Event{ChatID: "one", Kind: "text", Text: "see [`" + code + "`](" + url + ") end"})

	// Parse one frame, as a terminal does. Parsing each row separately
	// would silently reset underline and OSC 8 at each newline.
	lines := uv.NewStyledString(m.View()).Lines(ansi.GraphemeWidth)
	rail := m.railWidth()
	var active, blank bool
	var codeCells, codeRows int
	for y, row := range lines {
		before := codeCells
		reported := false
		for x := rail + 1; x < len(row); x++ {
			cell := row[x]
			if cell.Content != "Z" {
				continue
			}
			codeCells++
			if !reported && (cell.Style.Underline != uv.UnderlineSingle || cell.Link.URL != url) {
				t.Errorf("code at (%d,%d) has underline %v, link %q", x, y, cell.Style.Underline, cell.Link.URL)
				reported = true
			}
		}
		if codeCells == before {
			continue
		}
		codeRows++
		sidebar := row[:rail].String()
		active = active || strings.Contains(sidebar, "One")
		blank = blank || strings.TrimSpace(sidebar) == ""
		for x, cell := range row[:rail+1] {
			if cell.Style.Underline != uv.UnderlineNone || cell.Link.URL != "" {
				t.Errorf("sidebar %q at (%d,%d) acquired underline %v, link %q", cell.Content, x, y, cell.Style.Underline, cell.Link.URL)
				break
			}
		}
	}
	if codeCells != len(code) || codeRows < 2 || !active || !blank {
		t.Errorf("wrapped fixture: %d/%d cells, %d rows, active chat %t, empty sidebar row %t", codeCells, len(code), codeRows, active, blank)
	}
}
