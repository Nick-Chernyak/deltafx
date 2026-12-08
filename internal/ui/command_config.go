package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"deltafx/internal/engine"
)

type optionView struct {
	id      string
	option  ConfigOption
	details string
}

type configResult struct {
	id, key, value string
	serial         int
	options        []ConfigOption
	err            error
}

type settingsLoaded struct {
	id       string
	revision uint64
	options  []ConfigOption
	err      error
}

func (m *Model) inspectSettings(id string) tea.Cmd {
	t := m.threads[id]
	if t == nil || m.act.InspectSettings == nil {
		return nil
	}
	t.settingsRev++
	revision := t.settingsRev
	live := func() tea.Msg { o, err := m.act.InspectSettings(id); return settingsLoaded{id, revision, o, err} }
	if m.act.CachedSettings != nil && len(t.settings) == 0 {
		return tea.Sequence(func() tea.Msg { return settingsLoaded{id, revision, m.act.CachedSettings(id), nil} }, live)
	}
	return live
}

func (m *Model) settingsLoaded(v settingsLoaded) {
	t := m.threads[v.id]
	if t == nil || t.settingsRev != v.revision {
		return
	}
	if v.err != nil && t.model != "" {
		return
	}
	t.applySettings(v.options)
	if view := m.configView; v.err == nil && m.dialog.kind == "config-choice" && view != nil && view.id == v.id {
		for _, o := range v.options {
			if o.ID == view.option.ID {
				old := view.filtered(string(m.dialog.input.text))
				selected := ""
				if m.dialog.pick < len(old) {
					selected = old[m.dialog.pick].Value
				}
				view.option = o
				m.dialog.pick = 0
				for i, item := range view.filtered(string(m.dialog.input.text)) {
					if item.Value == selected {
						m.dialog.pick = i
						break
					}
				}
			}
		}
	}
	if v.err != nil && t.model == "" {
		t.model = "Model unavailable"
	}
}

func (t *thread) applySettings(options []ConfigOption) {
	if len(options) > 0 && (options[0].ID == "model" || options[0].ID == "effort") {
		t.settings = options
	}
	for _, o := range options {
		value := o.EffectiveValue
		if value == "" && o.CurrentValue != "default" {
			value = o.CurrentValue
			if o.ID == "model" && value != "" {
				value += " (selected)"
			}
		}
		switch o.ID {
		case "model":
			t.model = value
		case "effort":
			t.effort = value
		case "mode":
			t.mode = o.CurrentValue
		}
	}
}

func (m *Model) modelLabels(c *Chat) (model, effort string) {
	if c == nil {
		return "", ""
	}
	if t := m.threads[c.ID]; t != nil {
		model, effort = t.model, t.effort
	}
	if model == "" {
		model = "CLI default"
	}
	if effort == "" {
		effort = "auto"
	}
	return model, effort
}

