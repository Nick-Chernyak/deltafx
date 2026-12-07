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
	ContextWindow                int
	Value, ID, Name, Description string
	Efforts                      []string
	DefaultEffort                string
}
type Selection struct {
	ContextWindow int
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
		c := ModelChoice{Value: id, ID: id, Name: id, Description: m.Description, ContextWindow: m.ContextWindow}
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
	s.ContextWindow = current.ContextWindow
	return s, nil
}

type cachedSelection struct {
	at time.Time
	s  Selection
}

type catalogLookup struct {
	done      chan struct{}
	selection Selection
	err       error
}

var modelCache = struct {
	sync.Mutex
	items   map[[2]string]cachedSelection
	running map[[2]string]*catalogLookup
}{items: map[[2]string]cachedSelection{}, running: map[[2]string]*catalogLookup{}}

func Discover(ctx context.Context, provider, model string) (Selection, error) {
	if model == "default" {
		model = ""
	}
	if provider != "claude" && provider != "codex" {
		return discoverMod(ctx, provider, model)
	}
	key := [2]string{provider, model}
	modelCache.Lock()
	if v, ok := modelCache.items[key]; ok && time.Since(v.at) < time.Minute {
		modelCache.Unlock()
		return v.s, nil
	}
	if flight := modelCache.running[key]; flight != nil {
		modelCache.Unlock()
		select {
		case <-ctx.Done():
			return Selection{}, ctx.Err()
		case <-flight.done:
			return flight.selection, flight.err
		}
	}
	flight := &catalogLookup{done: make(chan struct{})}
	modelCache.running[key] = flight
	modelCache.Unlock()
	s, err := discoverCLI(ctx, provider, model)
	if err == nil {
		saveDisplayCatalog(provider, model, s)
	}
	modelCache.Lock()
	if err == nil {
		modelCache.items[key] = cachedSelection{time.Now(), s}
	}
	flight.selection, flight.err = s, err
	delete(modelCache.running, key)
	close(flight.done)
	modelCache.Unlock()
	return s, err
}

func discoverCLI(ctx context.Context, provider, model string) (Selection, error) {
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
