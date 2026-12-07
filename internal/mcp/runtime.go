package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type Tool struct {
	Name, Description string
	InputSchema       json.RawMessage
	fingerprint       string
}
type endpoint struct {
	gate        chan struct{}
	fingerprint string
	modDigest   atomic.Pointer[string]
	session     *sdk.ClientSession
	done        chan struct{}
	changes     atomic.Uint64
	listedAt    uint64
	tools       []Tool
	names       map[string]string
}

func (e *endpoint) lock(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case e.gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *endpoint) unlock() { <-e.gate }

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
	e := &endpoint{gate: make(chan struct{}, 1)}
	connections.items[key] = e
	return e
}
func (e *endpoint) close() {
	if e.session != nil {
		_ = e.session.Close()
		e.session = nil
	}
	e.names = nil
	e.tools = nil
	e.modDigest.Store(nil)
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
		_ = e.lock(context.Background())
		e.close()
		e.unlock()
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
	startup  *atomic.Pointer[context.Context]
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
	// The SDK detaches its long-lived GET from Connect's context. Opening
	// the stream must still honor cancellation until its headers arrive.
	if r.Method == http.MethodGet && t.startup != nil {
		if setup := t.startup.Load(); setup != nil {
			ctx, cancel := context.WithCancel(r.Context())
			stop := context.AfterFunc(*setup, cancel)
			resp, err := http.DefaultTransport.RoundTrip(r.WithContext(ctx))
			stop()
			if err != nil {
				cancel()
			} else {
				resp.Body = &streamBody{ReadCloser: resp.Body, cancel: cancel}
			}
			return resp, err
		}
	}
	return http.DefaultTransport.RoundTrip(r)
}

type streamBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *streamBody) Close() error {
	b.cancel()
	return b.ReadCloser.Close()
}

func transport(s scope, e entry, startup *atomic.Pointer[context.Context]) (sdk.Transport, error) {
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
	// Discovery and calls have their own deadlines. A notification stream
	// lasts for the session, including while the chat is idle.
	client := &http.Client{Transport: headersTransport{headers: headers, endpoint: cfg.URL, sse: e.Transport == "sse", login: func(h http.Header) error { return authHeader(s, e, h) }, startup: startup}, CheckRedirect: func(r *http.Request, prev []*http.Request) error { return http.ErrUseLastResponse }}
	if e.Transport == "sse" {
		return &sdk.SSEClientTransport{Endpoint: cfg.URL, HTTPClient: client}, nil
	}
	return &sdk.StreamableClientTransport{Endpoint: cfg.URL, HTTPClient: client, MaxRetries: -1}, nil
}
func (e *endpoint) connect(ctx context.Context, s scope, decl entry) error {
	if e.session != nil && e.fingerprint == decl.Fingerprint {
		select {
		case <-e.done:
		default:
			return nil
		}
	}
	e.close()
	var startup atomic.Pointer[context.Context]
	startup.Store(&ctx)
	defer startup.Store(nil)
	t, err := transport(s, decl, &startup)
	if err != nil {
		return err
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "deltafx", Version: "0.7.6"}, &sdk.ClientOptions{
		ToolListChangedHandler: func(context.Context, *sdk.ToolListChangedRequest) { e.changes.Add(1) },
	})
	// SDK v1.7 opens subscriptions/listen inside Connect. Its response may
	// remain pending for the session's lifetime, while tools/list and
	// tools/call must already be usable. Close cancels the listen context.
	client.AddSendingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			if method == "subscriptions/listen" {
				go func() { _, _ = next(ctx, method, req) }()
				return &sdk.SubscriptionsListenResult{}, nil
			}
			return next(ctx, method, req)
		}
	})
	session, err := client.Connect(ctx, t, nil)
	if err != nil {
		return err
	}
	e.session = session
	done := make(chan struct{})
	e.done = done
	go func() {
		_ = session.Wait()
		close(done)
	}()
	e.fingerprint = decl.Fingerprint
	if decl.modDir != "" {
		e.modDigest.Store(&decl.Fingerprint)
	}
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
	if err := e.lock(ctx); err != nil {
		return nil, err
	}
	defer e.unlock()
	defaultStartup := 10 * time.Second
	if decl.modDir != "" {
		defaultStartup = 30 * time.Second
	}
	startup, cancel := context.WithTimeout(ctx, msTimeout(decl.mod.Startup, defaultStartup))
	err := e.connect(startup, s, decl)
	cancel()
	if err != nil {
		return nil, err
	}
	return e.list(ctx, decl)
}

func (decl entry) operationTimeout() time.Duration {
	timeout := 45 * time.Second
	if decl.modDir != "" {
		timeout = 5 * time.Minute
	}
	return msTimeout(decl.mod.Timeout, timeout)
}

