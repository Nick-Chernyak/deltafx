package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"strings"
	"time"

	"deltafx/internal/hooks"
)

type hookState struct {
	source, startContext, nextContext string
	started                           bool
	deniedRetries, turnID             int
}

func (c *Client) dispatchHook(ctx context.Context, event string, fields map[string]any) (hooks.Outcome, error) {
	if (c.j.ParentID != "" && c.owner == nil) || c.workerAccess() == "read-only" || c.j.Workspace == "" {
		return hooks.Outcome{}, nil
	}
	if fields == nil {
		fields = map[string]any{}
	}
	fields["session_id"], fields["transcript_path"], fields["cwd"] = c.ID, sessionTranscript(c.ID), c.j.Workspace
	fields["permission_mode"], fields["hook_event_name"], fields["fx_surface"] = c.j.Mode, event, "interactive"
	if c.hookState.turnID > 0 {
		fields["fx_turn_id"] = c.hookState.turnID
	}
	if !c.interactive {
		fields["fx_surface"] = "ask"
	}
	if c.j.ParentID != "" {
		fields["fx_surface"], fields["agent_id"] = "subagent", c.ID
	}
	dispatch := hooks.Dispatch
	if c.j.Native != nil {
		dispatch = hooks.DispatchNative
	}
	out, err := dispatch(ctx, c.j.Workspace, event, fields)
	for _, n := range out.Notices {
		c.emit(Event{Kind: "notice", Text: n})
	}
	return out, err
}

func (c *Client) runHook(ctx context.Context, event string, fields map[string]any) error {
	out, err := c.dispatchHook(ctx, event, fields)
	if err != nil {
		return err
	}
	return out.Blocked()
}

func (c *Client) observeHook(ctx context.Context, event string, fields map[string]any) {
	out, err := c.dispatchHook(ctx, event, fields)
	if err != nil && ctx.Err() == nil && c.emit != nil {
		c.emit(Event{Kind: "notice", Text: err.Error()})
		return
	}
	switch event {
	case "SessionStart", "SubagentStart":
		c.hookState.startContext = hookNote(event, "", out.Context)
	case "PostModelSwitch":
		c.hookState.nextContext = joinHookNotes(c.hookState.nextContext, hookNote(event, "", out.Context))
	}
}

func hookNote(event, tool, body string) string {
	if body == "" {
		return ""
	}
	attr := ""
	if tool != "" {
		attr = fmt.Sprintf(" tool=%q", html.EscapeString(tool))
	}
	return fmt.Sprintf("<hook-context event=%q%s>\n%s\n</hook-context>", event, attr, strings.ReplaceAll(body, "</hook-context>", "&lt;/hook-context>"))
}
func joinHookNotes(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "\n\n" + b
}

func (c *Client) afterTool(ctx context.Context, fields map[string]any, preNote string, result *toolOutput, executionErr *error) {
	event := "PostToolUse"
	if *executionErr != nil {
		event = "PostToolUseFailure"
		fields["error"] = (*executionErr).Error()
		fields["is_interrupt"] = ctx.Err() != nil
	} else {
		value := clampText(result.text, 1<<20)
		if json.Valid([]byte(value)) {
			fields["tool_response"] = json.RawMessage(value)
		} else {
			fields["tool_response"] = value
		}
	}
	out, err := c.dispatchHook(ctx, event, fields)
	if err != nil {
		if ctx.Err() == nil {
			c.emit(Event{Kind: "notice", Text: err.Error()})
		}
		return
	}
	if out.Output != nil && *executionErr == nil {
		result.text = *out.Output
		result.images = nil
	}
	name, _ := fields["tool_name"].(string)
	result.text = joinHookNotes(result.text, joinHookNotes(preNote, hookNote(event, name, out.Context)))
	if out.Stop != "" {
		result.stop = out.Stop
	}
}

func (c *Client) stopContinuation(ctx context.Context, count int, reply string) string {
	if count >= 3 {
		return ""
	}
	event := "Stop"
	if c.j.ParentID != "" {
		event = "SubagentStop"
	}
	out, err := c.dispatchHook(ctx, event, map[string]any{"last_assistant_message": reply, "stop_hook_active": count > 0})
	if err != nil {
		if ctx.Err() == nil {
			c.emit(Event{Kind: "notice", Text: err.Error()})
		}
		return ""
	}
	return hookNote(event, "", out.Continue)
}
func (c *Client) closingHook(event string, fields map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c.observeHook(ctx, event, fields)
}
