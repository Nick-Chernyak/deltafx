package engine

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"deltafx/internal/conversation"
	"deltafx/internal/mcp"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Each bridge is bound to the owning chat. Only the turn goroutine accesses
// Client and the journal. HTTP handlers hand it requests and wait for a result.
type nativeTools struct {
	client  *Client
	names   []string
	tools   []conversation.Tool
	known   map[string]bool
	catalog mcpToolbox
	plan    bool

	url, token string
	calls      chan nativeToolRequest
	done       <-chan struct{}
	cancel     context.CancelFunc
	server     *http.Server
}

type nativeToolRequest struct {
	call   conversation.Call
	ctx    context.Context
	result chan *sdk.CallToolResult
}

func (s *nativeTools) permitsPlanCall(name string) bool {
	return !s.plan || name == "read_tool_result" || name == "ask_user_question" || name == "show_document" || name == "dfx_help"
}

func startNativeTools(ctx context.Context, c *Client) (*nativeTools, error) {
	s := &nativeTools{client: c, known: make(map[string]bool), calls: make(chan nativeToolRequest), token: rand.Text()}
	var candidates []conversation.Tool
	readOnly := c.workerAccess() == "read-only"
	for _, def := range append(builtins(), subagentTool(), recallTool(), installSkillTool()) {
		switch def.Name {
		case "shell", "monitor", "subagent", "ask_user_question", "read_tool_result", "install_skill", "show_document", "dfx_help":
			if c.allowsWorkerTool(def.Name) && (!readOnly || !needsReview(def.Name)) {
				candidates = append(candidates, def)
			}
		}
	}
	if !readOnly {
		external, err := mcp.ToolsFor(ctx, c.j.Workspace, c.j.WorkerProfile.allowsServer)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, mcp.ErrRequiredServer) {
			return nil, err
		}
		if err != nil {
			c.emit(Event{Kind: "notice", Text: "MCP: " + err.Error()})
		}
		s.catalog.direct = make(map[string]mcp.Tool)
		for _, t := range external {
			if c.j.WorkerProfile.allowsMCP(t.Server, t.Name) && c.allowsWorkerTool(t.Name) {
				if _, exists := s.catalog.direct[t.Name]; exists {
					return nil, fmt.Errorf("duplicate MCP tool name %q", t.Name)
				}
				s.catalog.direct[t.Name] = t
				candidates = append(candidates, mcpDefinition(t))
			}
		}
	}
	peer := sdk.NewServer(&sdk.Implementation{Name: "dfx", Version: "1"}, nil)
	for _, def := range candidates {
		if err := s.register(peer, def); err != nil {
			c.emit(Event{Kind: "notice", Text: err.Error()})
		}
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s.url = "http://" + ln.Addr().String() + "/mcp"
	serveCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.done = serveCtx.Done()
	mcpHandler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return peer }, &sdk.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, PropagateRequestCancellation: true, MaxRequestBodyBytes: 32 << 20,
	})
	protected := http.NewCrossOriginProtection().Handler(mcpHandler)
	s.server = &http.Server{
		BaseContext:       func(net.Listener) context.Context { return serveCtx },
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/mcp" {
				http.NotFound(w, r)
				return
			}
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.token)) != 1 {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			protected.ServeHTTP(w, r)
		}),
	}
	go func() {
		stop := context.AfterFunc(serveCtx, func() { _ = s.server.Close() })
		defer stop()
		_ = s.server.Serve(ln)
	}()
	return s, nil
}

func (s *nativeTools) register(peer *sdk.Server, def conversation.Tool) error {
	tool := &sdk.Tool{Name: def.Name, Description: def.Description, InputSchema: def.InputSchema}
	if _, external := s.catalog.direct[def.Name]; external {
		// Native registration forwards raw arguments to preserve exact JSON numbers and schema.
		if err := registerNativeExternal(peer, tool, s.handle); err != nil {
			delete(s.catalog.direct, def.Name)
			return err
		}
	} else {
		sdk.AddTool(peer, tool, func(ctx context.Context, req *sdk.CallToolRequest, _ json.RawMessage) (*sdk.CallToolResult, any, error) {
			result, err := s.handle(ctx, req)
			return result, nil, err
		})
	}
	s.tools = append(s.tools, def)
	s.names = append(s.names, def.Name)
	s.known[def.Name] = true
	return nil
}

// AddTool panics on unsupported header annotations. Third-party schemas are
// runtime data; one malformed tool must not bring down the active chat.
func registerNativeExternal(peer *sdk.Server, tool *sdk.Tool, handler sdk.ToolHandler) (err error) {
	defer func() {
		if cause := recover(); cause != nil {
			err = fmt.Errorf("MCP tool %q skipped: %v", tool.Name, cause)
		}
	}()
	peer.AddTool(tool, handler)
	return nil
}

func (s *nativeTools) close() {
	s.cancel()
	_ = s.server.Close()
}

func (s *nativeTools) handle(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
	id, _ := req.Params.Meta["claudecode/toolUseId"].(string)
	if len(id) == 0 || len(id) > 256 || strings.IndexFunc(id, func(r rune) bool { return r <= ' ' || r > '~' }) >= 0 {
		return nativeToolError("Claude Code omitted a valid tool-use ID. No action was taken."), nil
	}
	args := req.Params.Arguments
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	call := nativeToolRequest{call: conversation.Call{ID: id, Name: req.Params.Name, Arguments: args}, ctx: ctx, result: make(chan *sdk.CallToolResult, 1)}
	select {
	case s.calls <- call:
	case <-s.done:
		return nil, context.Canceled
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case r := <-call.result:
		return r, nil
	case <-s.done:
		return nil, context.Canceled
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func nativeToolError(text string) *sdk.CallToolResult {
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}
