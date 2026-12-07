package engine

import (
	"context"
	"strings"
	"testing"

	"deltafx/internal/conversation"
)

func TestWebSearchApprovalAndReadOnly(t *testing.T) {
	workspace := testWorkspace(t)
	var c *Client
	requests := 0
	c = openTestChat(t, workspace, "", func(ev Event) {
		if ev.Kind != "permission" {
			return
		}
		requests++
		if !strings.Contains(ev.Text, "public test query") {
			t.Fatal("approval omitted query", ev.Text)
		}
		if err := c.Answer(ev.RequestID, "deny"); err != nil {
			t.Fatal(err)
		}
	})
	tools := builtins()
	known := map[string]bool{}
	for _, tool := range tools {
		known[tool.Name] = true
	}
	if !known["web_search"] {
		t.Fatal("web_search missing from advertised tools")
	}
	// Both paths must show the exact operation that would be sent to the provider.
	calls := []conversation.Call{
		{ID: "direct", Name: "web_search", Arguments: []byte(`{"query":"public test query"}`)},
		{ID: "indirect", Name: "toolbox", Arguments: []byte(`{"run":"web_search","arguments":{"query":"public test query"}}`)},
	}
	for _, call := range calls {
		if _, err := c.performTool(context.Background(), call, known, tools); err == nil || !strings.Contains(err.Error(), "denied") {
			t.Fatal(err)
		}
	}
	c.j.Mode = "read-only"
	for _, call := range calls {
		if _, err := c.performTool(context.Background(), call, known, tools); err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Fatal(err)
		}
	}
	if requests != 2 {
		t.Fatalf("got %d approval requests", requests)
	}
}
