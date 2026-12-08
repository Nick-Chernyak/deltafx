package ui

import (
	"strings"
	"testing"

	"deltafx/internal/themes"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestEditorialGeometryAndInspector(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	m := testUI(Actions{})
	defer m.setTheme("fx", themes.Palette{})
	p, err := themes.Resolve("editorial", false)
	if err != nil {
		t.Fatal(err)
	}
	m.setTheme("editorial", p)
	for _, size := range [][2]int{{32, 16}, {80, 24}, {100, 30}, {140, 40}, {200, 50}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		left, width := m.paneGeometry()
		if width > 100 || left+width >= size[0] {
			t.Fatalf("invalid geometry %d + %d in %v", left, width, size)
		}
		rows := strings.Split(ansi.Strip(m.View()), "\n")
		if len(rows) != size[1] {
			t.Fatalf("height %d", len(rows))
		}
		found := false
		for y, row := range rows {
			if ansi.StringWidth(row) > size[0] {
				t.Fatalf("row exceeds %v: %s", size, row)
			}
			before, _, ok := strings.Cut(row, toolsButton)
			if ok {
				found = true
				m.mouse(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: ansi.StringWidth(before) + 1, Y: y})
				if m.dialog.kind != "tool-log" {
					t.Fatalf("misaligned inspector at size %v", size)
				}
				m.key(tea.KeyMsg{Type: tea.KeyEsc})
			}
		}
		if size[0] >= 80 && !found {
			t.Fatalf("missing tools target at %v", size)
		}
	}
}
