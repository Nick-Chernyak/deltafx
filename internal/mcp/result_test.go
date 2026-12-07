package mcp

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCatalogSchemaBoundaries(t *testing.T) {
	schema := map[string]any{"type": "object", "description": ""}
	prefix, reason := listedSchema(schema, true)
	if reason != "" {
		t.Fatal(reason)
	}
	// HTML-sensitive characters are ordinary UTF-8 bytes in the MCP schema.
	schema["description"] = strings.Repeat("<", maxSchemaBytes-len(prefix))
	tool := &sdk.Tool{Name: "edge", InputSchema: schema, OutputSchema: schema}
	if b, reason := catalogInput(tool); len(b) != maxSchemaBytes || reason != "" {
		t.Fatal(len(b), reason)
	}
	schema["description"] = schema["description"].(string) + "x"
	if _, reason := catalogInput(tool); reason != schemaLimit {
		t.Fatal("oversized input", reason)
	}
	tool.InputSchema = map[string]any{"type": "object"}
	if _, reason := catalogInput(tool); reason != schemaLimit {
		t.Fatal("oversized output", reason)
	}
	wide := make([]any, 4093)
	tool.OutputSchema = map[string]any{"type": "object", "enum": wide}
	if _, reason := catalogInput(tool); reason != "" {
		t.Fatal("4096 schema nodes", reason)
	}
	tool.OutputSchema.(map[string]any)["enum"] = append(wide, nil)
	if _, reason := catalogInput(tool); reason != schemaLimit {
		t.Fatal("4097 schema nodes", reason)
	}
	tool.OutputSchema = map[string]any{"$schema": "ex:unsupported"}
	if _, reason := catalogInput(tool); reason != unusable {
		t.Fatal(reason)
	}
	var catalog Catalog
	catalog.omit(schemaLimit)
	catalog.omit(unusable)
	if catalog.LeftOut.Count != 2 || catalog.LeftOut.Reason != "more than one reason" {
		t.Fatal(catalog.LeftOut)
	}
}

func TestMCPStructuredCopiesAndResourceMedia(t *testing.T) {
	const pixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jP0cAAAAASUVORK5CYII="
	b, err := base64.StdEncoding.DecodeString(pixel)
	if err != nil {
		t.Fatal(err)
	}
	call := &sdk.CallToolResult{
		StructuredContent: map[string]any{"result": "hello"},
		Content: []sdk.Content{
			&sdk.TextContent{Text: `{"result": "hello"}`},
			&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "test://chart", MIMEType: "image/png", Blob: b}},
			&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "test://binary", MIMEType: "application/octet-stream", Blob: []byte("private-binary")}},
			&sdk.TextContent{Text: "distinct text"},
		},
	}
	for _, failure := range []bool{false, true} {
		call.IsError = failure
		got, err := projectResult(call)
		if errors.Is(err, ErrToolFailure) != failure || len(got.Images) != 1 || got.Images[0].Data != pixel || strings.Contains(got.Text, pixel) || strings.Contains(got.Text, `"blob"`) || !strings.Contains(got.Text, "distinct text") || !strings.Contains(got.Text, "binary resource content was not sent") || strings.Contains(got.Text, `{\"result\": \"hello\"}`) != failure {
			t.Fatalf("failure=%t result=%+v err=%v", failure, got, err)
		}
	}
}