func (m *Model) configure(id, key, value string) tea.Cmd {
	if t := m.threads[id]; t != nil && (t.busy || t.loading) {
		t.status = "Wait for this turn to finish, or press Esc twice to stop it."
		m.dialog = dialog{}
		return nil
	}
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
	if value == "" && (key == "model" || key == "effort") {
		if t := m.threads[id]; t != nil && len(t.settings) > 0 {
			options := t.settings
			return func() tea.Msg { return configResult{id, key, value, serial, options, nil} }
		}
		if m.act.InspectSettings != nil {
			return func() tea.Msg {
				options, err := m.act.InspectSettings(id)
				return configResult{id, key, value, serial, options, err}
			}
		}
	}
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
	if v.value != "" {
		t.settingsRev++
	}
	t.applySettings(v.options)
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
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return v.option.Options
	}
	var options []engine.ConfigValue
	for _, o := range v.option.Options {
		if strings.Contains(strings.ToLower(o.Name+" "+o.Value+" "+o.Description), q) {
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
	if v.option.ID == "confirm-delete" {
		switch k.String() {
		case "y", "Y":
			m.configView = nil
			return m.applyChoice(v.id, v.option.ID, "delete")
		case "n", "N":
			m.dialog = dialog{}
			m.configView = nil
			return nil
		}
		return nil
	}
	d := &m.dialog
	items := v.filtered(string(d.input.text))
	switch k.String() {
	case "f2":
		if len(items) > 0 {
			choice := items[min(d.pick, len(items)-1)]
			v.details = choice.Name + "\n" + choice.Description
		}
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
	if v.details != "" {
		return m.textPanel(o.Name, v.details)
	}
	if o.ID == "confirm-delete" {
		return []string{alert.Bold(true).Render(" " + line(o.Name)), "", " Its saved conversation and attachments will be removed.", "", low.Render(" Y delete    N or Esc keep")}
	}
	rows := []string{bold.Render(" " + line(o.Name))}
	if showsCurrent(o) {
		current := o.CurrentValue
		if o.EffectiveValue != "" && o.EffectiveValue != current {
			current += " · " + o.EffectiveValue
		}
		rows = append(rows, low.Render("  Current · "+line(current)))
	}
	rows = append(rows, pickerFilter(m.dialog.input, m.width))
	items := v.filtered(q)
	if len(items) == 0 {
		rows = append(rows, low.Render("  No matching options"))
	} else {
		capacity := max(1, m.height-11)
		pick := min(m.dialog.pick, len(items)-1)
		start := max(0, pick-capacity+1)
		for i := start; i < min(start+capacity, len(items)); i++ {
			item := items[i]
			meta := item.Description
			if item.Value == o.CurrentValue {
				meta = "current"
			}
			rows = append(rows, pickerRow(item.Name, meta, i == pick, m.width))
		}
		if focused := items[pick]; focused.Description != "" && focused.Value == o.CurrentValue {
			rows = append(rows, low.Render("  "+line(focused.Description)))
		}
	}
	return append(rows, low.Render(uiLabel(" ↑↓ navigate · Enter select · F2 details · Esc back")))
}

func showsCurrent(o ConfigOption) bool {
	return o.CurrentValue != "" && o.ID != "tabs" && o.ID != "workspaces"
}

// Coordinates are relative to the first row of the picker. Confirmation
// dialogs keep their own explicit keyboard confirmation.
func (m *Model) optionMouse(v tea.MouseMsg) tea.Cmd {
	view := m.configView
	if view == nil || view.details != "" || strings.HasPrefix(view.option.ID, "confirm-") {
		return nil
	}
	first := 2
	if showsCurrent(view.option) {
		first++
	}
	size := len(view.filtered(string(m.dialog.input.text)))
	return m.pickWithMouse(v, size, first, max(1, m.height-11), m.optionKey)
}

func (m *Model) selectorMouse(v tea.MouseMsg) tea.Cmd {
	q := string(m.dialog.input.text)
	switch m.dialog.kind {
	case "config-choice":
		return m.optionMouse(v)
	case "history":
		if m.historyView.details == "" {
			return m.pickWithMouse(v, len(m.historyView.matches(q)), 2, max(1, m.height-9), m.historyKey)
		}
	case "commands":
		return m.pickWithMouse(v, len(m.filterCommands(q, true)), 2, max(1, m.height-9), m.commandDialog)
	}
	return nil
}

func (m *Model) pickWithMouse(v tea.MouseMsg, count, first, capacity int, onKey func(tea.KeyMsg) tea.Cmd) tea.Cmd {
	if count == 0 {
		return nil
	}
	switch v.Button {
	case tea.MouseButtonWheelUp:
		m.dialog.pick = max(0, m.dialog.pick-1)
	case tea.MouseButtonWheelDown:
		m.dialog.pick = min(count-1, m.dialog.pick+1)
	case tea.MouseButtonLeft:
		if v.Action != tea.MouseActionPress {
			return nil
		}
		start := max(0, m.dialog.pick-capacity+1)
		row := v.Y - first
		if row < 0 || row >= capacity || start+row >= count {
			return nil
		}
		m.dialog.pick = start + row
		return onKey(tea.KeyMsg{Type: tea.KeyEnter})
	}
	return nil
}
