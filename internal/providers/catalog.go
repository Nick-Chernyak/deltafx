package providers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// ModelChoice keeps the selectable CLI value separate from the model ID
// actually used on the wire. Claude aliases such as "opus" can change.
type ModelChoice struct {
	Value, ID, Name, Description string
	Efforts                      []string
	DefaultEffort                string
}
type Selection struct {
	Models        []ModelChoice
	Model, Effort string
	Efforts       []string
}

func codexSelection(list []modelInfo, selected string) (Selection, error) {
	var s Selection
	var current, defaultChoice ModelChoice
	for _, m := range list {
		id := m.Model
		if id == "" {
			id = m.ID
		}
		if m.Hidden || id == "" {
			continue
		}
		c := ModelChoice{Value: id, ID: id, Name: id, Description: m.Description}
		for _, e := range m.SupportedReasoningEfforts {
			// "ultra" is a CLI orchestration mode, outside the Responses
			// API's reasoning.effort values.
			switch e.ReasoningEffort {
			case "none", "minimal", "low", "medium", "high", "xhigh", "max":
				c.Efforts = append(c.Efforts, e.ReasoningEffort)
			}
		}
		if slices.Contains(c.Efforts, m.DefaultReasoningEffort) {
			c.DefaultEffort = m.DefaultReasoningEffort
		}
		s.Models = append(s.Models, c)
		if defaultChoice.ID == "" || m.IsDefault {
			defaultChoice = c
		}
		if id == selected {
			current = c
		}
	}
	if defaultChoice.ID == "" {
		return s, errors.New("Codex has no visible models")
	}
	s.Models = append([]ModelChoice{{Value: "default", ID: defaultChoice.ID, Name: "CLI default", Description: defaultChoice.ID}}, s.Models...)
	if selected == "" || selected == "default" {
		current = defaultChoice
	}
	s.Model, s.Effort, s.Efforts = current.ID, current.DefaultEffort, current.Efforts
	return s, nil
}

type cachedSelection struct {
	at time.Time
	s  Selection
}

var modelCache = struct {
	sync.Mutex
	items map[[2]string]cachedSelection
}{items: map[[2]string]cachedSelection{}}

func Discover(ctx context.Context, provider, model string) (Selection, error) {
	if model == "default" {
		model = ""
	}
	key := [2]string{provider, model}
	modelCache.Lock()
	v, ok := modelCache.items[key]
	modelCache.Unlock()
	if ok && time.Since(v.at) < time.Minute {
		return v.s, nil
	}
	var s Selection
	var err error
	switch provider {
	case "codex":
		var info credentials
		info, err = codexInfo(ctx, false, false)
		if err == nil {
			s, err = codexSelection(info.Models, model)
		}
	case "claude":
		s, err = claudeSelection(ctx, model)
	default:
		err = errors.New("unknown model provider")
	}
	if err != nil {
		return s, err
	}
	modelCache.Lock()
	modelCache.items[key] = cachedSelection{time.Now(), s}
	modelCache.Unlock()
	return s, nil
}

func (s Selection) Validate(model, effort string) error {
	if s.Model == "" && model != "" && model != "default" {
		return fmt.Errorf("model %q is no longer available; choose /model", model)
	}
	if effort != "" && effort != "default" && !slices.Contains(s.Efforts, effort) {
		return fmt.Errorf("effort %q is unavailable for this model; choose /effort", effort)
	}
	return nil
}
