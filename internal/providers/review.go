package providers

import (
	"context"
	"deltafx/internal/conversation"
	"encoding/json"
	"errors"
)

// ReviewStep is a stateless side call on the chat's own provider. The sole
// callable function returns a verdict to the host; it has no executor.
func ReviewStep(ctx context.Context, req conversation.Request) (conversation.Reply, error) {
	if len(req.Tools) != 1 || req.Tools[0].Name != "permission_decision" {
		return conversation.Reply{}, errors.New("invalid reviewer tool")
	}
	switch req.Provider {
	case "claude":
		return claudeComplete(ctx, req, nil)
	case "codex":
		cat, err := Discover(ctx, req.Provider, req.Model)
		if err != nil {
			return conversation.Reply{}, err
		}
		for _, m := range cat.Models {
			if m.Value == "gpt-5.6-luna" {
				req.Model = m.Value
				break
			}
		}
		body, selected, err := openCodexResponse(ctx, req.Model, "", func(s Selection) ([]byte, error) {
			payload, err := codexPayload(req, s.Model)
			if err != nil {
				return nil, err
			}
			var b map[string]json.RawMessage
			if err = json.Unmarshal(payload, &b); err != nil {
				return nil, err
			}
			b["tool_choice"] = json.RawMessage(`"required"`)
			b["parallel_tool_calls"] = json.RawMessage("false")
			return json.Marshal(b)
		})
		if err != nil {
			return conversation.Reply{}, err
		}
		defer body.Close()
		reply, err := readCodex(body, nil)
		if reply.Model == "" {
			reply.Model = selected.Model
		}
		return reply, err
	default:
		if !IsProviderRef(req.Provider) {
			return conversation.Reply{}, errors.New("unknown review provider")
		}
		r, err := lookupMod(req.Provider)
		if err != nil {
			return conversation.Reply{}, err
		}
		if r.Reviewer != "" {
			req.Model = r.Reviewer
		}
		return r.complete(ctx, req, nil, true)
	}
}
