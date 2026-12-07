package ui

import (
	"strings"
	"testing"

	"deltafx/internal/themes"
	"github.com/charmbracelet/lipgloss"
	"github.com/lucasb-eyer/go-colorful"
	"github.com/muesli/termenv"
)

func TestSignatureColorsFollowTerminalAndTheme(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("NO_COLOR", "")
	t.Setenv("DFX_BACKGROUND", "dark")
	t.Setenv("COLORFGBG", "")
	m := testUI(Actions{})
	oldProfile, oldDark := lipgloss.ColorProfile(), lipgloss.HasDarkBackground()
	defer func() {
		lipgloss.SetColorProfile(oldProfile)
		lipgloss.SetHasDarkBackground(oldDark)
		m.setTheme("fx", themes.Palette{})
	}()
	lipgloss.SetHasDarkBackground(true)
	for _, tc := range []struct {
		profile     termenv.Profile
		sage, green string
	}{
		{termenv.TrueColor, "38;2;163;191;181", "38;2;154;189;160"},
		{termenv.ANSI256, "38;5;109", "38;5;108"},
		{termenv.ANSI, "[36m", "[32m"},
	} {
		lipgloss.SetColorProfile(tc.profile)
		m.setTheme("fx", themes.Palette{})
		if !strings.Contains(accent.Render("›"), tc.sage) || !strings.Contains(success.Render("Δ"), tc.green) {
			t.Fatalf("%s: accent %q, success %q", tc.profile.Name(), accent.Render("›"), success.Render("Δ"))
		}
		if !m.motionColors() || m.trueColorMotion() != (tc.profile == termenv.TrueColor) {
			t.Fatalf("wrong motion capability for %s", tc.profile.Name())
		}
		row := pickerRow("model", "", true, 30)
		if strings.Count(row, tc.sage) != 1 || !strings.Contains(row, "›\x1b[0m") {
			t.Fatalf("picker accent crossed label: %q", row)
		}
	}
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(false)
	t.Setenv("DFX_BACKGROUND", "light")
	m.setTheme("fx", themes.Palette{})
	if accent.GetForeground().(lipgloss.CompleteColor).TrueColor != "#42685B" || !strings.Contains(accent.Render("›"), "38;2;") || approvalStyle(0).Render("Δ") == approvalStyle(5).Render("Δ") {
		t.Fatalf("light Sage or approval ramp missing: accent %q, pulse %q → %q", accent.Render("›"), approvalStyle(0).Render("Δ"), approvalStyle(5).Render("Δ"))
	}
	custom := themes.Palette{Accent: "#112233", Success: "#115522", Error: "#990011", Warning: "#997700", Dim: "#777777"}
	m.setTheme("custom", custom)
	if !strings.Contains(accent.Render("›"), "38;2;17;34;51") || !strings.Contains(failure.Render("×"), "38;2;153;0;17") ||
		settleStyle(0).Render("Δ") != success.Render("Δ") || settleStyle(8).Render("Δ") != low.Render("Δ") || settleStyle(1).Render("Δ") == settleStyle(7).Render("Δ") {
		t.Fatal("custom palette or settlement ramp was ignored")
	}
	m.setTheme("off", themes.Palette{})
	if m.motionColors() || accent.Render("›") != "›" {
		t.Fatal("off theme retained signature color")
	}
	t.Setenv("NO_COLOR", "1")
	m.setTheme("custom", custom)
	if m.motionColors() || failure.Render("×") != "×" || mint.Render("title") != "title" {
		t.Fatal("NO_COLOR was overridden by a selected theme")
	}
	t.Setenv("NO_COLOR", "")
	lipgloss.SetColorProfile(termenv.Ascii)
	m.setTheme("fx", themes.Palette{})
	if m.motionColors() || success.Render("+") != "+" {
		t.Fatal("monochrome renderer retained colored feedback")
	}
}

func TestBackgroundOverridePrecedesTerminalHint(t *testing.T) {
	t.Setenv("COLORFGBG", "0;default;15")
	t.Setenv("DFX_BACKGROUND", "")
	if darkCanvas() {
		t.Fatal("light terminal hint ignored")
	}
	t.Setenv("DFX_BACKGROUND", "dark")
	if !darkCanvas() {
		t.Fatal("explicit dark background ignored")
	}
	t.Setenv("COLORFGBG", "7;0")
	t.Setenv("DFX_BACKGROUND", "")
	if !darkCanvas() {
		t.Fatal("dark terminal hint ignored")
	}
	t.Setenv("DFX_BACKGROUND", "light")
	if darkCanvas() {
		t.Fatal("explicit light background ignored")
	}
}

func TestSignatureColorContrastOnReferenceBackgrounds(t *testing.T) {
	luminance := func(s string) float64 {
		c, err := colorful.Hex(s)
		if err != nil {
			t.Fatal(err)
		}
		r, g, b := c.LinearRgb()
		return 0.2126*r + 0.7152*g + 0.0722*b
	}
	for _, bg := range []string{"#101010", "#F4F4F1"} {
		p := signaturePalette(themes.Palette{}, bg == "#101010")
		for _, fg := range []string{p.Accent, p.Warning, p.Success, p.Error} {
			f, b := luminance(fg), luminance(bg)
			if contrast := (max(f, b) + 0.05) / (min(f, b) + 0.05); contrast < 4.5 {
				t.Fatalf("%s on %s: contrast %.2f", fg, bg, contrast)
			}
		}
	}
}

func TestSidebarFocusTintAndContrastAcrossProfiles(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("NO_COLOR", "")
	m := testUI(Actions{})
	oldProfile := lipgloss.ColorProfile()
	defer func() { lipgloss.SetColorProfile(oldProfile); m.setTheme("fx", themes.Palette{}) }()
	for _, mode := range []string{"light", "dark"} {
		t.Setenv("DFX_BACKGROUND", mode)
		for _, profile := range []termenv.Profile{termenv.TrueColor, termenv.ANSI256, termenv.ANSI, termenv.Ascii} {
			lipgloss.SetColorProfile(profile)
			m.setTheme("fx", themes.Palette{})
			focus := navRowStyle(navMuted, true)
			if navMuted.GetBackground() != (lipgloss.NoColor{}) || focus.GetUnderline() || !navActive.GetBold() {
				t.Fatal("blurred, focused or active row lost its role")
			}
			if profile == termenv.ANSI || profile == termenv.Ascii {
				if !focus.GetReverse() {
					t.Fatal("missing monochrome focus")
				}
				continue
			}
			fg := navMuted.GetForeground().(lipgloss.CompleteColor)
			bg := focus.GetBackground().(lipgloss.CompleteColor)
			color := func(c lipgloss.CompleteColor) colorful.Color {
				return termenv.ConvertToRGB(profile.Color(c.ANSI256))
			}
			if profile == termenv.TrueColor {
				color = func(c lipgloss.CompleteColor) colorful.Color { v, _ := colorful.Hex(c.TrueColor); return v }
			}
			_, x, _ := color(fg).Xyz()
			_, y, _ := color(bg).Xyz()
			if contrast := (max(x, y) + 0.05) / (min(x, y) + 0.05); contrast < 4.5 {
				t.Fatalf("%s %s inactive chat on focus tint: %.2f", mode, profile.Name(), contrast)
			}
		}
	}
}
