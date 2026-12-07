package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type Tool struct {
	Name, Description string
	InputSchema       json.RawMessage
}
type endpoint struct {
	mu          sync.Mutex
	fingerprint string
	session     *sdk.ClientSession
	names       map[string]string
}

var connections = struct {
	sync.Mutex
	items map[string]*endpoint
}{items: map[string]*endpoint{}}

func connection(s scope, name string) *endpoint {
	key := s.profile + "\x00" + s.workspace + "\x00" + name
	connections.Lock()
	defer connections.Unlock()
	if e := connections.items[key]; e != nil {
		return e
	}
	e := &endpoint{}
	connections.items[key] = e
	return e
}
func (e *endpoint) close() {
	if e.session != nil {
		_ = e.session.Close()
		e.session = nil
	}
	e.names = nil
}
func Close() {
	Invalidate("")
}

// Invalidate closes connections after a profile or workspace config change.
// An empty workspace selects all connections in this process.
func Invalidate(workspace string) {
	prefix := ""
	if workspace != "" {
		s, err := resolve(workspace)
		if err != nil {
			return
		}
		prefix = s.profile + "\x00" + s.workspace + "\x00"
	}
	connections.Lock()
	var old []*endpoint
	for key, e := range connections.items {
		if strings.HasPrefix(key, prefix) {
			old = append(old, e)
			delete(connections.items, key)
		}
	}
	connections.Unlock()
	for _, e := range old {
		e.mu.Lock()
		e.close()
		e.mu.Unlock()
	}
}
func expand(src string) (string, error) {
	var missing string
	out := os.Expand(src, func(name string) string {
		v, ok := os.LookupEnv(name)
		if !ok {
			missing = name
		}
		return v
	})
	if missing != "" {
		return "", fmt.Errorf("set environment variable %s for this server", missing)
	}
	return out, nil
}

type headersTransport struct {
	headers  http.Header
	endpoint string
	sse      bool
	login    func(http.Header) error
}

