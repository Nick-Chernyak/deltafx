package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const usage = "mcp list | show NAME | add [--project|--global] NAME URL | add [--project|--global] NAME -- PROGRAM [ARGS...] | remove NAME | approve NAME | reject NAME | login NAME | logout NAME"

func Main(args []string, workspace string, stdout, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := manage(ctx, args, workspace, stdout); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
func manage(ctx context.Context, args []string, workspace string, w io.Writer) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	s, err := resolve(workspace)
	if err != nil {
		return err
	}
	var project, global, jsonOut bool
	var cmd, words []string
	var digest string
	cfg := serverConfig{}
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--":
			cmd = args[i+1:]
			if len(cmd) == 0 {
				return errors.New("enter an executable after --")
			}
			i = len(args)
		case "-h", "--help":
			_, err = fmt.Fprintln(w, usage)
			return err
		case "--global":
			global = true
		case "--project":
			project = true
		case "--no-login", "--no-browser": // Login is always explicit in DeltaFX.
		case "--json":
			jsonOut = true
		case "--env", "--header", "--fingerprint":
			i++
			if i >= len(args) {
				return fmt.Errorf("%s requires a value", a)
			}
			if a == "--fingerprint" {
				digest = args[i]
				continue
			}
			k, v, ok := strings.Cut(args[i], "=")
			if !ok || k == "" {
				return fmt.Errorf("%s expects NAME=VALUE", a)
			}
			if a == "--env" {
				if cfg.Env == nil {
					cfg.Env = map[string]string{}
				}
				cfg.Env[k] = v
			} else {
				if cfg.Headers == nil {
					cfg.Headers = map[string]string{}
				}
				cfg.Headers[k] = v
			}
		default:
			words = append(words, a)
		}
	}
	if project && global {
		return errors.New("choose only one config scope")
	}
	verb := args[0]
	if verb == "--help" || verb == "-h" {
		_, err = fmt.Fprintln(w, usage)
		return err
	}
	if len(cmd) > 0 && verb != "add" {
		return errors.New("only MCP add accepts a command")
	}
	if verb == "list" {
		if len(words) != 0 {
			return errors.New("usage: mcp list [--json]")
		}
		entries, err := s.entries()
		if err != nil {
			return err
		}
		view := make([]Server, 0, len(entries))
		for _, e := range entries {
			if e.Status == "configured" {
				endpoint := modConnection(ctx, s, e)
				if catalog := endpoint.catalog.Load(); catalog != nil && catalog.fingerprint == e.Fingerprint && catalog.revision == endpoint.changes.Load() {
					e.ToolsLeftOut = catalog.LeftOut
				}
			}
			view = append(view, e.Server)
		}
		if jsonOut {
			return json.NewEncoder(w).Encode(struct {
				Servers []Server `json:"servers"`
			}{view})
		}
		if len(view) == 0 {
			_, err = fmt.Fprintln(w, "No MCP servers configured.")
			return err
		}
		for _, e := range view {
			_, _ = fmt.Fprintf(w, "%s  %s  %s  %s\n", e.Name, e.Source, e.Transport, e.Status)
			if e.ToolsLeftOut != nil {
				_, _ = fmt.Fprintln(w, e.ToolsLeftOut)
			}
		}
		return nil
	}
	if len(words) == 0 {
		return errors.New(usage)
	}
	name := words[0]
	if !validName.MatchString(name) && !(name == "--all" && verb == "approve") {
		return errors.New("server names use letters, digits, underscores or hyphens")
	}
	switch verb {
	case "add":
		if len(cmd) > 0 && len(words) == 1 {
			cfg.Command, cfg.Args = cmd[0], cmd[1:]
		} else if len(cmd) == 0 && len(words) == 2 {
			cfg.URL = words[1]
		} else if len(cmd) == 0 && len(words) == 1 && name == "slack" {
			cfg.URL = "https://mcp.slack.com/mcp"
		} else {
			return errors.New("enter a URL or -- followed by a command")
		}
		if err := cfg.validate(); err != nil {
			return err
		}
		path := s.path(project)
		if err := mutate(path, func() (any, error) {
			c, err := readConfig(path)
			if err != nil {
				return nil, err
			}
			if _, ok := c.Servers[name]; ok {
				return nil, fmt.Errorf("%s already exists in this scope", name)
			}
			c.Servers[name] = cfg
			return c, nil
		}); err != nil {
			return err
		}
		extra := ""
		if project {
			extra = "; waiting for project approval"
		}
		_, err = fmt.Fprintf(w, "Added %s%s.\n", name, extra)
		return err
	case "approve", "reject":
		if len(words) != 1 {
			return errors.New("specify one project server")
		}
		if err := s.approve(name, digest, verb == "approve"); err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "Saved project decision for %s.\n", name)
		return err
	}
	if len(words) != 1 {
		return errors.New("specify one server")
	}
	entries, err := s.entries()
	if err != nil {
		return err
	}
	var matches []entry
	for _, e := range entries {
		if e.Name == name && (!global || e.Source == "profile") && (!project || e.Source == "project") {
			matches = append(matches, e)
		}
	}
	if len(matches) == 0 {
		return fmt.Errorf("no configured server named %s", name)
	}
	if verb == "remove" && len(matches) > 1 {
		return errors.New("choose --global or --project for this name")
	}
	e := matches[0]
	if verb != "remove" {
		for _, candidate := range matches {
			if candidate.Status == "configured" {
				e = candidate
				break
			}
		}
	}
	switch verb {
	case "remove":
		if e.modDir != "" {
			return errors.New("this server belongs to a mod; use /mods disable or /mods remove with its bundle name")
		}
		path := s.path(e.Source == "project")
		if err := mutate(path, func() (any, error) {
			c, err := readConfig(path)
			if err != nil {
				return nil, err
			}
			current, ok := c.Servers[name]
			if !ok || fingerprint(current) != e.Fingerprint {
				return nil, errors.New("server changed; retry")
			}
			delete(c.Servers, name)
			return c, nil
		}); err != nil {
			return err
		}
		if e.Source == "project" {
			if err := s.clearChoice(name, e.Fingerprint); err != nil {
				return err
			}
		}
		if err := deleteLogin(s.tokenFile(e)); err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, "Removed "+name+".")
		return err
	case "show":
		if e.Status != "configured" {
			_, err = fmt.Fprintf(w, "%s · %s · %s\n%s\n", e.Name, e.Transport, e.Status, e.Target)
			return err
		}
		catalog, err := discover(ctx, s, e)
		if err != nil {
			return err
		}
		if jsonOut {
			e.ToolsLeftOut = catalog.LeftOut
			return json.NewEncoder(w).Encode(map[string]any{"server": e.Server, "tools": catalog.Tools})
		}
		_, _ = fmt.Fprintf(w, "%s · %s · %d tools\n", e.Name, e.Transport, len(catalog.Tools))
		if catalog.LeftOut != nil {
			_, _ = fmt.Fprintln(w, catalog.LeftOut)
		}
		for _, t := range catalog.Tools {
			_, _ = fmt.Fprintf(w, "%s  %s\n", t.Name, t.Description)
		}
		return nil
	case "login":
		return oauthLogin(ctx, s, e, w)
	case "logout":
		if err := deleteLogin(s.tokenFile(e)); err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, "Removed the saved login for "+name+".")
		return err
	default:
		return errors.New(usage)
	}
}
func deleteLogin(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
func (s scope) clearChoice(name, hash string) error {
	path := s.trustPath()
	return mutate(path, func() (any, error) {
		choices := map[string]choice{}
		if err := readJSON(path, &choices); err != nil {
			return nil, err
		}
		key := s.trustKey(name)
		if choices[key].Fingerprint == hash {
			delete(choices, key)
		}
		return choices, nil
	})
}
