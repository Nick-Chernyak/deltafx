package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"deltafx/internal/mcp"
	"deltafx/internal/mods"
	"deltafx/internal/providers"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPMixedResultAndSchemaReachProviderAndJournal(t *testing.T) {
	dir := testWorkspace(t)
	const pixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jP0cAAAAASUVORK5CYII="
	png, err := base64.StdEncoding.DecodeString(pixel)
	if err != nil {
		t.Fatal(err)
	}
	peer := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	var called atomic.Int32
	handler := func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{
			Content:           []sdk.Content{&sdk.TextContent{Text: "done"}, &sdk.ImageContent{MIMEType: "image/png", Data: png}},
			StructuredContent: map[string]any{"invoice_id": "007", "sequence": int64(9007199254740993)}, IsError: called.Add(1) == 2,
		}, nil
	}
	large := strings.Repeat("x", 70000) + "schema-tail"
	peer.AddTool(&sdk.Tool{Name: "execute", InputSchema: map[string]any{"type": "object", "description": large}}, handler)
	peer.AddTool(&sdk.Tool{Name: "too_big", InputSchema: map[string]any{"type": "object", "description": strings.Repeat("x", 256<<10)}}, handler)
	server := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return peer }, nil))
	defer server.Close()
	defer mcp.Close()
	var output bytes.Buffer
	if code := mcp.Main([]string{"add", "--global", "--no-login", "ledger", server.URL}, dir, &output, &output); code != 0 {
		t.Fatal(output.String())
	}

	// Drive the chat from a real local provider endpoint. Every assertion below
	// inspects its HTTP body after permission review and journal projection.
	const name = "mcp__ledger__execute"
	var steps atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		type part struct {
			Type, Text string
			Source     struct {
				Data string
				MIME string `json:"media_type"`
			}
		}
		var req struct {
			Messages []struct {
				Content []struct {
					Type, Text string
					ID         string `json:"tool_use_id"`
					Error      bool   `json:"is_error"`
					Content    []part
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			t.Errorf("provider request: %v", err)
			w.WriteHeader(400)
			return
		}
		last := req.Messages[len(req.Messages)-1].Content
		w.Header().Set("Content-Type", "application/json")
		ask := func(id, tool string, args any) {
			_ = json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": id, "name": tool, "input": args}}})
		}
		switch step := steps.Add(1); step {
		case 1:
			ask("list", "toolbox", map[string]string{"open": "ledger"})
		case 2:
			if len(last) == 0 || len(last[0].Content) == 0 {
				t.Error("empty list result")
				w.WriteHeader(400)
				return
			}
			list := last[0].Content[0].Text
			if !strings.Contains(list, name) || strings.Contains(list, "too_big") || !strings.Contains(list, "left out") || !strings.Contains(list, "size or nesting") {
				t.Errorf("catalog: %s", list)
			}
			ask("schema", "toolbox", map[string]string{"open": name})
		case 3:
			if len(last) == 0 || len(last[0].Content) == 0 {
				t.Error("empty exact open")
				w.WriteHeader(400)
				return
			}
			match := regexp.MustCompile(`\[read_tool_result handle (T[0-9]+)\]`).FindStringSubmatch(last[0].Content[0].Text)
			if len(match) != 2 {
				t.Error("exact schema has no recall handle")
				w.WriteHeader(400)
				return
			}
			ask("tail", "read_tool_result", map[string]any{"handle": match[1], "start_byte": 69950, "byte_count": 1024})
		case 4:
			if len(last) == 0 || len(last[0].Content) == 0 || !strings.Contains(last[0].Content[0].Text, "schema-tail") {
				t.Error("missing large schema's last bytes")
			}
			ask("success", "toolbox", map[string]any{"run": name, "arguments": map[string]string{}})
		case 5, 6:
			if len(last) == 0 || len(last[0].Content) != 2 {
				t.Error("missing MCP text or pixels")
				w.WriteHeader(400)
				return
			}
			msg := last[0]
			if !strings.Contains(msg.Content[0].Text, `"sequence":9007199254740993`) {
				t.Errorf("integer rounded on wire: %s", msg.Content[0].Text)
			}
			var envelope struct {
				Content    []struct{ Type, Text, Delivery string }
				Structured struct {
					Invoice string `json:"invoice_id"`
				} `json:"structuredContent"`
				Error bool `json:"isError"`
			}
			if err := json.Unmarshal([]byte(msg.Content[0].Text), &envelope); err != nil || envelope.Structured.Invoice != "007" || len(envelope.Content) != 2 || envelope.Content[0].Text != "done" || envelope.Content[1].Delivery != "image content" || msg.Error != (step == 6) || envelope.Error != msg.Error || strings.Contains(msg.Content[0].Text, pixel) || msg.Content[1].Type != "image" || msg.Content[1].Source.MIME != "image/png" || msg.Content[1].Source.Data != pixel {
				t.Errorf("mixed tool result on step %d: %+v", step, msg)
			}
			if step == 5 {
				ask("failure", "toolbox", map[string]any{"run": name, "arguments": map[string]string{}})
				return
			}
			fmt.Fprint(w, `{"content":[{"type":"text","text":"finished"}]}`)
		default:
			t.Errorf("unexpected provider step %d", step)
			w.WriteHeader(400)
		}
	}))
	defer model.Close()
	modDir := t.TempDir()
	t.Setenv("DFX_MCP_RESULT_TEST_KEY", "fixture")
	manifest := fmt.Sprintf(`{"name":"local","version":"1.0.0","providers":{"model":{"protocol":"anthropic-messages","base_url":%q,"auth":{"type":"bearer","env":"DFX_MCP_RESULT_TEST_KEY"},"model_metadata":{"fixture":{}}}}}`, model.URL)
	if err := os.WriteFile(filepath.Join(modDir, "mod.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mods.Close)
	if _, err := mods.Run(t.Context(), dir, []string{"add", "--yes", modDir}, nil); err != nil {
		t.Fatal(err)
	}
	provider, err := providers.ModChoices()
	if err != nil || len(provider) != 1 {
		t.Fatal(provider, err)
	}
	var client *Client
	client, err = Open(t.Context(), provider[0].ID, dir, "", func(ev Event) {
		if ev.Kind == "permission" {
			if err := client.Answer(ev.RequestID, "allow"); err != nil {
				t.Error(err)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Configure(t.Context(), "mode", "ask"); err != nil {
		t.Fatal(err)
	}
	if err := client.Prompt(t.Context(), "run the invoice fixture", nil); err != nil {
		t.Fatal(err)
	}
	client.Close()
	j, err := readJournal(client.ID)
	if err != nil {
		t.Fatal(err)
	}
	var results int
	for _, msg := range j.Messages {
		switch msg.CallID {
		case "schema":
			if !strings.Contains(msg.SavedOutput, large) {
				t.Error("complete schema missing after reload")
			}
		case "success", "failure":
			results++
			if len(msg.Images) != 1 || msg.Images[0].Data != pixel || !strings.Contains(msg.Text, `"invoice_id":"007"`) || (msg.Outcome == "failed") != (msg.CallID == "failure") {
				t.Errorf("reloaded result: %+v", msg)
			}
		}
	}
	if results != 2 || steps.Load() != 6 || called.Load() != 2 {
		t.Fatalf("results %d, provider POSTs %d, MCP calls %d", results, steps.Load(), called.Load())
	}
	output.Reset()
	if code := mcp.Main([]string{"show", "ledger", "--json"}, dir, &output, &output); code != 0 {
		t.Fatal(output.String())
	}
	var show struct {
		Server mcp.Server
		Tools  []mcp.Tool
	}
	if err := json.Unmarshal(output.Bytes(), &show); err != nil || len(show.Tools) != 1 || !bytes.Contains(show.Tools[0].InputSchema, []byte(large)) || show.Server.ToolsLeftOut == nil || show.Server.ToolsLeftOut.Count != 1 {
		t.Fatalf("show failed to report the complete schema and refused definition (%v)", err)
	}
}
