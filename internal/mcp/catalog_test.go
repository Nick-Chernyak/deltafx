package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A legacy stdio server with 40 pages of nine tools, a changing catalog,
// and a deliberately cyclic cursor when the test requests it.
func TestCatalogPeer(t *testing.T) {
	trace := os.Getenv("DFX_CATALOG_TEST_TRACE")
	if trace == "" {
		return
	}
	log, err := os.Create(trace)
	if err != nil {
		os.Exit(1)
	}
	defer log.Close()
	in, out := bufio.NewScanner(os.Stdin), json.NewEncoder(os.Stdout)
	mode := "large"
	for in.Scan() {
		var msg struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Cursor, Name string
				Arguments    struct{ Mode string }
			}
		}
		if json.Unmarshal(in.Bytes(), &msg) != nil || msg.ID == nil {
			continue
		}
		var result any
		switch msg.Method {
		case "server/discover":
			_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "unknown method"}})
			continue
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": map[string]bool{"listChanged": true}}, "serverInfo": map[string]string{"name": "catalog", "version": "1"}}
		case "tools/list":
			fmt.Fprintln(log, "list", msg.Params.Cursor)
			if mode == "slow" {
				time.Sleep(15 * time.Millisecond)
			}
			page, _ := strconv.Atoi(msg.Params.Cursor)
			var names []string
			if page == 0 {
				names = append(names, "change")
			}
			if mode == "large" {
				for i := 0; i < 9; i++ {
					names = append(names, fmt.Sprintf("tool_%03d", page*9+i))
				}
			}
			var tools []any
			for _, name := range names {
				tools = append(tools, map[string]any{"name": name, "description": mode, "inputSchema": map[string]string{"type": "object"}})
			}
			list := map[string]any{"tools": tools}
			if mode == "large" && page < 39 {
				list["nextCursor"] = strconv.Itoa(page + 1)
			} else if mode == "cycle" {
				list["nextCursor"] = strconv.Itoa(page%2 + 1)
			}
			result = list
		case "tools/call":
			fmt.Fprintln(log, "call", msg.Params.Name)
			if msg.Params.Name == "change" {
				mode = msg.Params.Arguments.Mode
				_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/tools/list_changed"})
			}
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": msg.Params.Name}}}
		}
		_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
	}
	os.Exit(0)
}

