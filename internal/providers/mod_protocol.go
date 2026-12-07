package providers

import (
	"deltafx/internal/conversation"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func imageParts(images []conversation.Image, anthropic bool) []object {
	var parts []object
	for _, im := range images {
		if anthropic {
			parts = append(parts, object{"type": "image", "source": object{"type": "base64", "media_type": im.MIME, "data": im.Data}})
		} else {
			parts = append(parts, object{"type": "image_url", "image_url": object{"url": "data:" + im.MIME + ";base64," + im.Data}})
		}
	}
	return parts
}
func protocolBody(protocol string, req conversation.Request) (object, string, error) {
	if protocol == "openai-responses" {
		req.Effort = ""
		data, err := codexPayload(req, req.Model)
		if err != nil {
			return nil, "", err
		}
		var body object
		if err = json.Unmarshal(data, &body); err != nil {
			return nil, "", err
		}
		body["stream"] = false
		if len(req.Tools) == 0 {
			delete(body, "tools")
			delete(body, "parallel_tool_calls")
		}
		return body, "/responses", nil
	}
	anth := protocol == "anthropic-messages"
	path := "/chat/completions"
	body := object{"model": req.Model, "stream": false}
	var msgs []object
	if anth {
		path = "/messages"
		body["max_tokens"] = 4096
		body["system"] = req.System
	} else if req.System != "" {
		msgs = append(msgs, object{"role": "system", "content": req.System})
	}
	var toolImages []object
	flushImages := func() {
		if len(toolImages) > 0 {
			msgs = append(msgs, object{"role": "user", "content": toolImages})
			toolImages = nil
		}
	}
	addAnth := func(role string, parts []object) {
		if n := len(msgs); n > 0 && msgs[n-1]["role"] == role {
			prior := msgs[n-1]["content"].([]object)
			msgs[n-1]["content"] = append(prior, parts...)
		} else {
			msgs = append(msgs, object{"role": role, "content": parts})
		}
	}
	for _, m := range req.Messages {
		var parts []object
		if m.Text != "" {
			parts = append(parts, object{"type": "text", "text": m.Text})
		}
		parts = append(parts, imageParts(m.Images, anth)...)
		if !anth && m.Role != "tool" {
			flushImages()
		}
		switch m.Role {
		case "user":
			if anth {
				addAnth("user", parts)
			} else {
				msgs = append(msgs, object{"role": "user", "content": parts})
			}
		case "assistant":
			msg := object{"role": "assistant", "content": m.Text}
			var calls []object
			for _, c := range m.Calls {
				if anth {
					parts = append(parts, object{"type": "tool_use", "id": c.ID, "name": c.Name, "input": c.Arguments})
				} else {
					calls = append(calls, object{"id": c.ID, "type": "function", "function": object{"name": c.Name, "arguments": string(c.Arguments)}})
				}
			}
			if anth {
				addAnth("assistant", parts)
			} else {
				if len(calls) > 0 {
					msg["tool_calls"] = calls
				}
				msgs = append(msgs, msg)
			}
		case "tool":
			if anth {
				addAnth("user", []object{{"type": "tool_result", "tool_use_id": m.CallID, "content": parts, "is_error": m.Outcome == "failure" || m.Outcome == "failed"}})
			} else {
				msgs = append(msgs, object{"role": "tool", "tool_call_id": m.CallID, "content": m.Text})
				toolImages = append(toolImages, imageParts(m.Images, false)...)
			}
		default:
			return nil, "", fmt.Errorf("unknown conversation role %q", m.Role)
		}
	}
	flushImages()
	body["messages"] = msgs
	var schemas []object
	for _, t := range req.Tools {
		if anth {
			schemas = append(schemas, object{"name": t.Name, "description": t.Description, "input_schema": t.InputSchema})
		} else {
			schemas = append(schemas, object{"type": "function", "function": object{"name": t.Name, "description": t.Description, "parameters": t.InputSchema}})
		}
	}
	if len(schemas) > 0 {
		body["tools"] = schemas
	}
	return body, path, nil
}
func protocolReply(protocol string, raw json.RawMessage) (conversation.Reply, error) {
	var data struct {
		Model, Status string
		StopReason    string                  `json:"stop_reason"`
		Incomplete    struct{ Reason string } `json:"incomplete_details"`
		Error         struct{ Code string }
		Usage         struct {
			Input   int `json:"input_tokens"`
			Prompt  int `json:"prompt_tokens"`
			Read    int `json:"cache_read_input_tokens"`
			Created int `json:"cache_creation_input_tokens"`
		}
		Output  []responseItem
		Content []struct {
			Type, Text, ID, Name string
			Input                json.RawMessage
		}
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content json.RawMessage
				Refusal string
				Calls   []struct {
					ID       string
					Function struct{ Name, Arguments string }
				} `json:"tool_calls"`
			}
		}
	}
	var reply conversation.Reply
	if err := json.Unmarshal(raw, &data); err != nil {
		return reply, err
	}
	reply.Model = data.Model
	// A parseable JSON object in a cut response is still an unconfirmed
	// call. Only public text may continue on the next step.
	reason := ""
	switch {
	case protocol == "openai-responses" && data.Status == "incomplete":
		reason = data.Incomplete.Reason
		if reason != "max_output_tokens" && reason != "content_filter" {
			reason = "unknown"
		}
	case protocol == "openai-responses" && data.Status == "failed":
		if err := codexContextError(data.Error.Code); err != nil {
			return reply, err
		}
	case protocol == "anthropic-messages" && data.StopReason == "max_tokens":
		reason = "max_output_tokens"
	case protocol == "openai-chat-completions" && len(data.Choices) > 0:
		switch data.Choices[0].FinishReason {
		case "length":
			reason = "max_output_tokens"
		case "content_filter":
			reason = "content_filter"
		}
	}
	var text strings.Builder
	seen := map[string]bool{}
	add := func(id, name string, args json.RawMessage) error {
		if reason != "" {
			return nil
		}
		var fields map[string]json.RawMessage
		if name == "" || id == "" || seen[id] || json.Unmarshal(args, &fields) != nil || fields == nil {
			return errors.New("provider returned an invalid tool call")
		}
		seen[id] = true
		reply.Calls = append(reply.Calls, conversation.Call{ID: id, Name: name, Arguments: args})
		return nil
	}
	switch protocol {
	case "openai-responses":
		reply.InputTokens = data.Usage.Input
		if reason == "" && data.Status != "" && data.Status != "completed" {
			return reply, fmt.Errorf("provider response %s", data.Status)
		}
		for _, o := range data.Output {
			switch o.Type {
			case "message":
				for _, p := range o.Content {
					switch p.Type {
					case "output_text":
						text.WriteString(p.Text)
					case "refusal":
						text.WriteString(p.Refusal)
					}
				}
			case "function_call":
				if err := add(o.CallID, o.Name, json.RawMessage(o.Arguments)); err != nil {
					return reply, err
				}
			}
		}
	case "anthropic-messages":
		reply.InputTokens = data.Usage.Input + data.Usage.Read + data.Usage.Created
		for _, p := range data.Content {
			switch p.Type {
			case "text":
				text.WriteString(p.Text)
			case "tool_use":
				if err := add(p.ID, p.Name, p.Input); err != nil {
					return reply, err
				}
			}
		}
	case "openai-chat-completions":
		reply.InputTokens = data.Usage.Prompt
		if len(data.Choices) > 0 {
			msg := data.Choices[0].Message
			var s string
			if len(msg.Content) > 0 && json.Unmarshal(msg.Content, &s) != nil {
				var parts []struct{ Type, Text string }
				if err := json.Unmarshal(msg.Content, &parts); err != nil {
					return reply, err
				}
				for _, part := range parts {
					if part.Type == "text" {
						text.WriteString(part.Text)
					}
				}
			} else {
				text.WriteString(s)
			}
			text.WriteString(msg.Refusal)
			for _, c := range msg.Calls {
				if err := add(c.ID, c.Function.Name, json.RawMessage(c.Function.Arguments)); err != nil {
					return reply, err
				}
			}
		}
	}
	reply.Text = text.String()
	if reason != "" {
		return reply, &conversation.IncompleteError{Reason: reason}
	}
	if reply.Text == "" && len(reply.Calls) == 0 {
		return reply, errors.New("provider returned an empty reply")
	}
	return reply, nil
}
