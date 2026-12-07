package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/mods"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const exactInteger = "9007199254740993"

func numberServer() *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "numbers", Version: "1"}, nil)
	s.AddTool(&sdk.Tool{Name: "read", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "integer", "const": json.Number(exactInteger)}}}}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{StructuredContent: map[string]any{"id": json.Number(exactInteger)}, Content: []sdk.Content{&sdk.TextContent{Text: "separate text"}}}, nil
	})
	return s
}

func TestNumberStdioPeer(t *testing.T) {
	if os.Getenv("DFX_NUMBER_PEER") != "1" {
		return
	}
	if err := numberServer().Run(context.Background(), &sdk.StdioTransport{}); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestMCPExactNumbersAcrossTransports(t *testing.T) {
	t.Setenv("DFX_HOME", t.TempDir())
	work, source := t.TempDir(), t.TempDir()
	s := numberServer()
	get := func(*http.Request) *sdk.Server { return s }
	httpPeer := httptest.NewServer(sdk.NewStreamableHTTPHandler(get, nil))
	defer httpPeer.Close()
	ssePeer := httptest.NewServer(sdk.NewSSEHandler(get, nil))
	defer ssePeer.Close()
	defer Close()
	defer mods.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exeJSON, _ := json.Marshal(exe)
	manifest := fmt.Sprintf(`{"name":"numbers","version":"1.0.0","mcp":{"stdio":{"command":[%s,"-test.run=^TestNumberStdioPeer$"],"env":{"DFX_NUMBER_PEER":"1"}},"sse":{"type":"sse","url":%q},"http":{"type":"http","url":%q}}}`, exeJSON, ssePeer.URL, httpPeer.URL)
	if err := os.WriteFile(filepath.Join(source, "mod.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := mods.Run(t.Context(), work, []string{"add", "--yes", source}, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"stdio", "sse", "http"} {
		t.Run(name, func(t *testing.T) {
			ts, err := ToolsForServer(t.Context(), work, name)
			if err != nil || len(ts) != 1 {
				t.Fatal(ts, err)
			}
			got, err := CallOnServer(t.Context(), work, name, ts[0], json.RawMessage(`{}`))
			if err != nil || !strings.Contains(got.Text, `"id":`+exactInteger) {
				t.Fatalf("structured content: %s (%v)", got.Text, err)
			}
			if !bytes.Contains(ts[0].InputSchema, []byte(`"const":`+exactInteger)) {
				t.Errorf("rounded schema: %s", ts[0].InputSchema)
			}
		})
	}
}