func TestLazyCatalogPaginationAndRefresh(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	t.Cleanup(Close)
	work := t.TempDir()
	s, err := resolve(work)
	if err != nil {
		t.Fatal(err)
	}
	trace := filepath.Join(t.TempDir(), "catalog.log")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	err = mutate(s.path(false), func() (any, error) {
		return configFile{Servers: map[string]serverConfig{
			"catalog": {Command: exe, Args: []string{"-test.run=^TestCatalogPeer$"}, Env: map[string]string{"DFX_CATALOG_TEST_TRACE": trace}},
			"absent":  {Command: "dfx-nonexistent-optional-peer.exe"},
		}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if servers, err := ServersFor(ctx, work, nil); err != nil || !slices.Equal(servers, []string{"absent", "catalog"}) {
		t.Fatalf("servers = %v, %v", servers, err)
	}
	if _, err := os.Stat(trace); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("listing server names started the peer", err)
	}
	count := func(fragment string) int {
		t.Helper()
		b, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(b), fragment)
	}
	var approved, lastTool Tool
	for range 2 {
		tools, err := ToolsForServer(ctx, work, "catalog")
		if err != nil || len(tools) != 361 || tools[360].Name != "mcp__catalog__tool_359" {
			t.Fatalf("catalog had %d tools: %v", len(tools), err)
		}
		approved = tools[0]
		lastTool = tools[360]
	}
	last := "mcp__catalog__tool_359"
	if got, err := CallOnServer(ctx, work, "catalog", lastTool, json.RawMessage(`{}`)); err != nil || got.Text != "tool_359" {
		t.Fatal(got, err)
	}
	if n := count("list "); n != 40 {
		t.Fatalf("opening twice and calling fetched %d pages, want 40", n)
	}
	change := func(mode string) {
		t.Helper()
		ep := connection(s, "catalog")
		revision := ep.changes.Load()
		_, err := Call(ctx, work, "mcp__catalog__change", json.RawMessage(fmt.Sprintf(`{"mode":%q}`, mode)))
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for ep.changes.Load() == revision {
			if time.Now().After(deadline) {
				t.Fatal("missing tools/list_changed")
			}
			time.Sleep(time.Millisecond)
		}
	}
	change("small")
	other := connection(s, "absent")
	if err := other.lock(ctx); err != nil {
		t.Fatal(err)
	}
	callCtx, cancelCall := context.WithTimeout(ctx, time.Second)
	_, changed := CallOnServer(callCtx, work, "catalog", approved, json.RawMessage(`{}`))
	cancelCall()
	other.unlock()
	if changed == nil || !strings.Contains(changed.Error(), "definition changed") || count("call change") != 1 {
		t.Fatal("stale definition dispatched or unrelated server blocked call", changed)
	}
	if _, err := Call(ctx, work, last, json.RawMessage(`{}`)); err == nil || count("call tool_359") != 1 {
		t.Fatal("a removed tool was dispatched", err)
	}
	if tools, err := ToolsForServer(ctx, work, "catalog"); len(tools) != 1 || err != nil {
		t.Fatalf("refreshed catalog = %v, %v", tools, err)
	}
	change("slow")
	decls, err := s.entries()
	if err != nil {
		t.Fatal(err)
	}
	decl := decls[1]
	startup := uint32(1)
	decl.mod.Startup = &startup
	if catalog, err := listOnce(ctx, s, decl); err != nil || len(catalog.Tools) != 1 {
		t.Fatal("startup timeout applied to catalog pages", err)
	}
	change("cycle")
	if tools, err := ToolsForServer(ctx, work, "catalog"); err == nil || !strings.Contains(err.Error(), "repeated cursor") || tools != nil {
		t.Fatalf("cyclic catalog = %v, %v", tools, err)
	}
	if _, err := Call(ctx, work, "mcp__catalog__change", json.RawMessage(`{}`)); err == nil || count("call change") != 3 {
		t.Fatal("called a tool from a failed refresh", err)
	}
	// Another chat owns this server while it runs a call. Listing names
	// bypasses it and a catalog waiter can be canceled independently.
	ep := connection(s, "catalog")
	if err := ep.lock(ctx); err != nil {
		t.Fatal(err)
	}
	defer ep.unlock()
	waiting, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := ServersFor(waiting, work, nil); err != nil {
		t.Fatal("busy optional server delayed the menu", err)
	}
	if _, err := ToolsForServer(waiting, work, "catalog"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("catalog waiter ignored cancellation", err)
	}
}

func TestCancelWhileOpeningHTTPNotifications(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	work := t.TempDir()
	s, err := resolve(work)
	if err != nil {
		t.Fatal(err)
	}
	opening := make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			close(opening)
			<-r.Context().Done()
			return
		}
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		msg := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if req.Method == "initialize" {
			msg["result"] = map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": map[string]bool{"listChanged": true}}, "serverInfo": map[string]string{"name": "blocked", "version": "1"}}
		} else {
			msg["error"] = map[string]any{"code": -32601, "message": "unknown method"}
		}
		_ = json.NewEncoder(w).Encode(msg)
	}))
	defer peer.Close()
	defer Close()
	err = mutate(s.path(false), func() (any, error) {
		return configFile{Servers: map[string]serverConfig{"blocked": {URL: peer.URL}}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := ToolsForServer(ctx, work, "blocked")
		done <- err
	}()
	select {
	case <-opening:
	case err := <-done:
		t.Fatalf("connection ended before opening notifications: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("notification stream did not open")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("connection ignored cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("canceling discovery left a pending notification connection")
	}
}
