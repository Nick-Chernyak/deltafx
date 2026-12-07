package engine

import (
	"context"
	"time"

	"deltafx/internal/hooks"
)

func (c *Client) runHook(ctx context.Context, event string, fields map[string]any) error {
	if c.j.ParentID != "" || c.j.Mode == "read-only" || c.j.Workspace == "" {
		return nil
	}
	if fields == nil {
		fields = map[string]any{}
	}
	_, transcript, _ := journalPaths(c.ID)
	fields["session_id"] = c.ID
	fields["transcript_path"] = transcript
	fields["cwd"] = c.j.Workspace
	fields["permission_mode"] = c.j.Mode
	fields["hook_event_name"] = event
	fields["fx_surface"] = "interactive"
	return hooks.Run(ctx, c.j.Workspace, event, fields)
}
func (c *Client) observeHook(ctx context.Context, event string, fields map[string]any) {
	if err := c.runHook(ctx, event, fields); err != nil && ctx.Err() == nil && c.emit != nil {
		c.emit(Event{Kind: "notice", Text: err.Error()})
	}
}
func (c *Client) closingHook(event string, fields map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c.observeHook(ctx, event, fields)
}
