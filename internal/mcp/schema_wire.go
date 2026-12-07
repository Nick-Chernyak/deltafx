package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The SDK preserves numbers in structuredContent but decodes Tool.InputSchema
// and OutputSchema into float64. Read just these fields before its tools/list
// middleware returns, so its normal cache also receives exact JSON numbers.
type pageSchemas struct {
	id   jsonrpc.ID
	rows []wireSchema
}

type wireSchema struct {
	Name         string `json:"name"`
	InputSchema  any    `json:"inputSchema"`
	OutputSchema any    `json:"outputSchema"`
}

type schemaKey struct{}

func exactSchemas(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		if method == "tools/call" {
			result, err := next(ctx, method, req)
			var protocol *jsonrpc.Error
			if errors.As(err, &protocol) && protocol.Code == sdk.CodeHeaderMismatch {
				// The SDK normally refreshes and retries after a header schema
				// change. This invocation was approved for the old definition.
				return nil, errors.New("MCP tool headers changed; review the tool again")
			}
			return result, err
		}
		if method != "tools/list" {
			return next(ctx, method, req)
		}
		schemas := new(pageSchemas)
		page, err := next(context.WithValue(ctx, schemaKey{}, schemas), method, req)
		if err != nil {
			return nil, err
		}
		tools := page.(*sdk.ListToolsResult).Tools
		if len(schemas.rows) != len(tools) {
			return nil, errors.New("MCP tools/list schema count does not match the response")
		}
		for i, t := range tools {
			if t == nil {
				continue
			}
			row := schemas.rows[i]
			if row.Name != t.Name {
				return nil, errors.New("MCP tools/list schema name does not match the response")
			}
			t.InputSchema, t.OutputSchema = row.InputSchema, row.OutputSchema
		}
		return page, nil
	}
}

func (s *pageSchemas) read(msg jsonrpc.Message) {
	response, ok := msg.(*jsonrpc.Response)
	if !ok || response.ID != s.id || response.Error != nil {
		return
	}
	var page struct {
		Tools []wireSchema `json:"tools"`
	}
	decoder := json.NewDecoder(bytes.NewReader(response.Result))
	decoder.UseNumber()
	if decoder.Decode(&page) == nil {
		s.rows = page.Tools
	}
}

// The legacy SSE and stdio transports already supply framed JSON-RPC
// messages. Only the single admitted request on this endpoint is observed.
type schemaTransport struct{ sdk.Transport }

func (t schemaTransport) Connect(ctx context.Context) (sdk.Connection, error) {
	c, err := t.Transport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &schemaConnection{Connection: c}, nil
}

type schemaConnection struct {
	sdk.Connection
	page atomic.Pointer[pageSchemas]
}

func (c *schemaConnection) Write(ctx context.Context, msg jsonrpc.Message) error {
	if page, ok := ctx.Value(schemaKey{}).(*pageSchemas); ok {
		if req, ok := msg.(*jsonrpc.Request); ok && req.Method == "tools/list" {
			page.id = req.ID
			c.page.Store(page)
		}
	}
	return c.Connection.Write(ctx, msg)
}

func (c *schemaConnection) Read(ctx context.Context) (jsonrpc.Message, error) {
	msg, err := c.Connection.Read(ctx)
	if page := c.page.Load(); page != nil {
		if response, ok := msg.(*jsonrpc.Response); ok && response.ID == page.id && c.page.CompareAndSwap(page, nil) {
			page.read(response)
		}
	}
	return msg, err
}

func (c *schemaConnection) DropResponse(id jsonrpc.ID) {
	if dropper, ok := c.Connection.(interface{ DropResponse(jsonrpc.ID) }); ok {
		dropper.DropResponse(id)
	}
}

// Streamable HTTP needs the SDK connection itself for protocol negotiation
// and notification handling. Inspect the response body of the listing POST
// while the SDK reads it. The original bytes and headers pass through intact.
func observeHTTPPage(req *http.Request, resp *http.Response) {
	page, ok := req.Context().Value(schemaKey{}).(*pageSchemas)
	if !ok || req.Method != http.MethodPost || req.GetBody == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return
	}
	body, err := req.GetBody()
	if err != nil {
		return
	}
	data, err := io.ReadAll(body)
	body.Close()
	if err != nil {
		return
	}
	msg, err := jsonrpc.DecodeMessage(data)
	request, ok := msg.(*jsonrpc.Request)
	if err != nil || !ok || request.Method != "tools/list" {
		return
	}
	page.id = request.ID
	kind, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	resp.Body = &schemaBody{ReadCloser: resp.Body, page: page, sse: strings.EqualFold(strings.TrimSpace(kind), "text/event-stream")}
}

type schemaBody struct {
	io.ReadCloser
	page       *pageSchemas
	sse        bool
	line, data bytes.Buffer
	event      string
}

func (b *schemaBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.page == nil {
		return n, err
	}
	if !b.sse {
		b.data.Write(p[:n])
		if err == io.EOF {
			b.message()
		}
		return n, err
	}
	part := p[:n]
	for len(part) > 0 && b.page != nil {
		end := bytes.IndexByte(part, '\n')
		if end < 0 {
			b.line.Write(part)
			break
		}
		b.line.Write(part[:end])
		b.field()
		part = part[end+1:]
	}
	if err == io.EOF && b.page != nil {
		b.field()
		b.message()
	}
	return n, err
}

func (b *schemaBody) field() {
	line := bytes.TrimRight(b.line.Bytes(), "\r")
	if len(line) == 0 {
		b.message()
	} else {
		key, value, _ := bytes.Cut(line, []byte{':'})
		value = bytes.TrimPrefix(value, []byte{' '})
		switch string(key) {
		case "event":
			b.event = string(value)
		case "data":
			b.data.Write(value)
			b.data.WriteByte('\n')
		}
	}
	b.line.Reset()
}

func (b *schemaBody) message() {
	if b.page != nil && b.data.Len() > 0 && (b.event == "" || b.event == "message") {
		msg, _ := jsonrpc.DecodeMessage(b.data.Bytes())
		if response, ok := msg.(*jsonrpc.Response); ok && response.ID == b.page.id {
			b.page.read(response)
			b.page = nil
		}
	}
	b.data.Reset()
	b.event = ""
}
