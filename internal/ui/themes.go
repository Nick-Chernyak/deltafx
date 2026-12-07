package ui

import (
	"fmt"

	"deltafx/internal/engine"
	"deltafx/internal/themes"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Bubble Tea applies these styles on its update goroutine, before drawing the
// next frame. The Markdown cache stores styled rows and follows the same lifetime.
type themeStyles struct {
	accent, heading, inline, dim, warning, divider, selected, strong, prompt lipgloss.Style
	surface, muted, brand, group, active, cursor                             lipgloss.Style
}

var inlineCode = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#354E52", Dark: "#B5C8C9"})
var originalColors = themeStyles{mint, iris, inlineCode, low, alert, rule, chatOn, bold, promptFill, navSurface, navMuted, navBrand, navGroup, navActive, navCursor}

func (m *Model) setTheme(n string, p themes.Palette) {
	s := originalColors
	fg := func(s lipgloss.Style, v string) lipgloss.Style {
		if v == "" {
			return s
		}
		return s.Foreground(lipgloss.Color(v))
	}
	bg := func(s lipgloss.Style, v string) lipgloss.Style {
		if v == "" {
			return s
		}
		return s.Background(lipgloss.Color(v))
	}
	if n == "off" {
		s = themeStyles{}
		s.strong = s.strong.Bold(true)
		s.selected = s.selected.Reverse(true)
		s.active = s.active.Reverse(true)
		s.cursor = s.cursor.Underline(true)
		s.brand = s.brand.Bold(true)
	} else if n != "fx" {
		s.accent = fg(s.accent, p.Accent)
		s.heading = fg(s.heading, p.Heading)
		s.inline = fg(s.inline, p.Code)
		s.dim = fg(s.dim, p.Dim)
		s.warning = fg(s.warning, p.Warning)
		s.divider = fg(s.divider, p.Rule)
		s.strong = fg(s.strong, p.Hint)
		selectBg := p.Selection
		if selectBg == "" {
			selectBg = p.Panel
		}
		s.selected = bg(fg(s.selected, p.SelectedText), selectBg)
		s.prompt = bg(s.prompt, p.Panel)
		s.surface = bg(s.surface, p.Panel)
		s.group = bg(fg(s.group, p.Hint), p.Panel)
		s.muted = bg(fg(s.muted, p.Dim), p.Panel)
		s.brand = bg(fg(s.brand, p.Accent), p.Panel)
		s.active = bg(fg(s.active, p.SelectedText), selectBg)
		s.cursor = bg(fg(s.cursor, p.Heading), selectBg)
	}
	mint, iris, inlineCode, low, alert, rule, chatOn, bold, promptFill = s.accent, s.heading, s.inline, s.dim, s.warning, s.divider, s.selected, s.strong, s.prompt
	navSurface, navMuted, navBrand, navGroup, navActive, navCursor = s.surface, s.muted, s.brand, s.group, s.active, s.cursor
	m.themeName = n
	for _, thread := range m.threads {
		for i := range thread.entries {
			thread.entries[i].cacheLines = nil
		}
	}
}
func (m *Model) restoreTheme() {
	n, err := themes.Selected()
	if err == nil {
		var p themes.Palette
		p, err = themes.Resolve(n, !lipgloss.HasDarkBackground())
		if err == nil {
			m.setTheme(n, p)
			return
		}
	}
	m.setTheme("fx", themes.Palette{})
	m.status = fmt.Sprintf("Using fx colors · %v", err)
}

type themeResult struct {
	id, name string
	serial   int
	choices  []themes.Choice
	palette  themes.Palette
	err      error
}

func (m *Model) selectTheme(id, n string) tea.Cmd {
	m.begin("cmd-wait")
	serial := m.dialog.serial
	light := !lipgloss.HasDarkBackground()
	return func() tea.Msg {
		r := themeResult{id: id, name: n, serial: serial}
		if n == "" {
			r.choices, r.err = themes.List()
		} else {
			r.palette, r.err = themes.Resolve(n, light)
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
	if r.name == "" {
		o := ConfigOption{ID: "theme", Name: "Terminal theme", CurrentValue: m.themeName}
		for _, c := range r.choices {
			o.Options = append(o.Options, engine.ConfigValue{Value: c.Name, Name: c.Name, Description: c.Source})
		}
		m.chooseSetting(r.id, o)
		return
	}
	if err := themes.Save(r.name); err != nil {
		m.status = err.Error()
		return
	}
	m.setTheme(r.name, r.palette)
	if t := m.threads[r.id]; t != nil {
		t.status = "Theme · " + r.name
	}
}
