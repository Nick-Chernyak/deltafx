package main

import (
	"context"
	"deltafx/internal/engine"
	"deltafx/internal/ui"
	"time"
)

func (a *app) previewUndo(id string) (ui.UndoPreview, error) {
	var preview ui.UndoPreview
	err := a.withClient(id, 30*time.Second, func(ctx context.Context, c *engine.Client) error {
		var err error
		preview, err = c.PreviewUndo(ctx)
		return err
	})
	return preview, err
}