func (t headersTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() != t.endpoint {
		if !t.sse {
			return http.DefaultTransport.RoundTrip(r)
		}
		base, err := url.Parse(t.endpoint)
		if err != nil || !strings.EqualFold(base.Scheme, r.URL.Scheme) || !strings.EqualFold(base.Host, r.URL.Host) || r.URL.User != nil {
			return nil, errors.New("MCP SSE endpoint changed origin")
		}
	}
	r = r.Clone(r.Context())
	for name, values := range t.headers {
		r.Header[name] = values
	}
	if t.login != nil {
		if err := t.login(r.Header); err != nil {
			return nil, err
		}
	}
	return http.DefaultTransport.RoundTrip(r)
}
func transport(s scope, e entry) (sdk.Transport, error) {
	cfg, err := e.modConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Command != "" {
		path := cfg.Command
		if !filepath.IsAbs(path) && strings.ContainsAny(path, `/\`) {
			path = filepath.Join(s.workspace, path)
		}
		cmd := exec.Command(path, cfg.Args...)
		cmd.Dir = s.workspace
		if e.modDir != "" {
			cmd.Dir = e.modDir
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		// MCP stdio transports inherit the OS/runtime environment. Pass
		// application credentials only when named in the server declaration.
		cmd.Env = []string{}
		for _, key := range []string{"APPDATA", "COMSPEC", "HOME", "HOMEDRIVE", "HOMEPATH", "LOCALAPPDATA", "PATH", "PATHEXT", "PROGRAMDATA", "PROGRAMFILES", "PROGRAMFILES(X86)", "SYSTEMDRIVE", "SYSTEMROOT", "TEMP", "TMP", "USERPROFILE", "WINDIR"} {
			if v, ok := os.LookupEnv(key); ok {
				cmd.Env = append(cmd.Env, key+"="+v)
			}
		}
		for k, raw := range cfg.Env {
			expandValue := expand
			if e.modDir != "" {
				expandValue = modExpand
			}
			v, err := expandValue(raw)
			if err != nil {
				return nil, err
			}
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		return &sdk.CommandTransport{Command: cmd, TerminateDuration: 500 * time.Millisecond}, nil
	}
	headers := http.Header{}
	for k, raw := range cfg.Headers {
		v := raw
		var err error
		if e.modDir == "" {
			v, err = expand(raw)
		}
		if err != nil {
			return nil, err
		}
		headers.Set(k, v)
	}
	client := &http.Client{Transport: headersTransport{headers: headers, endpoint: cfg.URL, sse: e.Transport == "sse", login: func(h http.Header) error { return authHeader(s, e, h) }}, Timeout: 45 * time.Second, CheckRedirect: func(r *http.Request, prev []*http.Request) error { return http.ErrUseLastResponse }}
	if e.modDir != "" {
		client.Timeout = 0
	} // The per-operation context owns mod timeouts.
	if e.Transport == "sse" {
		client.Timeout = 0
		return &sdk.SSEClientTransport{Endpoint: cfg.URL, HTTPClient: client}, nil
	}
	return &sdk.StreamableClientTransport{Endpoint: cfg.URL, HTTPClient: client, DisableStandaloneSSE: true, MaxRetries: -1}, nil
}
func (e *endpoint) connect(ctx context.Context, s scope, decl entry) error {
	if e.session != nil && e.fingerprint == decl.Fingerprint {
		return nil
	}
	e.close()
	t, err := transport(s, decl)
	if err != nil {
		return err
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "deltafx", Version: "0.7.2"}, nil)
	session, err := client.Connect(ctx, t, nil)
	if err != nil {
		return err
	}
	e.session = session
	e.fingerprint = decl.Fingerprint
	return nil
}
func toolName(server, tool string) string {
	name := "mcp__" + server + "__" + tool
	// Provider names have a 64-byte portable subset. A suffix keeps escaped
	// tools and names containing our delimiter from colliding.
	if len(name) <= 64 && validName.MatchString(tool) && !strings.Contains(server, "__") && !strings.Contains(tool, "__") {
		return name
	}
	h := sha256.Sum256([]byte(server + "\x00" + tool))
	prefix := "mcp__" + strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			return c
		}
		return '_'
	}, server+"__"+tool)
	return fmt.Sprintf("%s_%x", prefix[:min(47, len(prefix))], h[:8])
}
func discover(ctx context.Context, s scope, decl entry) ([]Tool, error) {
	defaultStartup := 10 * time.Second
	if decl.modDir != "" {
		defaultStartup = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, msTimeout(decl.mod.Startup, defaultStartup))
	defer cancel()
	restarts := 0
	if decl.modDir != "" && decl.Transport == "stdio" {
		restarts = 1
		if decl.mod.Restart != nil {
			restarts = int(*decl.mod.Restart)
		}
	}
	for i := 0; ; i++ {
		ts, err := listOnce(ctx, s, decl)
		if err == nil || i >= restarts || ctx.Err() != nil {
			return ts, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func listOnce(ctx context.Context, s scope, decl entry) ([]Tool, error) {
	if decl.Status != "configured" {
		return nil, fmt.Errorf("%s is %s", decl.Name, decl.Status)
	}
	e := modConnection(ctx, s, decl)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.connect(ctx, s, decl); err != nil {
		return nil, err
	}
	var tools []Tool
	names := map[string]string{}
	cursor := ""
	for i := 0; i < 32; i++ {
		page, err := e.session.ListTools(ctx, &sdk.ListToolsParams{Cursor: cursor})
		if err != nil {
			e.close()
			return nil, err
		}
		for _, t := range page.Tools {
			if t == nil || t.Name == "" {
				continue
			}
			name := toolName(decl.Name, t.Name)
			if _, dup := names[name]; dup {
				continue
			}
			schema, err := json.Marshal(t.InputSchema)
			if err != nil || len(schema) > 64<<10 {
				continue
			}
			if len(tools) >= 256 {
				return nil, errors.New("too many tools on MCP server")
			}
			tools = append(tools, Tool{name, t.Description, schema})
			names[name] = t.Name
		}
		if page.NextCursor == "" {
			e.names = names
			return tools, nil
		}
		cursor = page.NextCursor
	}
	return nil, errors.New("too many pages of MCP tools")
}

// Tools contacts only profile and explicitly approved project declarations.
// Returns available tools as well as a diagnostic if another server failed.
var ErrRequiredServer = errors.New("required MCP server is unavailable")

func Tools(ctx context.Context, workspace string) ([]Tool, error) {
	return ToolsFor(ctx, workspace, nil)
}

// ToolsFor contacts only the servers admitted by the selected agent profile.
func ToolsFor(ctx context.Context, workspace string, allows func(string) bool) ([]Tool, error) {
	s, err := resolve(workspace)
	if err != nil {
		return nil, err
	}
	entries, loadErr := s.entries()
	retireChangedMods(s, entries)
	var tools []Tool
	reports := []error{loadErr}
	for _, e := range entries {
		if allows != nil && !allows(e.Name) {
			continue
		}
		if e.Status != "configured" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return tools, err
		}
		ts, err := discover(ctx, s, e)
		if err != nil {
			if e.mod.Required {
				err = errors.Join(ErrRequiredServer, err)
			}
			reports = append(reports, fmt.Errorf("%s: %w", e.Name, err))
			continue
		}
		tools = append(tools, ts...)
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	return tools, errors.Join(reports...)
}

// Call must be reached through the harness's normal permission decision.
// Verify the approved configuration still matches the advertised endpoint.
func Call(ctx context.Context, workspace, name string, arguments json.RawMessage) (string, error) {
	var args map[string]any
	if err := json.Unmarshal(arguments, &args); err != nil || args == nil {
		return "", errors.New("MCP arguments must be a JSON object")
	}
	s, err := resolve(workspace)
	if err != nil {
		return "", err
	}
	entries, err := s.entries()
	if len(entries) == 0 && err != nil {
		return "", err
	}
	for _, decl := range entries {
		if decl.Status != "configured" {
			continue
		}
		e := modConnection(ctx, s, decl)
		e.mu.Lock()
		key, ok := e.names[name]
		if !ok || e.session == nil || e.fingerprint != decl.Fingerprint {
			e.mu.Unlock()
			continue
		}
		defer e.mu.Unlock()
		defaultTimeout := 45 * time.Second
		if decl.modDir != "" {
			defaultTimeout = 5 * time.Minute
		}
		turn, cancel := context.WithTimeout(ctx, msTimeout(decl.mod.Timeout, defaultTimeout))
		defer cancel()
		res, err := e.session.CallTool(turn, &sdk.CallToolParams{Name: key, Arguments: arguments})
		if err != nil {
			return "", err
		}
		var texts []string
		for _, content := range res.Content {
			if t, ok := content.(*sdk.TextContent); ok {
				texts = append(texts, t.Text)
			}
		}
		output := strings.Join(texts, "\n")
		if output == "" {
			value := any(res.Content)
			if res.StructuredContent != nil {
				value = res.StructuredContent
			}
			raw, err := json.Marshal(value)
			if err != nil {
				return "", err
			}
			output = string(raw)
		}
		if len(output) > outputLimit {
			output = output[:outputLimit] + "\n[truncated]"
		}
		if res.IsError {
			return "", fmt.Errorf("MCP tool reported an error: %s", output)
		}
		return output, nil
	}
	return "", errors.New("MCP tool configuration changed or is no longer approved; retry discovery")
}
