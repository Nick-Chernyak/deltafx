package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"deltafx/internal/conversation"
)

const codexEndpoint = "https://chatgpt.com/backend-api/codex/responses"

var codexHTTP = &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func codexPayload(req conversation.Request, defaultModel string) ([]byte, error) {
	input := make([]object, 0, len(req.Messages))
	for _, m := range req.Messages {
		switch m.Role {
		case "user":
			parts := make([]object, 0, len(m.Images)+1)
			if m.Text != "" {
				parts = append(parts, object{"type": "input_text", "text": m.Text})
			}
			for _, im := range m.Images {
				parts = append(parts, object{"type": "input_image", "image_url": "data:" + im.MIME + ";base64," + im.Data})
			}
			input = append(input, object{"role": "user", "content": parts})
		case "assistant":
			if m.Text != "" {
				input = append(input, object{"role": "assistant", "content": []object{{"type": "output_text", "text": m.Text}}})
			}
			for _, c := range m.Calls {
				input = append(input, object{"type": "function_call", "call_id": c.ID, "name": c.Name, "arguments": string(c.Arguments)})
			}
		case "tool":
			var result any = m.Text
			if len(m.Images) > 0 {
				parts := []object{{"type": "input_text", "text": m.Text}}
				for _, im := range m.Images {
					parts = append(parts, object{"type": "input_image", "image_url": "data:" + im.MIME + ";base64," + im.Data})
				}
				result = parts
			}
			input = append(input, object{"type": "function_call_output", "call_id": m.CallID, "output": result})
		default:
			return nil, fmt.Errorf("unknown conversation role %q", m.Role)
		}
	}
	tools := make([]object, 0, len(req.Tools))
	for _, t := range req.Tools {
		tools = append(tools, object{"type": "function", "name": t.Name, "description": t.Description, "parameters": t.InputSchema, "strict": false})
	}
	model := req.Model
	if model == "" || model == "default" {
		model = defaultModel
	}
	body := object{"model": model, "store": false, "stream": true, "instructions": req.System, "input": input, "tools": tools, "parallel_tool_calls": true}
	if req.Effort != "" && req.Effort != "default" {
		body["reasoning"] = object{"effort": req.Effort}
	}
	return json.Marshal(body)
}

func codexComplete(ctx context.Context, req conversation.Request, chunk func(string)) (conversation.Reply, error) {
	body, s, err := openCodexResponse(ctx, req.Model, req.Effort, func(selected Selection) ([]byte, error) {
		req.Effort = selected.Effort
		return codexPayload(req, selected.Model)
	})
	if err != nil {
		return conversation.Reply{}, err
	}
	defer body.Close()
	reply, err := readCodex(body, chunk)
	if reply.Model == "" {
		reply.Model = s.Model
	}
	if reply.Effort == "" {
		reply.Effort = s.Effort
	}
	return reply, err
}

func openCodexResponse(ctx context.Context, model, effort string, encode func(Selection) ([]byte, error)) (io.ReadCloser, Selection, error) {
	for attempt := 0; attempt < 2; attempt++ {
		auth, err := codexInfo(ctx, true, attempt == 1)
		if err != nil {
			return nil, Selection{}, err
		}
		selected, err := codexSelection(auth.Models, model)
		if err != nil {
			return nil, Selection{}, err
		}
		if err = selected.Validate(model, effort); err != nil {
			return nil, Selection{}, err
		}
		if effort != "" && effort != "default" {
			selected.Effort = effort
		}
		body, err := encode(selected)
		if err != nil {
			return nil, Selection{}, err
		}
		httpReq, err := http.NewRequestWithContext(ctx, "POST", codexEndpoint, bytes.NewReader(body))
		if err != nil {
			return nil, Selection{}, err
		}
		h := httpReq.Header
		h.Set("Authorization", "Bearer "+auth.Token)
		h.Set("Content-Type", "application/json")
		h.Set("Accept", "text/event-stream")
		h.Set("OpenAI-Beta", "responses=experimental")
		h.Set("originator", "deltafx")
		if auth.Account != "" {
			h.Set("ChatGPT-Account-ID", auth.Account)
		}
		r, err := codexHTTP.Do(httpReq)
		if err != nil {
			return nil, Selection{}, err
		}
		if r.StatusCode == http.StatusOK {
			return r.Body, selected, nil
		}
		r.Body.Close()
		if r.StatusCode == http.StatusUnauthorized && attempt == 0 {
			continue
		}
		if r.StatusCode == http.StatusTooManyRequests {
			return nil, Selection{}, errors.New("Codex usage limit reached; try again later")
		}
		return nil, Selection{}, fmt.Errorf("Codex returned HTTP %d; check your subscription, model and login", r.StatusCode)
	}
	return nil, Selection{}, errors.New("Codex login expired; use /login")
}

type responseItem struct {
	Type      string
	Name      string
	CallID    string `json:"call_id"`
	Arguments string
	Content   []struct{ Type, Text, Refusal string }
}

func readCodex(r io.Reader, chunk func(string)) (conversation.Reply, error) {
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 16<<10), maxEventSize)
	var stream strings.Builder
	var completedItems []responseItem
	for scan.Scan() {
		line := scan.Bytes()
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(line[5:])
		if bytes.Equal(data, []byte("[DONE]")) {
			break
		}
		var event struct {
			Type, Delta string
			Item        responseItem
			Response    struct {
				Status    string
				Model     string
				Reasoning struct{ Effort string }
				Output    []responseItem
			}
		}
		if err := json.Unmarshal(data, &event); err != nil {
			return conversation.Reply{}, fmt.Errorf("invalid Codex response frame: %w", err)
		}
		switch event.Type {
		case "response.output_text.delta", "response.refusal.delta":
			if stream.Len()+len(event.Delta) > maxEventSize {
				return conversation.Reply{}, errors.New("Codex output exceeds size limit")
			}
			stream.WriteString(event.Delta)
			if chunk != nil {
				chunk(event.Delta)
			}
		case "response.output_item.done":
			if len(completedItems) >= 256 {
				return conversation.Reply{}, errors.New("too many Codex output items")
			}
			completedItems = append(completedItems, event.Item)
		case "error", "response.failed", "response.incomplete":
			return conversation.Reply{}, fmt.Errorf("Codex did not complete the request (%s)", event.Type)
		case "response.completed":
			items := event.Response.Output
			if len(items) == 0 {
				items = completedItems
			}
			reply := conversation.Reply{Model: event.Response.Model, Effort: event.Response.Reasoning.Effort}
			var final strings.Builder
			for _, item := range items {
				switch item.Type {
				case "message":
					for _, p := range item.Content {
						switch p.Type {
						case "output_text":
							final.WriteString(p.Text)
						case "refusal":
							final.WriteString(p.Refusal)
						}
					}
				case "function_call":
					var fields map[string]json.RawMessage
					if item.CallID == "" || item.Name == "" || json.Unmarshal([]byte(item.Arguments), &fields) != nil || fields == nil {
						return reply, errors.New("Codex returned an invalid tool proposal")
					}
					reply.Calls = append(reply.Calls, conversation.Call{ID: item.CallID, Name: item.Name, Arguments: json.RawMessage(item.Arguments)})
				}
			}
			reply.Text = final.String()
			if reply.Text == "" {
				reply.Text = stream.String()
			}
			return reply, nil
		}
	}
	if err := scan.Err(); err != nil {
		return conversation.Reply{}, err
	}
	return conversation.Reply{}, errors.New("Codex stream ended before completion")
}
