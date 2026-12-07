package ui

import (
	"deltafx/internal/themes"
	"github.com/charmbracelet/lipgloss"
	"testing"
)

func TestThemePickerPersistsAndRestylesTranscript(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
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
	expected, _ := themes.Resolve("geist", !lipgloss.HasDarkBackground())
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
