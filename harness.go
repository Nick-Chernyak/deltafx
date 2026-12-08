package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"deltafx/internal/engine"
	"deltafx/internal/hooks"
	"deltafx/internal/ui"
)

func (a *app) workspacePath(id string) (string, error) {
	st, err := a.store.Read()
	if err != nil {
		return "", err
	}
	for _, w := range st.Workspaces {
		if w.ID == id {
			return w.Path, nil
		}
	}
	return "", errors.New("workspace is no longer open")
}

func (a *app) mcpCommand(workspaceID string, args []string) (*exec.Cmd, error) {
	path, err := a.workspacePath(workspaceID)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(a.ctx, a.exe, append([]string{"--mcp"}, args...)...)
	cmd.Dir = path
	cmd.WaitDelay = 2 * time.Second
	return cmd, nil
}

// withClient serializes session configuration with prompts and session reloads.
func (a *app) withClient(id string, timeout time.Duration, fn func(context.Context, *engine.Client) error) error {
	a.mu.Lock()
	if err := a.ctx.Err(); err != nil {
		a.mu.Unlock()
		return err
	}
	w, c, err := a.info(id)
	if err != nil {
		a.mu.Unlock()
		return err
	}
	p := a.chats[id]
	if p != nil && (p.loading || p.working) {
		a.mu.Unlock()
		return errors.New("wait for the current turn to finish")
	}
	if p == nil {
		p = &chatProcess{}
		a.chats[id] = p
	}
	ctx, cancel := context.WithTimeout(a.ctx, timeout)
	p.loading, p.cancel = true, cancel
	client := p.client

	a.wg.Add(1)
	a.mu.Unlock()
	defer a.wg.Done()
	defer cancel()

	if client == nil {
		if c.Session != "" {
			a.emit(ui.Event{ChatID: id, Kind: "reset"})
		}
		client, err = a.open(w, &c)
		if c.Session != "" {
			switch {
			case errors.Is(err, engine.ErrSessionInUse):
				viewErr := engine.ViewSnapshot(c.Session, w.Path, c.Provider, a.chatEmitter(id))
				if viewErr == nil {
					a.emit(ui.Event{ChatID: id, Kind: "viewing"})
				} else {
					a.emit(ui.Event{ChatID: id, Kind: "open-error", Text: viewErr.Error()})
				}
			case err != nil:
				a.emit(ui.Event{ChatID: id, Kind: "open-error", Text: err.Error()})
			default:
				a.emit(ui.Event{ChatID: id, Kind: "ready"})
			}
		}
	}
	if err == nil {
		err = fn(ctx, client)
	}
	a.mu.Lock()
	p.client, p.loading, p.cancel = client, false, nil
	if client == nil {
		delete(a.chats, id)
	}
	a.mu.Unlock()
	a.wakeForReports(id, false)
	return err
}

func (a *app) configure(id, key, value string) ([]ui.ConfigOption, error) {
	var options []ui.ConfigOption
	err := a.withClient(id, 30*time.Second, func(ctx context.Context, c *engine.Client) error {
		var err error
		options, err = c.Configure(ctx, key, value)
		return err
	})
	return options, err
}

func (a *app) direct(id, name, arg string) (string, error) {
	w, c, err := a.info(id)
	if err != nil {
		return "", err
	}
	switch name {
	case "mods":
		return a.modCommand(w.Path, arg)
	case "hooks":
		return hooks.ManageContext(a.ctx, w.Path, arg)
	case "allowlist":
		return engine.ManageAllowlist(w.Path, arg)
	case "agents":
		return a.agentCommand(id, arg)
	case "undo":
		var notice string
		err := a.withClient(id, 30*time.Second, func(ctx context.Context, client *engine.Client) error {
			var err error
			notice, err = client.Undo(ctx, arg)
			return err
		})
		return notice, err
	case "version":
		return versionBanner, nil
	case "status", "doctor":
		dir, err := engine.ProfileDir()
		if err != nil {
			return "", err
		}
		lines := []string{"Δf · native Go harness", "Workspace  " + w.Path, "Profile  " + dir, "Provider  " + c.Provider}
		for _, exe := range []string{"claude", "codex"} {
			_, err := exec.LookPath(exe)
			if err != nil {
				lines = append(lines, exe+" · not on PATH")
			} else {
				lines = append(lines, exe+" · available")
			}
		}
		return strings.Join(lines, "\n"), nil
	case "session":
		if c.Session == "" {
			return "This tab has no saved turns yet.", nil
		}
		if title, ok := engine.SavedName(c.Session, w.Path, c.Provider); ok {
			c.Title = title
		}
		return fmt.Sprintf("%s\nSession  %s\nProvider  %s\nWorkspace  %s", c.Title, c.Session, c.Provider, w.Path), nil
	case "rename":
		if _, err := a.rename(w.ID, id, arg); err != nil {
			return "", err
		}
		a.emit(ui.Event{ChatID: id, Kind: "title", Text: strings.TrimSpace(arg)})
		return "Renamed the chat.", nil
	case "stats", "fork":
		var out string
		var fork engine.Summary
		err := a.withClient(id, 30*time.Second, func(ctx context.Context, client *engine.Client) error {
			switch name {
			case "stats":
				out = client.Stats()
			case "fork":
				var err error
				fork, err = client.Fork()
				if err != nil {
					return err
				}
			}
			return nil
		})
		if name == "fork" && errors.Is(err, engine.ErrSessionInUse) {
			fork, err = engine.ForkSnapshot(c.Session, w.Path, c.Provider)
		}
		if err != nil {
			return "", err
		}
		if fork.ID != "" {
			st, err := a.store.Resume(w.ID, fork.ID, fork.Provider, fork.Title)
			if err != nil {
				return "", err
			}
			s := a.screenState(st)
			a.emit(ui.Event{Kind: "tabs", State: &s})
			out = "Opened an independent copy of the conversation."
		}
		return out, nil
	case "compact":
		var out string
		err := a.withClient(id, 10*time.Minute, func(ctx context.Context, client *engine.Client) error {
			a.emit(ui.Event{ChatID: id, Kind: "busy"})
			defer a.emit(ui.Event{ChatID: id, Kind: "done"})
			var err error
			out, err = client.Compact(ctx, arg)
			return err
		})
		return out, err
	case "shell":
		var out string
		err := a.withClient(id, 2*time.Minute, func(ctx context.Context, client *engine.Client) error {
			var err error
			out, err = client.Shell(ctx, arg)
			return err
		})
		return out, err
	}
	return "", fmt.Errorf("/%s is unavailable in this engine", name)
}

func (a *app) history(workspace string) ([]ui.HistoryItem, error) {
	path, err := a.workspacePath(workspace)
	if err != nil {
		return nil, err
	}
	list, err := engine.History(path)
	if err != nil {
		return nil, err
	}
	rows := make([]ui.HistoryItem, len(list))
	for i, s := range list {
		rows[i] = ui.HistoryItem{ID: s.ID, Title: s.Title, Provider: s.Provider, Updated: s.Updated}
	}
	return rows, nil
}
func (a *app) resume(workspace, id string) (ui.State, error) {
	rows, err := a.history(workspace)
	if err != nil {
		return ui.State{}, err
	}
	for _, s := range rows {
		if s.ID == id {
			st, err := a.store.Resume(workspace, id, s.Provider, s.Title)
			return a.screenState(st), err
		}
	}
	return ui.State{}, errors.New("saved chat not found in this workspace")
}
