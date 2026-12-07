package ui

import (
	"deltafx/internal/themes"
	"github.com/charmbracelet/lipgloss"
	"testing"
)

func TestThemePickerPersistsAndRestylesTranscript(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("NO_COLOR", "")
	m := New(State{}, Actions{})
	defer m.setTheme("fx", themes.Palette{})
	m.threads["chat"] = &thread{entries: []entry{{cacheLines: []string{"old colors"}}}}
	run := func(name string) { cmd := m.selectTheme("chat", name); m.Update(cmd()) }
	run("")
	if m.configView == nil || m.configView.option.ID != "theme" {
		t.Fatal("missing picker")
	}
	cmd := m.applyChoice("chat", "theme", "geist")
	m.Update(cmd())
	if m.themeName != "geist" || m.threads["chat"].entries[0].cacheLines != nil {
		t.Fatal("theme did not replace cached rendering")
	}
	expected, _ := themes.Resolve("geist", !darkCanvas())
	if inlineCode.GetForeground() != lipgloss.Color(expected.Code) {
		t.Fatal(inlineCode.GetForeground(), expected)
	}
	if New(State{}, Actions{}).themeName != "geist" {
		t.Fatal("theme lost on restart")
	}
	run("off")
	if inlineCode.GetForeground() != (lipgloss.NoColor{}) {
		t.Fatal("terminal colors not restored")
	}
	run("fx")
	if inlineCode.GetForeground() != originalColors.inline.GetForeground() {
		t.Fatal("defaults did not restore")
	}
}

func TestWorkspaceAndChatShareCanvasInLightAndDarkThemes(t *testing.T) {
	m := testUI(Actions{})
	defer m.setTheme("fx", themes.Palette{})
	for _, name := range []string{"fx", "off", "geist", "beige", "dotmatrix", "breadbin"} {
		for _, light := range []bool{false, true} {
			p, err := themes.Resolve(name, light)
			if err != nil {
				t.Fatal(err)
			}
			m.setTheme(name, p)
			for _, style := range []lipgloss.Style{navSurface, navMuted, navBrand, navGroup, low, rule} {
				if style.GetBackground() != (lipgloss.NoColor{}) {
					t.Fatalf("%s (light=%v) painted a panel background", name, light)
				}
			}
		}
	}
}
