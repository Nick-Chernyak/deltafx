package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
)

func TestSplitPreservesExecutableAndArguments(t *testing.T) {
	got, err := Split(`add --project --env "SOME_KEY=two words" local -- "C:\MCP tools\server.exe" "" 'a | b' --help`)
	want := []string{"add", "--project", "--env", "SOME_KEY=two words", "local", "--", `C:\MCP tools\server.exe`, "", "a | b", "--help"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("split: %#v %v", got, err)
	}
	p, err := Plan(got)
	if err != nil || !p.Changes || p.Global || p.Interactive {
		t.Fatalf("plan: %+v %v", p, err)
	}
	if _, err := Split(`add name "url`); err == nil {
		t.Fatal("unclosed quote")
	}
	if _, err := Plan([]string{"call", "something"}); err == nil {
		t.Fatal("standalone tool call accepted")
	}
}

func TestCappedOutput(t *testing.T) {
	var out cappedOutput
	n, err := io.Copy(&out, strings.NewReader(strings.Repeat("x", outputLimit+42)))
	if err != nil || n != outputLimit+42 || !out.clipped || out.buffer.Len() != outputLimit {
		t.Fatal(n, out.buffer.Len(), out.clipped, err)
	}
}

func TestWindowsHTTPTokenStorageScope(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	s, err := resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := entry{Server: Server{Name: "test", Source: "project"}, Config: serverConfig{URL: "https://example.test/mcp"}}
	e.Fingerprint = fingerprint(e.Config)
	path := s.tokenFile(e)
	token := loginData{Token: oauth2.Token{AccessToken: "synthetic-marker-for-test", Expiry: time.Now().Add(time.Hour)}}
	err = mutate(path, func() (any, error) { return sealed(token) })
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte(token.Token.AccessToken)) {
		t.Fatalf("unencrypted token or read error %v", err)
	}
	h := http.Header{}
	if err := authHeader(s, e, h); err != nil || h.Get("Authorization") != "Bearer "+token.Token.AccessToken {
		t.Fatal("failed to restore saved login", err)
	}
	other, _ := resolve(t.TempDir())
	otherHeader := http.Header{}
	if err := authHeader(other, e, otherHeader); err != nil || otherHeader.Get("Authorization") != "" {
		t.Fatal("login crossed workspace boundary")
	}
	if err := deleteLogin(path); err != nil {
		t.Fatal(err)
	}
}

func TestNativePeer(t *testing.T) {
	if os.Getenv("NOOK_MCP_FIXTURE") != "1" {
		return
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var msg struct {
			ID     json.RawMessage
			Method string
			Params struct{ ProtocolVersion string }
		}
		if json.Unmarshal(in.Bytes(), &msg) != nil || msg.ID == nil {
			continue
		}
		var result any = map[string]any{}
		switch msg.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": msg.Params.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "nook-local-fixture", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "fixture_note", "description": "Read a fixed local test note", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}}}}
		case "tools/call":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "from local stdio"}}}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
	}
	os.Exit(0)
}

func TestStandaloneWindowsStdioTrustAndStreamableHTTP(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	defer Close()
	work := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		var out, diag bytes.Buffer
		if code := Main(args, work, &out, &diag); code != 0 {
			t.Fatalf("dfx mcp %s: %d %s %s", args[0], code, out.String(), diag.String())
		}
		return out.String()
	}
	list := func(name string) Server {
		t.Helper()
		servers, err := DecodeList(run("list", "--json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range servers {
			if s.Name == name {
				return s
			}
		}
		return Server{}
	}
	peer, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run("add", "--project", "--env", "NOOK_MCP_FIXTURE=1", "fixture", "--", peer, "-test.run=^TestNativePeer$")
	if s := list("fixture"); s.Source != "project" || s.Transport != "stdio" || s.Status != "waiting_for_approval" {
		t.Fatal(s)
	}
	if tools, err := Tools(context.Background(), work); err != nil || len(tools) != 0 {
		t.Fatal(tools, err)
	}
	run("approve", "fixture")
	if s := list("fixture"); s.Status == "waiting_for_approval" || s.Name == "" {
		t.Fatal(s)
	}
	if result := run("show", "fixture", "--json"); !strings.Contains(result, "fixture_note") {
		t.Fatalf("stdio tools: %s", result)
	}
	if got, err := Call(context.Background(), work, "mcp__fixture__fixture_note", json.RawMessage(`{}`)); err != nil || got.Text != "from local stdio" {
		t.Fatal(got, err)
	}
	peerHTTP := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	type Echo struct {
		Word string `json:"word"`
	}
	sdk.AddTool(peerHTTP, &sdk.Tool{Name: "echo"}, func(_ context.Context, _ *sdk.CallToolRequest, in Echo) (*sdk.CallToolResult, any, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: in.Word}}}, nil, nil
	})
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return peerHTTP }, nil)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			http.Error(w, "auth", 401)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(httpServer.Close) // The MCP client closes its notification stream first.
	t.Setenv("DFX_TEST_MCP_TOKEN", "test")
	run("add", "--global", "--header", "Authorization=Bearer ${DFX_TEST_MCP_TOKEN}", "--no-login", "httpfixture", httpServer.URL)
	if s := list("httpfixture"); s.Source != "profile" || s.Transport != "http" {
		t.Fatal(s)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("DFX_HOME"), "mcp.json")); err != nil {
		t.Fatal(err)
	}
	if tools, err := Tools(context.Background(), work); err != nil || len(tools) != 2 {
		t.Fatal(tools, err)
	}
	if got, err := Call(context.Background(), work, "mcp__httpfixture__echo", json.RawMessage(`{"word":"delta"}`)); err != nil || got.Text != "delta" {
		t.Fatal(got, err)
	}
	run("reject", "fixture")
	if s := list("fixture"); s.Status != "rejected" {
		t.Fatal(s)
	}
	if _, err := Call(context.Background(), work, "mcp__fixture__fixture_note", json.RawMessage(`{}`)); err == nil {
		t.Fatal("rejected server is callable")
	}
	run("approve", "fixture")
	configPath := filepath.Join(work, ".dfx", "mcp.json")
	b, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	b = bytes.Replace(b, []byte("NOOK_MCP_FIXTURE"), []byte("CHANGED_CONFIG"), 1)
	if err = os.WriteFile(configPath, b, 0600); err != nil {
		t.Fatal(err)
	}
	if s := list("fixture"); s.Status != "waiting_for_approval" {
		t.Fatal("approval survived config change", s)
	}
	if _, err := Call(context.Background(), work, "mcp__fixture__fixture_note", json.RawMessage(`{}`)); err == nil {
		t.Fatal("changed server is callable")
	}
	run("remove", "--project", "fixture")
	run("remove", "--global", "httpfixture")
	if s := list("fixture"); s.Name != "" {
		t.Fatal(s)
	}
}
