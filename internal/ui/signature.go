package ui

import (
	"cmp"
	"os"
	"strconv"
	"strings"

	"deltafx/internal/themes"
	"github.com/charmbracelet/lipgloss"
	"github.com/lucasb-eyer/go-colorful"
	"github.com/muesli/termenv"
)

var (
	accent, success, failure lipgloss.Style
	approvalSteps            [6]lipgloss.Style
	settleSteps              [9]lipgloss.Style
	rgbRamps                 bool
)

func (m *Model) motionColors() bool {
	return m.themeName != "off" && os.Getenv("NO_COLOR") == "" && lipgloss.ColorProfile() != termenv.Ascii
}

func (m *Model) trueColorMotion() bool {
	return rgbRamps && m.motionColors() && lipgloss.ColorProfile() == termenv.TrueColor
}

// On Windows the renderer can report a black default even for a terminal
// using a light profile. Honor an explicit background or its COLORFGBG hint.
func canvasBackground() (dark, known bool) {
	switch strings.ToLower(os.Getenv("DFX_BACKGROUND")) {
	case "dark":
		return true, true
	case "light":
		return false, true
	}
	hint := os.Getenv("COLORFGBG")
	if split := strings.LastIndexByte(hint, ';'); split >= 0 {
		if index, err := strconv.ParseUint(hint[split+1:], 10, 8); err == nil {
			_, _, lightness := termenv.ConvertToRGB(termenv.ANSI256Color(index)).Hsl()
			return lightness < 0.5, true
		}
	}
	return consoleBackground()
}

func darkCanvas() bool {
	if dark, known := canvasBackground(); known {
		return dark
	}
	return lipgloss.HasDarkBackground()
}

func signaturePalette(p themes.Palette, dark bool) themes.Palette {
	base := themes.Palette{Accent: "#42685B", Success: "#376645", Warning: "#86561B", Error: "#A33333", Dim: "#626262"}
	if dark {
		base = themes.Palette{Accent: "#A3BFB5", Success: "#9ABDA0", Warning: "#CFB58B", Error: "#C98585", Dim: "#777777"}
	}
	base.Accent = cmp.Or(p.Accent, base.Accent)
	base.Success = cmp.Or(p.Success, base.Success)
	base.Warning = cmp.Or(p.Warning, base.Warning)
	base.Error = cmp.Or(p.Error, base.Error)
	base.Dim = cmp.Or(p.Dim, base.Dim)
	return base
}

// Build the short ramps once per theme change. The settled row uses the
// existing muted style, including a terminal's native faint attribute.
func (m *Model) applySignature(p themes.Palette) {
	dark, known := canvasBackground()
	resolved := signaturePalette(p, dark)
	colors := m.motionColors()
	style := func(hex, indexed, ansi string) lipgloss.Style {
		s := lipgloss.NewStyle()
		if !colors {
			return s
		}
		if !known && !strings.HasPrefix(ansi, "#") {
			// A pipe or pseudoconsole may not expose the active background.
			// Use the terminal's own semantic color when the theme supplies none.
			return s.Foreground(lipgloss.Color(ansi))
		}
		return s.Foreground(lipgloss.CompleteColor{TrueColor: hex, ANSI256: indexed, ANSI: ansi})
	}
	// Both pale greens can round to the same gray in a 256-color palette.
	accent256, success256 := "23", "22"
	if dark {
		accent256, success256 = "109", "108"
	}
	accent = style(resolved.Accent, cmp.Or(p.Accent, accent256), cmp.Or(p.Accent, "6"))
	success = style(resolved.Success, cmp.Or(p.Success, success256), cmp.Or(p.Success, "2"))
	alert = style(resolved.Warning, resolved.Warning, cmp.Or(p.Warning, "3"))
	failure = style(resolved.Error, resolved.Error, cmp.Or(p.Error, "1"))
	m.applySidebarPalette(p, dark, known)
	rgbRamps = known || (p.Warning != "" && p.Success != "" && p.Dim != "")
	fromWarning, _ := colorful.Hex(resolved.Warning)
	fromSuccess, _ := colorful.Hex(resolved.Success)
	muted, _ := colorful.Hex(resolved.Dim)
	for i := range approvalSteps {
		// Stop halfway to muted so the pending approval stays legible.
		amount := 0.5 * float64(i) / float64(len(approvalSteps)-1)
		approvalSteps[i] = style(fromWarning.BlendRgb(muted, amount).Hex(), resolved.Warning, "3")
	}
	for i := range settleSteps {
		amount := float64(i) / float64(len(settleSteps)-1)
		settleSteps[i] = style(fromSuccess.BlendRgb(muted, amount).Hex(), cmp.Or(p.Success, success256), "2")
	}
	approvalSteps[0] = alert
	settleSteps[0], settleSteps[len(settleSteps)-1] = success, low
}

func approvalStyle(step int) lipgloss.Style {
	return approvalSteps[min(max(0, step), len(approvalSteps)-1)]
}

func settleStyle(step int) lipgloss.Style {
	return settleSteps[min(max(0, step), len(settleSteps)-1)]
}

func focusMarker() string {
	return accent.Render(uiLabel("›"))
}
