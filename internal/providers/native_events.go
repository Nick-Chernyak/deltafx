package providers

import (
	"encoding/json"
	"strings"

	"deltafx/internal/conversation"
)

type nativeBlock struct {
	Type, ID, Name, Text, Thinking string
	Input, Content                 json.RawMessage
	ToolUseID                      string `json:"tool_use_id"`
	IsError                        bool   `json:"is_error"`
}

type nativeWire struct {
	Type, Subtype, UUID, Result, Model string
	Tools                              []string
	SessionID                          string `json:"session_id"`
	ParentToolUseID                    string `json:"parent_tool_use_id"`
	RequestID                          string `json:"request_id"`
	Request                            nativeControl
	MCPServers                         []struct{ Name, Status string } `json:"mcp_servers"`
	Response                           struct {
		Subtype, Error string
		RequestID      string `json:"request_id"`
		Info           struct {
			Version             string `json:"claude_code_version"`
			CanBlockHookFailure bool   `json:"hook_on_failure_supported"`
		} `json:"response"`
	}
	Message struct {
		Model   string
		Usage   wireUsage
		Content json.RawMessage
	}
	Event struct {
		Type  string
		Delta struct{ Type, Text, Thinking string }
	}
	Usage           wireUsage
	ModelUsage      map[string]struct{ ContextWindow int }
	IsError         bool `json:"is_error"`
	Errors          []string
	CompactMetadata struct{ Trigger string } `json:"compact_metadata"`
}

// Keep native tool names while waiting for the result, which only names its ID.
// The native session alone owns thinking signatures, previous messages and the
// raw tool results used on subsequent model calls.
type nativeDecoder struct {
	model       string
	inputTokens int
	tools       map[string]string
}

func nativeText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var blocks []nativeBlock
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func (d *nativeDecoder) events(w nativeWire) []NativeEvent {
	if w.ParentToolUseID != "" {
		return nil
	}
	e := NativeEvent{SessionID: w.SessionID, MessageID: w.UUID, Model: d.model}
	switch w.Type {
	case "system":
		switch w.Subtype {
		case "init":
			d.model = w.Model
			e.Kind, e.Model = "init", w.Model
			e.Tools = w.Tools
		case "compact_boundary":
			e.Kind, e.Text = "compact", w.CompactMetadata.Trigger
		default:
			return nil
		}
	case "stream_event":
		if w.Event.Type != "content_block_delta" {
			return nil
		}
		switch w.Event.Delta.Type {
		case "text_delta":
			e.Kind, e.Text = "delta", w.Event.Delta.Text
		case "thinking_delta":
			e.Kind, e.Text = "thinking", w.Event.Delta.Thinking
		default:
			return nil
		}
	case "assistant":
		if w.Message.Model != "" {
			d.model = w.Message.Model
			e.Model = d.model
		}
		if input := w.Message.Usage.tokens("anthropic-messages").Input; input != nil {
			d.inputTokens = int(*input)
		}
		e.Kind = "assistant"
		e.Text = nativeText(w.Message.Content)
		e.Reply = conversation.Reply{Text: e.Text, Model: e.Model, InputTokens: d.inputTokens}
		var blocks []nativeBlock
		_ = json.Unmarshal(w.Message.Content, &blocks)
		for _, b := range blocks {
			if b.Type == "tool_use" {
				if d.tools == nil {
					d.tools = map[string]string{}
				}
				d.tools[b.ID] = b.Name
				e.Reply.Calls = append(e.Reply.Calls, conversation.Call{ID: b.ID, Name: b.Name, Arguments: b.Input})
			}
		}
	case "user":
		var blocks []nativeBlock
		_ = json.Unmarshal(w.Message.Content, &blocks)
		var events []NativeEvent
		for _, b := range blocks {
			if b.Type == "tool_result" {
				item := e
				item.Kind, item.Text, item.IsError = "tool_result", nativeText(b.Content), b.IsError
				item.Call = conversation.Call{ID: b.ToolUseID, Name: d.tools[b.ToolUseID]}
				delete(d.tools, b.ToolUseID)
				events = append(events, item)
			}
		}
		if len(events) > 0 {
			return events
		}
		e.Kind, e.Text = "user", nativeText(w.Message.Content)
	case "result":
		e.Kind, e.Text, e.IsError = "result", w.Result, w.IsError || w.Subtype != "success"
		if e.IsError && e.Text == "" {
			e.Text = strings.Join(w.Errors, "\n")
			if e.Text == "" {
				e.Text = w.Subtype
			}
		}
		e.Reply = conversation.Reply{FinalText: true, Model: d.model, Text: e.Text, Usage: w.Usage.tokens("anthropic-messages"), InputTokens: d.inputTokens, ContextWindow: w.ModelUsage[d.model].ContextWindow}
	default:
		return nil
	}
	return []NativeEvent{e}
}
