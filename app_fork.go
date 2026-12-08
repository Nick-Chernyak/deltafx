package main

import (
	"errors"
	"strconv"

	"deltafx/internal/engine"
	"deltafx/internal/ui"
)

func (a *app) forkPoints(id string) ([]ui.ConfigValue, error) {
	w, c, err := a.info(id)
	if err != nil || c.Session == "" {
		return nil, err
	}
	points, err := engine.ForkPoints(c.Session, w.Path, c.Provider)
	if err != nil {
		return nil, err
	}
	result := make([]ui.ConfigValue, 0, len(points))
	for i := len(points) - 1; i >= 0; i-- {
		p := points[i]
		result = append(result, ui.ConfigValue{Value: strconv.Itoa(p.Index), Name: p.Text})
	}
	return result, nil
}
func (a *app) forkBefore(id string, index int, include *bool) (ui.State, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w, c, err := a.info(id)
	if err != nil {
		return ui.State{}, false, err
	}
	if p := a.chats[id]; p != nil && (p.working || p.loading) {
		return ui.State{}, false, errors.New("finish the current turn before forking")
	}
	f, ask, err := engine.ForkBefore(c.Session, w.Path, c.Provider, index, include)
	if err != nil || ask {
		return ui.State{}, ask, err
	}
	state, err := a.store.Resume(w.ID, f.ID, f.Provider, f.Title)
	if err != nil {
		return ui.State{}, false, errors.Join(err, engine.DeleteSession(f.ID, w.Path))
	}
	return a.screenState(state), false, nil
}
