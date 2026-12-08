package ui

import (
	"fmt"
	"os"
	"strings"

	"deltafx/internal/engine"
	"deltafx/internal/themes"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Bubble Tea applies these styles on its update goroutine, before drawing the
// next frame. The Markdown cache stores styled rows and follows the same lifetime.
type themeStyles struct {
	accent, heading, inline, dim, divider, selected, strong lipgloss.Style
}

var inlineCode = lipgloss.NewStyle().Underline(true)
var originalColors = themeStyles{mint, iris, inlineCode, low, rule, chatOn, bold}
var editorial bool
var composerSurface, activeSurface lipgloss.Style
var userForeground lipgloss.TerminalColor

func userStyle(base lipgloss.Style) lipgloss.Style {
	if userForeground == nil {
		return base
	}
	return base.Foreground(userForeground)
}

func (m *Model) setTheme(n string, p themes.Palette) {
	s := originalColors
	fg := func(s lipgloss.Style, v string) lipgloss.Style {
		if v == "" {
			return s
		}
		return s.Faint(false).Foreground(lipgloss.Color(v))
	}
	bg := func(s lipgloss.Style, v string) lipgloss.Style {
		if v == "" {
			return s
		}
		return s.Background(lipgloss.Color(v))
	}
	if n == "off" || os.Getenv("NO_COLOR") != "" {
		s = themeStyles{}
		s.strong = s.strong.Bold(true)
		s.selected = s.selected.Reverse(true)
	} else if n != "fx" {
		s.accent = fg(s.accent, p.Accent)
		s.heading = fg(s.heading, p.Heading)
		s.inline = fg(s.inline, p.Code)
		s.dim = fg(s.dim, p.Dim)
		s.divider = fg(s.divider, p.Rule)
		s.strong = fg(s.strong, p.Hint)
		selectBg := p.Selection
		if selectBg == "" {
			selectBg = p.Panel
		}
		s.selected = bg(fg(s.selected, p.SelectedText), selectBg)
	}
	mint, iris, inlineCode, low, rule, chatOn, bold = s.accent, s.heading, s.inline, s.dim, s.divider, s.selected, s.strong
	m.themeName = n
	m.applySignature(p)
	editorial = n == "editorial"
	composerSurface, activeSurface = lipgloss.NewStyle(), lipgloss.NewStyle()
	if editorial {
		inlineCode = inlineCode.Underline(false)
		navGroup = navGroup.Bold(false)
		if m.motionColors() {
			composerSurface = bg(composerSurface, p.Panel)
			activeSurface = bg(activeSurface, p.Selection)
			if navFocusTint != nil {
				tint := "#303932"
				if !darkCanvas() {
					tint = "#D2DED5"
				}
				navFocusTint = lipgloss.Color(tint)
			}
		}
	}
	userForeground = nil
	if p.UserForeground != "" && m.motionColors() {
		userForeground = lipgloss.Color(p.UserForeground)
		if _, known := canvasBackground(); !known && m.userTone != "" {
			// A preset needs a known canvas to choose its light or dark tint.
			userForeground = accent.GetForeground()
		}
	}
	m.restyleTranscript()
}
func (m *Model) restoreTheme() {
	sel, err := themes.ReadSelection()
	if err == nil {
		var p themes.Palette
		p, err = themes.ResolveSelection(sel, !darkCanvas())
		if err == nil {
			m.userTone = sel.UserTone
			m.setTheme(sel.Theme, p)
			return
		}
	}
	m.setTheme("fx", themes.Palette{})
	m.status = fmt.Sprintf("Using fx colors · %v", err)
}

type themeResult struct {
	id      string
	choice  themes.Selection
	serial  int
	choices []themes.Choice
	palette themes.Palette
	err     error
}

func (m *Model) selectTheme(id, n string) tea.Cmd {
	choice := themes.Selection{Theme: n, UserTone: m.userTone}
	if command, tone, ok := strings.Cut(n, " "); ok && strings.EqualFold(command, "user") {
		choice.Theme = m.themeName
		choice.UserTone = strings.ToLower(strings.TrimSpace(tone))
		if choice.UserTone == "default" {
			choice.UserTone = ""
		}
	}
	m.begin("cmd-wait")
	serial := m.dialog.serial
	light := !darkCanvas()
	return func() tea.Msg {
		r := themeResult{id: id, choice: choice, serial: serial}
		if n == "" {
			r.choices, r.err = themes.List()
		} else {
			r.palette, r.err = themes.ResolveSelection(choice, light)
		}
		return r
	}
}
func (m *Model) themeReceived(r themeResult) {
	if m.dialog.kind != "cmd-wait" || m.dialog.serial != r.serial {
		return
	}
	m.dialog = dialog{}
	if r.err != nil && len(r.choices) == 0 {
		m.status = r.err.Error()
		return
	}
	if r.choice.Theme == "" {
		o := ConfigOption{ID: "theme", Name: "Terminal theme", CurrentValue: m.themeName}
		o.Options = append(o.Options, engine.ConfigValue{Value: "@user", Name: "User text color", Description: "Color for your draft and sent prompts"})
		for _, c := range r.choices {
			o.Options = append(o.Options, engine.ConfigValue{Value: c.Name, Name: c.Name, Description: c.Source})
		}
		m.chooseSetting(r.id, o)
		return
	}
	if err := themes.SaveSelection(r.choice); err != nil {
		m.status = err.Error()
		return
	}
	m.userTone = r.choice.UserTone
	m.setTheme(r.choice.Theme, r.palette)
	if t := m.threads[r.id]; t != nil {
		t.status = "Theme · " + m.themeName
		if m.userTone != "" {
			t.status += " · " + m.userTone
		}
	}
}

func (m *Model) chooseUserTone(id string) {
	o := ConfigOption{ID: "user-tone", Name: "User text color", CurrentValue: m.userTone}
	if o.CurrentValue == "" {
		o.CurrentValue = "default"
	}
	o.Options = append(o.Options, engine.ConfigValue{Value: "default", Name: "Theme default"})
	for _, tone := range themes.UserTones() {
		o.Options = append(o.Options, engine.ConfigValue{Value: tone, Name: strings.ToUpper(tone[:1]) + tone[1:]})
	}
	m.chooseSetting(id, o)
}
