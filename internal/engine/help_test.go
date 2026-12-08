package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"deltafx/internal/conversation"
	"deltafx/internal/help"
	"deltafx/internal/mcp"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestHelpFromGoAndNativeInReadOnly(t *testing.T) {
	c := openTestChat(t, testWorkspace(t), "", nil)
	if _, err := c.Configure(t.Context(), "mode", "read-only"); err != nil {
		t.Fatal(err)
	}
	want, err := help.Read("profiles")
	if err != nil || !strings.Contains(want, ".fx/agents/reviewer") {
		t.Fatal(want, err)
	}
	defs := builtins()
	known := make(map[string]bool)
	for _, def := range defs {
		known[def.Name] = true
	}
	call := conversation.Call{ID: "help-request", Name: "dfx_help", Arguments: json.RawMessage(`{"topic":"profiles"}`)}
	got, err := c.performTool(t.Context(), call, known, defs)
	if err != nil || got.text != want {
		t.Fatalf("Go help: %q, %v", got.text, err)
	}
	call.Arguments = json.RawMessage(`{}`)
	got, err = c.performTool(t.Context(), call, known, defs)
	live, _, _ := strings.Cut(got.text, "# What dfx can do")
	if err != nil || !strings.Contains(live, "Runtime: dfx Go agent loop") || !strings.Contains(live, "Permission mode: read-only") || !strings.Contains(live, "read_file") || strings.Contains(live, "write_file") || strings.Contains(live, "shell") {
		t.Fatal(got.text, err)
	}
	s, err := startNativeTools(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if !s.known["dfx_help"] {
		t.Fatal("dfx_help missing from native MCP")
	}
	s.plan = true
	c.native = &nativeRuntime{tools: s, reportedTools: []string{"Read", "Write", "Bash"}}
	defer func() { c.native = nil }()
	req := nativeToolRequest{call, t.Context(), make(chan *sdk.CallToolResult, 1)}
	if err := s.execute(t.Context(), req, nil); err != nil {
		t.Fatal(err)
	}
	result := <-req.result
	if result.IsError || len(result.Content) != 1 {
		t.Fatal(result)
	}
	text, ok := result.Content[0].(*sdk.TextContent)
	if !ok {
		t.Fatal(result.Content)
	}
	live, _, _ = strings.Cut(text.Text, "# What dfx can do")
	if !strings.Contains(live, "Claude tools reported for this session: Read\n") || !strings.Contains(live, "Claude plan mode: true") || strings.Contains(live, "subagent") || strings.Contains(live, "Write") || strings.Contains(live, "shell") {
		t.Fatal(live)
	}
}

func TestHelpListsOnlyRegisteredExternalToolsWithCallableNames(t *testing.T) {
	c := openTestChat(t, testWorkspace(t), "", nil)
	const good, bad = "mcp__docs__read_note", "mcp__docs__invalid"
	s := &nativeTools{known: map[string]bool{}, catalog: mcpToolbox{direct: map[string]mcp.Tool{good: {Server: "docs"}, bad: {Server: "docs"}}}}
	server := sdk.NewServer(&sdk.Implementation{Name: "dfx", Version: "1"}, nil)
	if err := s.register(server, conversation.Tool{Name: bad, InputSchema: json.RawMessage(`{"type":"array"}`)}); err == nil {
		t.Fatal("SDK accepted an invalid tool schema")
	}
	if err := s.register(server, conversation.Tool{Name: good, InputSchema: json.RawMessage(`{"type":"object"}`)}); err != nil {
		t.Fatal(err)
	}
	if len(s.tools) != 1 || s.known[bad] || !s.known[good] || len(s.catalog.direct) != 1 {
		t.Fatal("bridge catalog disagrees with registration", s.tools, s.known, s.catalog.direct)
	}
	for _, native := range []bool{false, true} {
		name := good
		if native {
			c.native = &nativeRuntime{tools: s}
			defer func() { c.native = nil }()
			name = "mcp__dfx__" + good
		}
		page, err := c.readHelp(json.RawMessage(`{}`), s.tools, &s.catalog)
		if err != nil || strings.Contains(page, bad) || !strings.Contains(page, "Registered external tools: "+name+"\n") {
			t.Fatal(page, err)
		}
	}
}

func TestHelpRespectsWorkerToolRestrictions(t *testing.T) {
	c := openTestChat(t, testWorkspace(t), "", nil)
	c.j.ParentID, c.j.AgentName = "missing-parent", "audit"
	c.j.WorkerProfile = &workerProfile{Name: "reviewer", Tools: []string{}}
	call := conversation.Call{Name: "dfx_help", Arguments: json.RawMessage(`{}`)}
	if _, err := c.performTool(t.Context(), call, map[string]bool{"dfx_help": true}, builtins()); err == nil {
		t.Fatal("worker without tools could read help")
	}
	c.j.WorkerProfile.Tools = []string{"dfx_help"}
	got, err := c.performTool(t.Context(), call, map[string]bool{"dfx_help": true}, builtins())
	live, _, _ := strings.Cut(got.text, "# What dfx can do")
	if err != nil || !strings.Contains(live, "worker audit (profile reviewer)") || !strings.Contains(live, "dfx tools: dfx_help\n") {
		t.Fatal(live, err)
	}
}
