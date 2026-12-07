package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"deltafx/internal/mods"
)

type sessionKey struct{}

func WithSession(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, sessionKey{}, id)
}
func modConnection(ctx context.Context, s scope, e entry) *endpoint {
	key := e.Name
	if e.modDir != "" && e.Transport == "stdio" && (e.mod.Shared == nil || *e.mod.Shared) {
		// Reviewed mod stdio runs in its pinned directory in every workspace.
		s.workspace = ""
	} else if e.mod.Shared != nil && !*e.mod.Shared {
		id, _ := ctx.Value(sessionKey{}).(string)
		key += "\x00session=" + id
	}
	return connection(s, key)
}
func CloseSession(id string) {
	if id == "" {
		return
	}
	var old []*endpoint
	connections.Lock()
	for key, e := range connections.items {
		if strings.HasSuffix(key, "\x00session="+id) {
			old = append(old, e)
			delete(connections.items, key)
		}
	}
	connections.Unlock()
	for _, e := range old {
		_ = e.lock(context.Background())
		e.close()
		e.unlock()
	}
}

// A second terminal can change the registry without sending this process an
// invalidation. Retire obsolete mod servers on the next workspace discovery.
func retireChangedMods(ctx context.Context, s scope, entries []entry) error {
	current := map[string]string{}
	for _, decl := range entries {
		if decl.modDir != "" && decl.Status == "configured" {
			current[decl.Name] = decl.Fingerprint
		}
	}
	prefix := s.profile + "\x00" + s.workspace + "\x00"
	sharedPrefix := s.profile + "\x00\x00"
	type saved struct {
		name string
		ep   *endpoint
	}
	var checked []saved
	connections.Lock()
	for key, ep := range connections.items {
		rest, ok := strings.CutPrefix(key, prefix)
		if !ok {
			rest, ok = strings.CutPrefix(key, sharedPrefix)
		}
		if ok {
			name, _, _ := strings.Cut(rest, "\x00")
			checked = append(checked, saved{name, ep})
		}
	}
	connections.Unlock()
	for _, v := range checked {
		digest := v.ep.modDigest.Load()
		if digest == nil || *digest == current[v.name] {
			continue
		}
		if err := v.ep.lock(ctx); err != nil {
			return err
		}
		if v.ep.modDigest.Load() == digest {
			v.ep.close()
		}
		v.ep.unlock()
	}
	return nil
}

func msTimeout(v *uint32, fallback time.Duration) time.Duration {
	if v != nil {
		return time.Duration(*v) * time.Millisecond
	}
	return fallback
}

var modVariable = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]*$`)

func modExpand(src string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(src); {
		if strings.HasPrefix(src[i:], "$${") {
			b.WriteString("${")
			i += 3
			continue
		}
		if !strings.HasPrefix(src[i:], "${") {
			b.WriteByte(src[i])
			i++
			continue
		}
		j := strings.IndexByte(src[i+2:], '}')
		if j < 0 {
			return "", errors.New("unclosed MCP environment expression")
		}
		j += i + 2
		name, fallback, hasDefault := strings.Cut(src[i+2:j], ":-")
		if !modVariable.MatchString(name) {
			return "", errors.New("invalid MCP environment variable name")
		}
		v, ok := os.LookupEnv(name)
		if !ok || v == "" && hasDefault {
			if !hasDefault {
				return "", fmt.Errorf("set environment variable %s for this server", name)
			}
			v = fallback
		}
		b.WriteString(v)
		i = j + 1
	}
	return b.String(), nil
}
func (e entry) modConfig() (serverConfig, error) {
	cfg := e.Config
	if e.modDir == "" {
		return cfg, nil
	}
	var err error
	if cfg.Command != "" {
		cfg.Command, err = modExpand(cfg.Command)
		if err != nil {
			return cfg, err
		}
		if !filepath.IsAbs(cfg.Command) && strings.ContainsAny(cfg.Command, "/\\") {
			for _, part := range strings.Split(filepath.ToSlash(cfg.Command), "/") {
				if part == ".." {
					return cfg, errors.New("relative program must stay in the mod")
				}
			}
			if !filepath.IsLocal(cfg.Command) {
				return cfg, errors.New("invalid mod program path")
			}
			cfg.Command = filepath.Join(e.modDir, cfg.Command)
		}
		if cfg.Command == "." || cfg.Command == ".." {
			return cfg, errors.New("invalid mod program path")
		}
		cfg.Args = append([]string(nil), cfg.Args...)
		for i, s := range cfg.Args {
			cfg.Args[i], err = modExpand(s)
			if err != nil {
				return cfg, err
			}
		}
	}
	if cfg.Headers != nil || len(e.mod.HeaderEnv) > 0 || e.mod.Bearer != "" {
		headers := map[string]string{}
		for k, v := range cfg.Headers {
			headers[k], err = modExpand(v)
			if err != nil {
				return cfg, err
			}
		}
		for k, name := range e.mod.HeaderEnv {
			v, ok := os.LookupEnv(name)
			if !ok {
				return cfg, fmt.Errorf("set %s", name)
			}
			headers[k] = v
		}
		if e.mod.Bearer != "" {
			v, ok := os.LookupEnv(e.mod.Bearer)
			if !ok {
				return cfg, fmt.Errorf("set %s", e.mod.Bearer)
			}
			headers["Authorization"] = "Bearer " + v
		}
		cfg.Headers = headers
	}
	return cfg, cfg.validate()
}

func addModEntries(entries []entry) ([]entry, error) {
	bundles, modErr := mods.Enabled()
	priority := map[string]bool{}
	for _, e := range entries {
		if e.Source == "profile" {
			priority[e.Name] = true
		}
	}
	byName := map[string][]entry{}
	for _, b := range bundles {
		for name, raw := range b.MCP {
			m, err := mods.DecodeServer(raw)
			if err != nil {
				return nil, fmt.Errorf("mod %s MCP %s: %w", b.Name, name, err)
			}
			cfg := serverConfig{Command: m.Program, Args: m.Args, Env: m.Env, URL: m.URL, Headers: m.Headers}
			if m.Type != "stdio" {
				cfg.Env = nil
			}
			target := cfg.URL
			if cfg.Command != "" {
				target = strings.Join(append([]string{cfg.Command}, cfg.Args...), " ")
			}
			status := "configured"
			if m.Enabled != nil && !*m.Enabled {
				status = "disabled"
			}
			if !validName.MatchString(name) || cfg.validate() != nil {
				status = "invalid"
			}
			digest := b.Digest + ":" + name
			byName[name] = append(byName[name], entry{Server: Server{Name: name, Status: status, Source: "mod " + b.Name, Target: target, Digest: digest, Transport: m.Type}, Fingerprint: digest, Config: cfg, modDir: b.Root, mod: m})
		}
	}
	for i := range entries {
		e := &entries[i]
		if e.Source != "project" {
			continue
		}
		if priority[e.Name] {
			e.Status = "shadowed_by_profile"
		} else if matches := byName[e.Name]; len(matches) == 1 {
			e.Status = "shadowed_by_mod"
		}
	}
	for _, group := range byName {
		for _, e := range group {
			if priority[e.Name] {
				e.Status = "shadowed_by_profile"
			} else if len(group) > 1 {
				e.Status = "mod_name_conflict"
			}
			entries = append(entries, e)
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Source == "profile" || b.Source == "project" {
			return a.Source != b.Source
		}
		if b.Source == "profile" || a.Source == "project" {
			return false
		}
		return a.Source < b.Source
	})
	return entries, modErr
}
