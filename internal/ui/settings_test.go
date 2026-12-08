package ui

import (
	"deltafx/internal/engine"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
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

func TestRenderedSettingsTargetsFollowWrapAndRespectRunningTurn(t *testing.T) {
	var requests []string
	m := testUI(Actions{Configure: func(_ string, key, value string) ([]ConfigOption, error) {
		requests = append(requests, key+"="+value)
		return []ConfigOption{{ID: key, Name: "Setting", CurrentValue: "current"}}, nil
	}})
	th := m.threads["one"]
	th.model, th.effort = "模型-2", "high"
	th.draft.insert("мой черновик")
	click := func(label string, header bool) tea.Cmd {
		t.Helper()
		for y, row := range strings.Split(ansi.Strip(m.View()), "\n") {
			if (y == 0) != header {
				continue
			}
			if before, _, ok := strings.Cut(row, label); ok {
				return m.mouse(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: ansi.StringWidth(before), Y: y})
			}
		}
		t.Fatalf("missing %q in %s", label, m.View())
		return nil
	}
	for _, w := range []int{40, 80, 120} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		for _, action := range []struct{ label, key string }{{"模型-2", "model"}, {"high", "effort"}, {"Auto review", "mode"}} {
			cmd := click(action.label, action.key == "mode")
			if cmd == nil {
				t.Fatalf("width %d: click missed %s", w, action.key)
			}
			m.Update(cmd())
			if m.dialog.kind != "config-choice" || requests[len(requests)-1] != action.key+"=" {
				t.Fatalf("wrong picker for %s", action.label)
			}
			m.key(tea.KeyMsg{Type: tea.KeyEsc})
			th.model, th.effort, th.mode = "模型-2", "high", "auto"
			th.settings = nil
		}
	}
	m.record(Event{ChatID: "one", Kind: "busy"})
	if cmd := click("Auto review", true); cmd != nil || m.dialog.kind != "" || !th.busy || string(th.draft.text) != "мой черновик" {
		t.Fatal("opening settings during a turn changed the chat")
	}
}

func TestAlwaysAllowInPermissionsPickerAndCommand(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	c, err := engine.Open(t.Context(), "codex", t.TempDir(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	m := testUI(Actions{Configure: func(_ string, key, value string) ([]ConfigOption, error) {
		return c.Configure(t.Context(), key, value)
	}})
	chat := m.threads["one"]
	pressEnter := func() {
		t.Helper()
		cmd := m.key(tea.KeyMsg{Type: tea.KeyEnter})
		if cmd == nil {
			t.Fatal("expected a permission settings command", chat.status)
		}
		m.Update(cmd())
	}
	setDraft(chat, "/permissions")
	pressEnter()
	if !strings.Contains(strings.Join(m.optionPanel(), "\n"), "Always allow") {
		t.Fatal("missing Always allow in the permissions picker")
	}
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("always")})
	pressEnter()
	if chat.mode != "always" || !strings.Contains(ansi.Strip(m.View()), "Always allow") {
		t.Fatal("selected permission mode missing from header", chat.mode)
	}
	for _, mode := range []string{"auto", "always"} {
		setDraft(chat, "/permissions "+mode)
		pressEnter()
		if chat.mode != mode {
			t.Fatal("permission command selected", chat.mode, "want", mode)
		}
	}
}
