package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"deltafx/internal/engine"
)

type optionView struct {
	id     string
	option ConfigOption
}

type configResult struct {
	id, key, value string
	serial         int
	options        []ConfigOption
	err            error
}

func (m *Model) configure(id, key, value string) tea.Cmd {
	if m.act.Configure == nil {
		m.status = "Chat settings unavailable."
		return nil
	}
	if key == "fast" || key == "ultrafast" {
		switch strings.ToLower(value) {
		case "on":
			value = "true"
		case "off":
			value = "false"
		}
	}
	m.begin("cmd-wait")
	serial := m.dialog.serial
	return func() tea.Msg {
		options, err := m.act.Configure(id, key, value)
		return configResult{id, key, value, serial, options, err}
	}
}

func (m *Model) configReceived(v configResult) tea.Cmd {
	t := m.threads[v.id]
	if t == nil {
		return nil
	}
	here := m.dialog.kind == "cmd-wait" && m.dialog.serial == v.serial
	if here {
		m.dialog = dialog{}
	}
	if v.err != nil {
		t.status = v.err.Error()
		return nil
	}
	for _, o := range v.options {
		if o.ID != v.key {
			continue
		}
		if v.value != "" || !here {
			t.status = fmt.Sprintf("%s · %s", o.Name, o.CurrentValue)
			return nil
		}
		m.chooseSetting(v.id, o)
		return nil
	}
	t.status = "This setting is unavailable for the current chat."
	return nil
}

func (v *optionView) filtered(query string) []engine.ConfigValue {
	if query == "" {
		return v.option.Options
	}
	q := strings.ToLower(query)
	var options []engine.ConfigValue
	for _, o := range v.option.Options {
		if strings.Contains(strings.ToLower(o.Name), q) || strings.Contains(strings.ToLower(o.Value), q) {
			options = append(options, o)
		}
	}
	return options
}

func (m *Model) optionKey(k tea.KeyMsg) tea.Cmd {
	v := m.configView
	if v == nil {
		m.dialog = dialog{}
		return nil
	}
	d := &m.dialog
	items := v.filtered(string(d.input.text))
	switch k.String() {
	case "up", "shift+tab":
		if len(items) > 0 {
			d.pick = (d.pick + len(items) - 1) % len(items)
		}
	case "down", "tab":
		if len(items) > 0 {
			d.pick = (d.pick + 1) % len(items)
		}
	case "pgup":
		d.pick = max(0, d.pick-max(1, m.height-10))
	case "pgdown":
		d.pick = max(0, min(len(items)-1, d.pick+max(1, m.height-10)))
	case "enter":
		if len(items) == 0 {
			return nil
		}
		choice := items[min(d.pick, len(items)-1)]
		m.configView = nil
		return m.applyChoice(v.id, v.option.ID, choice.Value)
	default:
		d.input.key(k)
		d.pick = 0
	}
	return nil
}

func (m *Model) optionPanel() []string {
	v := m.configView
	if v == nil {
		return nil
	}
	q := string(m.dialog.input.text)
	o := v.option
	rows := []string{mint.Bold(true).Render(" " + line(o.Name))}
	if o.CurrentValue != "" && o.ID != "tabs" {
		rows = append(rows, low.Render("  Current · "+line(o.CurrentValue)))
	}
	rows = append(rows, "  "+line(q)+"▏")
	items := v.filtered(q)
	if len(items) == 0 {
		rows = append(rows, low.Render("  No matching options"))
	} else {
		capacity := max(1, m.height-11)
		pick := min(m.dialog.pick, len(items)-1)
		start := max(0, pick-capacity+1)
		for i := start; i < min(start+capacity, len(items)); i++ {
			item := items[i]
			label := "   " + line(item.Name)
			if i == pick {
				label = mint.Render(" › " + line(item.Name))
			}
			rows = append(rows, label)
		}
		if desc := items[pick].Description; desc != "" {
			rows = append(rows, low.Render("  "+line(desc)))
		}
	}
	return append(rows, low.Render(" Type to filter   ↑↓ choose   Enter apply   Esc back"))
}
