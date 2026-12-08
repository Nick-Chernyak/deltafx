package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"deltafx/internal/providers"
)

// ConfigOption describes a setting supported by the active provider.
type ConfigOption struct {
	ID, Name, CurrentValue string
	EffectiveValue         string
	Options                []ConfigValue
}

func settingValue(v string) string {
	if v == "" {
		return "default"
	}
	return v
}

func modelOptions(s providers.Selection, model, effort string) []ConfigOption {
	m := ConfigOption{ID: "model", Name: "Model", CurrentValue: settingValue(model), EffectiveValue: s.Model}
	for _, choice := range s.Models {
		name := choice.Name
		if choice.ID != "" && choice.ID != name {
			name += " · " + choice.ID
		}
		m.Options = append(m.Options, ConfigValue{Value: choice.Value, Name: name, Description: choice.Description})
	}
	e := ConfigOption{ID: "effort", Name: "Reasoning effort", CurrentValue: settingValue(effort), EffectiveValue: effort}
	if effort == "" {
		e.EffectiveValue = s.Effort
	}
	name := "Automatic"
	if s.Effort != "" {
		name += " · " + s.Effort
	}
	e.Options = []ConfigValue{{Value: "default", Name: name}}
	for _, level := range s.Efforts {
		e.Options = append(e.Options, ConfigValue{Value: level, Name: level})
	}
	return []ConfigOption{m, e}
}

// InspectSettings is read-only. In particular, opening a new workspace tab
// must not create an empty journal or race its first user prompt.
func InspectSettings(ctx context.Context, provider, session string) ([]ConfigOption, error) {
	model, effort, err := storedSettings(session)
	if err != nil {
		return nil, err
	}
	s, err := providers.Discover(ctx, provider, model)
	return modelOptions(s, model, effort), err
}

func storedSettings(session string) (string, string, error) {
	var model, effort string
	if session != "" {
		dir, _, err := journalPaths(session)
		if err != nil {
			return "", "", err
		}
		header, err := readSummary(dir, session)
		if err != nil {
			return "", "", err
		}
		model, effort = header.Model, header.Effort
	}
	return model, effort, nil
}
func CachedSettings(provider, session string) []ConfigOption {
	model, effort, err := storedSettings(session)
	if err != nil {
		return nil
	}
	s, ok := providers.DisplayCatalog(provider, model)
	if !ok {
		return nil
	}
	return modelOptions(s, model, effort)
}

func (c *Client) Configure(ctx context.Context, key, value string) ([]ConfigOption, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.done != nil || c.closed {
		return nil, errors.New("finish the current turn first")
	}
	next := c.j
	if key == "mode" {
		if c.j.ParentID != "" {
			mode := c.workerAccess()
			if value != "" && value != mode {
				return nil, errors.New("change the permission mode in the parent chat")
			}
			return []ConfigOption{{ID: "mode", Name: "Parent permission mode", CurrentValue: mode, Options: []ConfigValue{{Value: mode, Name: mode + " · inherited"}}}}, nil
		}
		if value != "" {
			if value != "auto" && value != "ask" && value != "read-only" && value != "always" {
				return nil, errors.New("choose auto, ask, read-only or always")
			}
			next.Mode = value
			if err := saveJournal(&next); err != nil {
				return nil, err
			}
			c.j = next
			c.closeNative()
			if value == "read-only" {
				c.terminals.Close()
				c.stopMonitors()
			}
		}
		return []ConfigOption{{ID: "mode", Name: "Tool permissions", CurrentValue: next.Mode, Options: []ConfigValue{
			{Value: "auto", Name: "Auto review", Description: "Let the harness and risk reviewer decide which calls can run."},
			{Value: "ask", Name: "Ask me", Description: "Ask before changes and external tool calls, subject to your saved approvals."},
			{Value: "read-only", Name: "Read only", Description: "Limit the agent to read-only tools."},
			{Value: "always", Name: "Always allow", Description: "Run available tools without routine permission prompts or model reviews in this chat."},
		}}}, nil
	}
	queryModel := next.Model
	if key == "model" && value != "" && strings.HasPrefix(next.Provider, "mod/") {
		queryModel = value
	}
	s, err := providers.Discover(ctx, next.Provider, queryModel)
	if err != nil {
		return nil, err
	}
	if value == "" {
		return modelOptions(s, next.Model, next.Effort), nil
	}
	switch key {
	case "model":
		i := slices.IndexFunc(s.Models, func(m providers.ModelChoice) bool { return m.Value == value })
		if i < 0 {
			i = slices.IndexFunc(s.Models, func(m providers.ModelChoice) bool { return m.Value != "default" && m.ID == value })
		}
		if i < 0 {
			return nil, fmt.Errorf("unknown model %q; open /model to see available choices", value)
		}
		next.Model = s.Models[i].Value
		if next.Model == "default" {
			next.Model = ""
		}
		s, err = providers.Discover(ctx, next.Provider, next.Model)
		if err != nil {
			return nil, err
		}
		if next.Effort != "" && !slices.Contains(s.Efforts, next.Effort) {
			next.Effort = ""
		}
	case "effort":
		value = strings.ToLower(value)
		if value == "default" || value == "auto" {
			value = ""
		}
		if err := s.Validate(next.Model, value); err != nil {
			return nil, err
		}
		next.Effort = value
	default:
		return nil, errors.New("unknown chat setting")
	}
	oldValue := c.j.Effort
	newValue := next.Effort
	if key == "model" {
		oldValue, newValue = c.j.Model, next.Model
	}
	if key == "effort" && oldValue != newValue {
		fields := map[string]any{"source": "effort", "key": key, "old_value": oldValue, "new_value": newValue}
		if err := c.runHook(ctx, "ConfigChange", fields); err != nil {
			return nil, err
		}
	}
	modelFields := map[string]any{"old_model": c.j.Model, "new_model": next.Model}
	if key == "model" && oldValue != newValue {
		if err := c.runHook(ctx, "PreModelSwitch", modelFields); err != nil {
			return nil, err
		}
	}
	if err := saveJournal(&next); err != nil {
		return nil, err
	}
	c.j = next
	c.closeNative()
	if key == "model" && oldValue != newValue {
		c.observeHook(ctx, "PostModelSwitch", modelFields)
	}
	return modelOptions(s, next.Model, next.Effort), nil
}

type ConfigValue struct {
	Value, Name, Description string
}
