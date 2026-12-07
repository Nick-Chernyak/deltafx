package ui

import (
	"deltafx/internal/themes"
	"github.com/charmbracelet/lipgloss"
	"github.com/lucasb-eyer/go-colorful"
	"github.com/muesli/termenv"
)

var (
	navDisclosure, navDivider lipgloss.Style
	navFocusTint              lipgloss.TerminalColor
)

func navRowStyle(s lipgloss.Style, focused bool) lipgloss.Style {
	if !focused {
		return s
	}
	if navFocusTint == nil {
		// In reverse video, equal default colors across all spans keep a
		// single selection even when the row has an accented status glyph.
		return s.UnsetForeground().UnsetBackground().Faint(false).Reverse(true)
	}
	return s.Background(navFocusTint)
}

func (m *Model) applySidebarPalette(p themes.Palette, dark, known bool) {
	navSurface = lipgloss.NewStyle()
	navBrand = accent.Bold(true)
	navGroup, navMuted = navSurface.Bold(true), navSurface
	navActive = navSurface.Bold(true)
	navDisclosure, navDivider = navSurface.Faint(true), navSurface.Faint(true)
	navFocusTint = nil
	if !known || !m.motionColors() || lipgloss.ColorProfile() == termenv.ANSI {
		return
	}
	gray := func(hex, index string) lipgloss.CompleteColor {
		return lipgloss.CompleteColor{TrueColor: hex, ANSI256: index}
	}
	group, inactive := gray("#444444", "238"), gray("#656565", "241")
	disclosure, divider, focus := gray("#737373", "243"), gray("#D5D5D0", "252"), gray("#E1E3DF", "254")
	if dark {
		group, inactive = gray("#C2C2C2", "250"), gray("#999999", "246")
		disclosure, divider, focus = gray("#808080", "244"), gray("#292929", "235"), gray("#242424", "235")
	}
	legible := func(value string, fallback lipgloss.CompleteColor) lipgloss.TerminalColor {
		if value != "" {
			a, _ := colorful.Hex(value)
			b, _ := colorful.Hex(focus.TrueColor)
			_, x, _ := a.Xyz()
			_, y, _ := b.Xyz()
			if (max(x, y)+0.05)/(min(x, y)+0.05) >= 4.5 {
				return lipgloss.Color(value)
			}
		}
		return fallback
	}
	navGroup = navSurface.Foreground(legible(p.Hint, group))
	navMuted = navSurface.Foreground(legible(p.Dim, inactive))
	navDisclosure = navSurface.Foreground(disclosure)
	navDivider = navSurface.Foreground(divider)
	navFocusTint = focus
}
