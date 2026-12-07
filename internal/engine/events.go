package engine

import (
	"encoding/json"
	"strings"
)

func (c *Client) dispatch(msg packet) {
	id := string(msg.ID)
	switch msg.Method {
	case "":
		c.mu.Lock()
		if reply := c.pending[id]; reply != nil {
			select {
			case reply <- msg:
			default:
			}
		}
		c.mu.Unlock()
	case "session/update":
		var params struct {
			Update struct {
				SessionUpdate, MessageID, ToolCallID, Status, Title, Severity string
				Content                                                       json.RawMessage
			}
		}
		if json.Unmarshal(msg.Params, &params) != nil {
			return
		}
		u := params.Update
		e := Event{MessageID: u.MessageID, ToolID: u.ToolCallID, Status: u.Status}
		switch u.SessionUpdate {
		case "user_message_chunk", "agent_message_chunk", "agent_thought_chunk":
			var content struct{ Type, Text, MimeType string }
			if json.Unmarshal(u.Content, &content) != nil {
				return
			}
			switch u.SessionUpdate {
			case "user_message_chunk":
				e.Kind = "user"
			case "agent_message_chunk":
				e.Kind = "text"
			case "agent_thought_chunk":
				e.Kind = "thought"
			}
			switch content.Type {
			case "text":
				e.Text = content.Text
			case "image":
				e.Text = "[image · " + content.MimeType + "]"
			default:
				return
			}
		case "tool_call", "tool_call_update":
			e.Kind = "tool"
			e.Text = u.Title
			// A status change without a title refers to the same ToolID.
			if e.Text == "" {
				var items []struct{ Content struct{ Text string } }
				_ = json.Unmarshal(u.Content, &items)
				for _, item := range items {
					if item.Content.Text != "" {
						e.Text = item.Content.Text
						break
					}
				}
			}
		case "notice":
			e.Kind = "notice"
			if u.Severity == "error" {
				e.Kind = "error"
			}
			e.Text = u.Title
		default:
			return
		}
		c.emit(e)
	case "session/request_permission":
		var p struct {
			ToolCall struct {
				Title, ToolCallID string
				RawInput          json.RawMessage
			}
			Options []Option
		}
		if json.Unmarshal(msg.Params, &p) != nil || id == "" {
			return
		}
		c.mu.Lock()
		c.permissions[id] = p.Options
		reject := c.cancelling || !c.active || len(p.Options) == 0
		c.mu.Unlock()
		if reject {
			_ = c.Answer(id, "")
			return
		}
		action := p.ToolCall.Title
		if args := strings.TrimSpace(string(p.ToolCall.RawInput)); args != "" && args != "{}" && args != "null" {
			action += "\n" + args
		}
		c.emit(Event{Kind: "permission", Text: action, ToolID: p.ToolCall.ToolCallID, RequestID: id, Options: p.Options})
	default:
		if id != "" {
			_ = c.write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "Unsupported client method"}})
		}
	}
}
