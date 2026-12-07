package main

import (
	"context"
	"deltafx/internal/engine"
	"deltafx/internal/ui"
	"time"
)

func (a *app) inspectSettings(id string) ([]ui.ConfigOption, error) {
	_, c, err := a.info(id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	return engine.InspectSettings(ctx, c.Provider, c.Session)
}
