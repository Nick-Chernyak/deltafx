package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"deltafx/internal/engine"
	"deltafx/internal/ui"
)

func (a *app) agentCommand(id, arg string) (string, error) {
	args := strings.Fields(arg)
	action, name := "status", ""
	if len(args) > 0 {
		action = args[0]
	}
	if len(args) > 1 {
		name = args[1]
	}
	if action == "profiles" && name == "" {
		workspace, _, err := a.info(id)
		if err != nil {
			return "", err
		}
		return engine.WorkerProfiles(workspace.Path)
	}
	if len(args) > 2 || (action != "status" && action != "list" && action != "stop" && action != "close" && action != "open") || ((action == "stop" || action == "close" || action == "open") && name == "") {
		return "", errors.New("use /agents, /agents profiles, /agents status [name], or /agents open|stop|close <name>")
	}
	if action == "close" {
		var result string
		err := a.withClient(id, 30*time.Second, func(ctx context.Context, c *engine.Client) error {
			var err error
			result, err = c.CloseWorker(ctx, name)
			return err
		})
		return result, err
	}
	run := func(c *engine.Client) (string, error) {
		if action == "open" {
			sid, err := c.WorkerSession(name)
			if err != nil {
				return "", err
			}
			ws, _, err := a.info(id)
			if err != nil {
				return "", err
			}
			state, err := a.resume(ws.ID, sid)
			if err != nil {
				return "", err
			}
			a.emit(ui.Event{Kind: "tabs", State: &state})
			return "Opened worker " + name + ".", nil
		}
		if action == "stop" {
			return c.StopAgent(name)
		}
		return c.WorkerSummary(name)
	}
	a.mu.Lock()
	p := a.chats[id]
	var client *engine.Client
	if p != nil {
		client = p.client
	}
	a.mu.Unlock()
	if client != nil {
		return run(client)
	}
	_, saved, err := a.info(id)
	if err != nil {
		return "", err
	}
	if saved.Session == "" {
		return "No workers in this chat.", nil
	}
	var result string
	err = a.withClient(id, 30*time.Second, func(_ context.Context, c *engine.Client) error { var err error; result, err = run(c); return err })
	return result, err
}
