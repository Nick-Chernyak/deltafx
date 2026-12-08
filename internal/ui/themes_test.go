package ui

import (
	"strings"
	"testing"

	"deltafx/internal/themes"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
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

func TestUserTonePickerKeepsBaseThemeAndDraft(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	m := testUI(Actions{})
	defer m.setTheme("fx", themes.Palette{})
	th := m.threads["one"]
	th.draft = editor{text: []rune("мой\nпромпт"), pos: 2}
	th.scroll = 3
	choose := func(filter string) tea.Cmd {
		m.optionKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(filter)})
		return m.optionKey(tea.KeyMsg{Type: tea.KeyEnter})
	}

	m.Update(m.selectTheme("one", "geist")())
	m.Update(m.selectTheme("one", "")())
	choose("user text")
	if m.configView == nil || m.configView.option.ID != "user-tone" || len(m.configView.option.Options) != 7 {
		t.Fatal("missing user text color picker")
	}
	m.Update(choose("frost")())
	if m.themeName != "geist" || m.userTone != "frost" || string(th.draft.text) != "мой\nпромпт" || th.draft.pos != 2 || th.scroll != 3 {
		t.Fatalf("theme=%s tint=%s draft=%q caret=%d scroll=%d", m.themeName, m.userTone, string(th.draft.text), th.draft.pos, th.scroll)
	}
	m.Update(m.selectTheme("one", "user typo")())
	if !strings.Contains(m.status, "unknown user tone") || m.userTone != "frost" {
		t.Fatalf("invalid tone changed selection: %q, %q", m.status, m.userTone)
	}
	if restored := testUI(Actions{}); restored.themeName != "geist" || restored.userTone != "frost" {
		t.Fatalf("lost saved selection: %s %s", restored.themeName, restored.userTone)
	}
	m.Update(m.selectTheme("one", "user default")())
	if m.themeName != "geist" || m.userTone != "" {
		t.Fatal("resetting the user tint also changed the base theme")
	}
}

func TestAuthorTintFollowsTerminalColorDepth(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("NO_COLOR", "")
	t.Setenv("DFX_BACKGROUND", "dark")
	m := testUI(Actions{})
	previous := lipgloss.ColorProfile()
	defer func() {
		lipgloss.SetColorProfile(previous)
		m.setTheme("fx", themes.Palette{})
	}()
	raw := lipgloss.NewStyle()
	for _, profile := range []termenv.Profile{termenv.ANSI, termenv.ANSI256, termenv.TrueColor, termenv.Ascii} {
		lipgloss.SetColorProfile(profile)
		for _, tone := range themes.UserTones() {
			selection := themes.Selection{Theme: "fx", UserTone: tone}
			p, err := themes.ResolveSelection(selection, false)
			if err != nil {
				t.Fatal(err)
			}
			m.userTone = tone
			m.setTheme("fx", p)
			want := raw.Foreground(lipgloss.Color(p.UserForeground)).Render("user")
			if got := userStyle(raw).Render("user"); got != want || (profile != termenv.Ascii && got == "user") {
				t.Fatalf("%s/%s: got %q, want %q", profile.Name(), tone, got, want)
			}
		}
	}
}