func (e *endpoint) list(ctx context.Context, decl entry) ([]Tool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	revision := e.changes.Load()
	// The modern protocol has per-page TTLs, including zero. Let the SDK
	// enforce them. Legacy catalogs stay fresh until a change notification.
	if e.names != nil && e.listedAt == revision && e.session.InitializeResult().ProtocolVersion < "2026-07-28" {
		return e.tools, nil
	}
	e.names, e.tools = nil, nil
	var tools []Tool
	names := map[string]string{}
	seenCursors := map[string]bool{}
	cursor := ""
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pageCtx, cancel := context.WithTimeout(ctx, decl.operationTimeout())
		page, err := e.session.ListTools(pageCtx, &sdk.ListToolsParams{Cursor: cursor})
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				e.close()
			}
			return nil, err
		}
		for _, t := range page.Tools {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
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
			tools = append(tools, Tool{Name: name, Description: t.Description, InputSchema: schema, fingerprint: decl.Fingerprint})
			names[name] = t.Name
		}
		if page.NextCursor == "" {
			sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
			e.names, e.tools, e.listedAt = names, tools, revision
			return tools, nil
		}
		cursor = page.NextCursor
		if seenCursors[cursor] {
			return nil, errors.New("MCP tools/list returned a repeated cursor")
		}
		seenCursors[cursor] = true
	}
}

var ErrRequiredServer = errors.New("required MCP server is unavailable")

func configuredServers(ctx context.Context, workspace string, allows func(string) bool) (scope, []entry, error) {
	if err := ctx.Err(); err != nil {
		return scope{}, nil, err
	}
	s, err := resolve(workspace)
	if err != nil {
		return scope{}, nil, err
	}
	entries, err := s.entries()
	if err := retireChangedMods(ctx, s, entries); err != nil {
		return s, nil, err
	}
	configured := entries[:0]
	for _, decl := range entries {
		if decl.Status == "configured" && (allows == nil || allows(decl.Name)) {
			configured = append(configured, decl)
		}
	}
	return s, configured, err
}

// ServersFor lists the names available to this agent without starting optional
// servers. Mods marked required must still be ready before a turn starts.
func ServersFor(ctx context.Context, workspace string, allows func(string) bool) ([]string, error) {
	s, entries, loadErr := configuredServers(ctx, workspace, allows)
	var names []string
	reports := []error{loadErr}
	for _, decl := range entries {
		if err := ctx.Err(); err != nil {
			return names, err
		}
		if decl.mod.Required {
			if _, err := discover(ctx, s, decl); err != nil {
				reports = append(reports, fmt.Errorf("%s: %w", decl.Name, errors.Join(ErrRequiredServer, err)))
				continue
			}
		}
		names = append(names, decl.Name)
	}
	return names, errors.Join(reports...)
}

// ToolsForServer returns the selected configured server's complete catalog.
// Callers must treat the returned tool definitions as read-only.
func ToolsForServer(ctx context.Context, workspace, server string) ([]Tool, error) {
	s, entries, loadErr := configuredServers(ctx, workspace, func(name string) bool { return name == server })
	if len(entries) == 0 {
		return nil, errors.Join(loadErr, fmt.Errorf("MCP server %q is unavailable", server))
	}
	return discover(ctx, s, entries[0])
}

func Tools(ctx context.Context, workspace string) ([]Tool, error) {
	return ToolsFor(ctx, workspace, nil)
}

// ToolsFor contacts only the servers admitted by the selected agent profile.
func ToolsFor(ctx context.Context, workspace string, allows func(string) bool) ([]Tool, error) {
	s, entries, loadErr := configuredServers(ctx, workspace, allows)
	var tools []Tool
	reports := []error{loadErr}
	for _, e := range entries {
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
	return call(ctx, workspace, "", name, nil, arguments)
}

// CallOnServer executes the exact definition admitted by the caller.
func CallOnServer(ctx context.Context, workspace, server string, approved Tool, arguments json.RawMessage) (string, error) {
	if server == "" || approved.fingerprint == "" {
		return "", errors.New("MCP tool must be discovered and approved before calling")
	}
	return call(ctx, workspace, server, approved.Name, &approved, arguments)
}

func call(ctx context.Context, workspace, server, name string, approved *Tool, arguments json.RawMessage) (string, error) {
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
		if decl.Status != "configured" || (server != "" && server != decl.Name) {
			continue
		}
		if approved != nil && approved.fingerprint != decl.Fingerprint {
			return "", errors.New("MCP server configuration changed; review the tool again")
		}
		e := modConnection(ctx, s, decl)
		if err := e.lock(ctx); err != nil {
			return "", err
		}
		_, ok := e.names[name]
		if !ok || e.session == nil || e.fingerprint != decl.Fingerprint {
			e.unlock()
			continue
		}
		defer e.unlock()
		catalog, err := e.list(ctx, decl)
		if err != nil {
			return "", err
		}
		key, ok := e.names[name]
		if !ok || e.listedAt != e.changes.Load() {
			return "", errors.New("MCP tool catalog changed; retry discovery")
		}
		if approved != nil {
			i := sort.Search(len(catalog), func(i int) bool { return catalog[i].Name >= name })
			if i == len(catalog) || catalog[i].Name != name || catalog[i].Description != approved.Description || !bytes.Equal(catalog[i].InputSchema, approved.InputSchema) {
				return "", errors.New("MCP tool definition changed; review the tool again")
			}
		}
		turn, cancel := context.WithTimeout(ctx, decl.operationTimeout())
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
