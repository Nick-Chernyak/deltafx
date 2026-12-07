package ui

import (
	"deltafx/internal/engine"
	tea "github.com/charmbracelet/bubbletea"
	"strings"
	"testing"
)

func TestSettingsHeaderAndClickBeforeFirstTurn(t *testing.T) {
	choices := []ConfigOption{{ID: "model", Name: "Model", CurrentValue: "default", EffectiveValue: "model-A", Options: []engine.ConfigValue{{Value: "default", Name: "Default"}, {Value: "model-B", Name: "Model B"}}}, {ID: "effort", CurrentValue: "default", EffectiveValue: "low"}}
	m := testUI(Actions{InspectSettings: func(string) ([]ConfigOption, error) { return choices, nil }, Configure: func(_, key, value string) ([]ConfigOption, error) {
		if key != "model" {
			t.Fatal(key)
		}
		if value != "" {
			updated := append([]ConfigOption(nil), choices...)
			updated[0].CurrentValue = value
			updated[0].EffectiveValue = value
			return updated, nil
		}
		return choices, nil
	}})
	chat := activeChat(m.workspace())
	load := m.inspectSettings(chat.ID)
	m.Update(load())
	model, effort := m.modelLabels(chat)
	if model != "model-A" || effort != "low" {
		t.Fatal(model, effort)
	}
	stale := m.inspectSettings(chat.ID)
	setDraft(m.threads[chat.ID], "/mod")
	open := m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if open == nil {
		t.Fatal("model search did not open immediately")
	}
	m.Update(open())
	if !strings.Contains(strings.Join(m.optionPanel(), "\n"), "Model B") {
		t.Fatal("missing model list")
	}
	click := m.optionMouse(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, Y: 4})
	if click == nil {
		t.Fatal("could not select model with mouse")
	}
	m.Update(click())
	m.Update(stale())
	model, _ = m.modelLabels(chat)
	if model != "model-B" {
		t.Fatal("stale settings overrode model selection", model)
	}
}
