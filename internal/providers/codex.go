package providers

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	return encodeCodexPayload(req, defaultModel, "", nil)
}

type codexRequestState struct {
	prefix      string
	replayBytes int
}

func encodeCodexPayload(req conversation.Request, defaultModel, account string, state *codexRequestState) ([]byte, error) {
	model := req.Model
	if model == "" || model == "default" {
		model = defaultModel
	}
	// Newlines frame each canonical JSON item. Changing the account, system
	// instructions or message prefix invalidates previously bound reasoning.
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	replayBytes := 0
	native := req.Provider == "codex"
	if native {
		if err := encoder.Encode([]string{account, req.System}); err != nil {
			return nil, err
		}
	}
	input := make([]object, 0, len(req.Messages))
	for _, m := range req.Messages {
		start := len(input)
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
			var prefix string
			if native && m.ProviderReplay != nil {
				prefix = hex.EncodeToString(digest.Sum(nil))
			}
			input = append(input, codexAssistantInput(m, req.Provider, model, prefix)...)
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
		if native {
			for _, item := range input[start:] {
				if encrypted, ok := item["encrypted_content"].(string); ok {
					replayBytes += len(encrypted)
				}
				if err := encoder.Encode(item); err != nil {
					return nil, err
				}
			}
		}
	}
	tools := make([]object, 0, len(req.Tools))
	for _, t := range req.Tools {
		tools = append(tools, object{"type": "function", "name": t.Name, "description": t.Description, "parameters": t.InputSchema, "strict": false})
	}
	body := object{"model": model, "store": false, "stream": true, "instructions": req.System, "input": input, "tools": tools, "parallel_tool_calls": true}
	if native {
		body["include"] = []string{"reasoning.encrypted_content"}
		if state != nil {
			*state = codexRequestState{prefix: hex.EncodeToString(digest.Sum(nil)), replayBytes: replayBytes}
		}
	}
	if req.Effort != "" && req.Effort != "default" {
		body["reasoning"] = object{"effort": req.Effort}
	}
	return json.Marshal(body)
}

func codexComplete(ctx context.Context, req conversation.Request, chunk func(string)) (conversation.Reply, error) {
	var state codexRequestState
	body, s, err := openCodexAccountResponse(ctx, req.Model, req.Effort, func(selected Selection, account string) ([]byte, error) {
		req.Effort = selected.Effort
		return encodeCodexPayload(req, selected.Model, account, &state)
	})
	if err != nil {
		return conversation.Reply{}, state.annotateOverflow(err)
	}
	defer body.Close()
	reply, err := readCodex(body, chunk)
	reply.ContextWindow = s.ContextWindow
	if r := reply.ProviderReplay; r != nil {
		r.Provider, r.Model, r.Prefix = "codex", s.Model, state.prefix
	}
	if reply.Model == "" {
		reply.Model = s.Model
	}
	if reply.Effort == "" {
		reply.Effort = s.Effort
	}
	return reply, state.annotateOverflow(err)
}

func (s codexRequestState) annotateOverflow(err error) error {
	var overflow *conversation.ContextLimitError
	if errors.As(err, &overflow) {
		overflow.ReplayBytes = s.replayBytes
	}
	return err
}

func openCodexResponse(ctx context.Context, model, effort string, encode func(Selection) ([]byte, error)) (io.ReadCloser, Selection, error) {
	return openCodexAccountResponse(ctx, model, effort, func(s Selection, _ string) ([]byte, error) { return encode(s) })
}

func openCodexAccountResponse(ctx context.Context, model, effort string, encode func(Selection, string) ([]byte, error)) (io.ReadCloser, Selection, error) {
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
		account := auth.Account
		if account == "" {
			// A token without an account claim can only replay within its lifetime.
			sum := sha256.Sum256([]byte(auth.Token))
			account = hex.EncodeToString(sum[:])
		}
		body, err := encode(selected, account)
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
		var contextErr error
		if r.StatusCode == http.StatusBadRequest || r.StatusCode == http.StatusRequestEntityTooLarge {
			var failure struct{ Error struct{ Code string } }
			if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&failure) == nil {
				contextErr = codexContextError(failure.Error.Code)
			}
		}
		r.Body.Close()
		if contextErr != nil {
			return nil, Selection{}, contextErr
		}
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
	Type             string
	ID               string
	Phase            string
	EncryptedContent string `json:"encrypted_content"`
	Name             string
	CallID           string `json:"call_id"`
	Arguments        string
	Content          []struct{ Type, Text, Refusal string }
}

