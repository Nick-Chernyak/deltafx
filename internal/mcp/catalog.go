package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Each schema has its own budget. A large catalog does not consume it.
const maxSchemaBytes = 256 << 10

const (
	schemaLimit = "a limit on size or nesting is passed"
	unusable    = "a definition can't be used"
)

type Omissions struct {
	Count  int    `json:"count"`
	Reason string `json:"reason"`
}

func (o Omissions) String() string {
	noun := "tools"
	if o.Count == 1 {
		noun = "tool"
	}
	return fmt.Sprintf("%d MCP %s left out: %s", o.Count, noun, o.Reason)
}

type Catalog struct {
	Tools       []Tool
	LeftOut     *Omissions
	fingerprint string
	revision    uint64
}

func (c *Catalog) omit(reason string) {
	if c.LeftOut == nil {
		c.LeftOut = &Omissions{Reason: reason}
	} else if c.LeftOut.Reason != reason {
		c.LeftOut.Reason = "more than one reason"
	}
	c.LeftOut.Count++
}

func listedSchema(value any, input bool) (json.RawMessage, string) {
	root, ok := value.(map[string]any)
	if !ok || (input && root["type"] != "object") {
		return nil, unusable
	}
	if dialect, ok := root["$schema"]; ok {
		s, _ := dialect.(string)
		switch strings.TrimRight(s, "#") {
		case "https://json-schema.org/draft/2020-12/schema", "http://json-schema.org/draft-07/schema":
		default:
			return nil, unusable
		}
	}
	remaining := 4096
	if !schemaFits(root, 0, &remaining) {
		return nil, schemaLimit
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(root); err != nil {
		return nil, unusable
	}
	raw := bytes.TrimSuffix(b.Bytes(), []byte{'\n'})
	if len(raw) > maxSchemaBytes {
		return nil, schemaLimit
	}
	return raw, ""
}

func schemaFits(value any, depth int, remaining *int) bool {
	if depth > 64 || *remaining == 0 {
		return false
	}
	*remaining--
	switch items := value.(type) {
	case []any:
		for _, child := range items {
			if !schemaFits(child, depth+1, remaining) {
				return false
			}
		}
	case map[string]any:
		for _, child := range items {
			if !schemaFits(child, depth+1, remaining) {
				return false
			}
		}
	}
	return true
}

func catalogInput(t *sdk.Tool) (json.RawMessage, string) {
	if t == nil || t.Name == "" || t.InputSchema == nil {
		return nil, "a name or schema is missing"
	}
	if len(t.Name) > 256 || len(t.Title) > 4096 || len(t.Description) > 64<<10 {
		return nil, unusable
	}
	input, reason := listedSchema(t.InputSchema, true)
	if reason == "" && t.OutputSchema != nil {
		_, reason = listedSchema(t.OutputSchema, false)
	}
	return input, reason
}
