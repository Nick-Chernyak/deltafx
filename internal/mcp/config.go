package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/sys/windows"

	"deltafx/internal/profile"
)

type serverConfig struct {
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}
type configFile struct {
	Servers map[string]serverConfig `json:"mcpServers"`
}
type choice struct {
	Fingerprint string
	Approved    bool
}
type scope struct{ workspace, profile string }
type entry struct {
	Server
	Config      serverConfig
	Fingerprint string
}

func ProfileDir() (string, error) { return profile.Dir() }
func resolve(workspace string) (scope, error) {
	w, err := filepath.Abs(workspace)
	if err != nil {
		return scope{}, err
	}
	w, err = filepath.EvalSymlinks(w)
	if err != nil {
		return scope{}, err
	}
	p, err := ProfileDir()
	return scope{w, p}, err
}
func (s scope) path(project bool) string {
	if project {
		return filepath.Join(s.workspace, ".dfx", "mcp.json")
	}
	return filepath.Join(s.profile, "mcp.json")
}
func (s scope) trustPath() string           { return filepath.Join(s.profile, "mcp-trust.json") }
func (s scope) trustKey(name string) string { return strings.ToLower(s.workspace) + "\x00" + name }
func fingerprint(cfg serverConfig) string {
	b, _ := json.Marshal(cfg)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

var validName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,100}$`)

func (cfg serverConfig) validate() error {
	if (cfg.URL == "") == (cfg.Command == "") {
		return errors.New("specify either a command or a URL")
	}
	if cfg.URL != "" {
		u, err := url.ParseRequestURI(cfg.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return errors.New("invalid MCP URL")
		}
		host := u.Hostname()
		if u.Scheme != "https" && !(u.Scheme == "http" && (strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback())) {
			return errors.New("use HTTPS or a loopback HTTP address")
		}
		if len(cfg.Env) > 0 || len(cfg.Args) > 0 {
			return errors.New("env and args apply to stdio servers")
		}
	}
	if cfg.Command != "" && len(cfg.Headers) > 0 {
		return errors.New("headers apply to HTTP servers")
	}
	for k, v := range cfg.Headers {
		if k == "" || strings.ContainsAny(k+v, "\r\n\x00") {
			return errors.New("invalid MCP HTTP header")
		}
	}
	for k, v := range cfg.Env {
		if k == "" || strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) {
			return errors.New("invalid MCP environment variable")
		}
	}
	return nil
}
func readJSON(path string, v any) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, (2<<20)+1))
	if err != nil {
		return err
	}
	if len(b) > 2<<20 {
		return fmt.Errorf("%s exceeds 2 MiB", filepath.Base(path))
	}
	if err = json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return nil
}
func readConfig(path string) (configFile, error) {
	cfg := configFile{Servers: map[string]serverConfig{}}
	err := readJSON(path, &cfg)
	if cfg.Servers == nil {
		cfg.Servers = map[string]serverConfig{}
	}
	return cfg, err
}
func mutate(path string, fn func() (any, error)) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	l, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer l.Close()
	if err = windows.LockFileEx(windows.Handle(l.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{}); err != nil {
		return err
	}
	v, err := fn()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".mcp-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(b, '\n')); err == nil {
		err = f.Sync()
	}
	closed := f.Close()
	if err != nil {
		return err
	}
	if closed != nil {
		return closed
	}
	return profile.Replace(f.Name(), path)
}
func (s scope) entries() ([]entry, error) {
	trust := map[string]choice{}
	if err := readJSON(s.trustPath(), &trust); err != nil {
		return nil, err
	}
	var result []entry
	for _, project := range []bool{false, true} {
		file, err := readConfig(s.path(project))
		if err != nil {
			return nil, err
		}
		for name, cfg := range file.Servers {
			status, source, transport := "configured", "profile", "stdio"
			hash := fingerprint(cfg)
			if project {
				source = "project"
				value := trust[s.trustKey(name)]
				switch {
				case value.Fingerprint != hash:
					status = "waiting_for_approval"
				case !value.Approved:
					status = "rejected"
				}
			}
			if cfg.URL != "" {
				transport = "http"
			}
			if !validName.MatchString(name) || cfg.validate() != nil {
				status = "invalid"
			}
			target := cfg.URL
			if cfg.Command != "" {
				target = strings.Join(append([]string{cfg.Command}, cfg.Args...), " ")
			}
			result = append(result, entry{Server: Server{Name: name, Source: source, Transport: transport, Status: status, Target: target, Digest: hash}, Config: cfg, Fingerprint: hash})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Name == result[j].Name {
			return result[i].Source == "profile" && result[j].Source == "project"
		}
		return result[i].Name < result[j].Name
	})
	for i := 1; i < len(result); i++ {
		if result[i].Name == result[i-1].Name {
			result[i].Status = "shadowed_by_profile"
		}
	}
	return result, nil
}
func (s scope) approve(name, digest string, allow bool) error {
	entries, err := s.entries()
	if err != nil {
		return err
	}
	picks := map[string]choice{}
	for _, e := range entries {
		if e.Source != "project" || name != "--all" && e.Name != name {
			continue
		}
		if digest != "" && digest != e.Fingerprint {
			return errors.New("server declaration changed; inspect it again")
		}
		if name == "--all" && e.Status == "rejected" {
			continue
		}
		picks[s.trustKey(e.Name)] = choice{e.Fingerprint, allow}
	}
	if len(picks) == 0 {
		return errors.New("no matching project server")
	}
	path := s.trustPath()
	return mutate(path, func() (any, error) {
		trust := map[string]choice{}
		if err := readJSON(path, &trust); err != nil {
			return nil, err
		}
		if trust == nil {
			trust = map[string]choice{}
		}
		for k, v := range picks {
			trust[k] = v
		}
		return trust, nil
	})
}