func readCodex(r io.Reader, chunk func(string)) (conversation.Reply, error) {
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 16<<10), maxEventSize)
	var stream strings.Builder
	var output codexOutput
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
			Type, Delta, Arguments, Code string
			ItemID                       string `json:"item_id"`
			OutputIndex                  *int   `json:"output_index"`
			Error                        struct{ Code string }
			Item                         responseItem
			Response                     struct {
				Status    string
				Model     string
				Reasoning struct{ Effort string }
				Usage     struct {
					InputTokens int `json:"input_tokens"`
				}
				Error             struct{ Code string }
				IncompleteDetails struct{ Reason string } `json:"incomplete_details"`
				Output            []responseItem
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
			if event.OutputIndex != nil || event.ItemID != "" {
				item, err := output.item(event.OutputIndex, event.ItemID, "message")
				if err != nil {
					return conversation.Reply{}, err
				}
				if err := output.write(&item.text, event.Delta, false); err != nil {
					return conversation.Reply{}, err
				}
			}
			if chunk != nil {
				chunk(event.Delta)
			}
		case "response.output_item.added", "response.output_item.done":
			// Codex can send a provisional encrypted envelope before reasoning
			// finishes. Only completed output items are replayable.
			if event.Type == "response.output_item.added" && event.Item.Type == "reasoning" {
				event.Item.EncryptedContent = ""
			}
			if err := output.capture(event.OutputIndex, event.Item); err != nil {
				return conversation.Reply{}, fmt.Errorf("%s: %w", event.Type, err)
			}
		case "response.function_call_arguments.delta", "response.function_call_arguments.done":
			item, err := output.item(event.OutputIndex, event.ItemID, "function_call")
			if err != nil {
				return conversation.Reply{}, err
			}
			if event.Type == "response.function_call_arguments.done" {
				err = output.write(&item.args, event.Arguments, true)
			} else {
				err = output.write(&item.args, event.Delta, false)
			}
			if err != nil {
				return conversation.Reply{}, err
			}
		case "error", "response.failed":
			for _, code := range []string{event.Code, event.Error.Code, event.Response.Error.Code} {
				if err := codexContextError(code); err != nil {
					return conversation.Reply{}, err
				}
			}
			return conversation.Reply{}, fmt.Errorf("Codex did not complete the request (%s)", event.Type)
		case "response.incomplete", "response.completed":
			if event.Type == "response.incomplete" || event.Response.Status == "incomplete" {
				reason := event.Response.IncompleteDetails.Reason
				var partial conversation.Reply
				switch reason {
				case "max_output_tokens":
					partial.Text = stream.String()
					if len(event.Response.Output) > maxCodexItems {
						return conversation.Reply{}, errors.New("too many Codex output items")
					}
					// A terminal-only response can contain completed public text
					// alongside unfinished calls. Only keep the text for recovery.
					var messages codexOutput
					for i, item := range event.Response.Output {
						if item.Type == "message" {
							if err := messages.capture(&i, item); err != nil {
								return conversation.Reply{}, err
							}
						}
					}
					visible, err := messages.finish(partial.Text, conversation.Reply{})
					if err != nil {
						return conversation.Reply{}, err
					}
					partial.Text = visible.Text
				case "content_filter":
				default:
					reason = "unknown"
				}
				return partial, &conversation.IncompleteError{Reason: reason}
			}
			if event.Response.Status != "" && event.Response.Status != "completed" {
				return conversation.Reply{}, errors.New("Codex did not complete the request")
			}
			if len(event.Response.Output) > maxCodexItems {
				return conversation.Reply{}, errors.New("too many Codex output items")
			}
			for i, item := range event.Response.Output {
				if err := output.capture(&i, item); err != nil {
					return conversation.Reply{}, fmt.Errorf("response.completed output[%d]: %w", i, err)
				}
			}
			return output.finish(stream.String(), conversation.Reply{Model: event.Response.Model, Effort: event.Response.Reasoning.Effort, InputTokens: event.Response.Usage.InputTokens})
		}
	}
	if err := scan.Err(); err != nil {
		return conversation.Reply{}, err
	}
	return conversation.Reply{}, errors.New("Codex stream ended before completion")
}

func codexContextError(code string) error {
	if code == "context_length_exceeded" {
		return &conversation.ContextLimitError{Message: code}
	}
	return nil
}
