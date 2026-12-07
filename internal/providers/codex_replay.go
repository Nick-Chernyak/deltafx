package providers

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"deltafx/internal/conversation"
)

const (
	maxCodexReplayBytes = 4 << 20 // FX's per-completion provider-state budget.
	maxCodexItems       = 256
)

func codexMessage(text, phase string) object {
	item := object{"type": "message", "role": "assistant", "status": "completed", "content": []object{{"type": "output_text", "text": text, "annotations": []object{}}}}
	if phase != "" {
		item["phase"] = phase
	}
	return item
}

func codexCall(c conversation.Call) object {
	return object{"type": "function_call", "call_id": c.ID, "name": c.Name, "arguments": string(c.Arguments)}
}

func codexAssistantInput(m conversation.Message, provider, model, prefix string) []object {
	r := m.ProviderReplay
	if provider == "codex" && r != nil && r.Provider == provider && r.Model == model && len(r.Parts) <= maxCodexItems {
		if items, ok := replayInput(m, r, prefix); ok {
			return items
		}
	}
	var items []object
	if m.Text != "" {
		items = append(items, codexMessage(m.Text, ""))
	}
	for _, c := range m.Calls {
		items = append(items, codexCall(c))
	}
	return items
}

func validPhase(s string) bool { return s == "" || s == "commentary" || s == "final_answer" }

func replayInput(m conversation.Message, r *conversation.ProviderReplay, prefix string) ([]object, bool) {
	var items []object
	textAt, callAt, size := 0, 0, 0
	for _, p := range r.Parts {
		switch p.Type {
		case "reasoning":
			size += len(p.EncryptedContent) + len(p.ID)
			if p.EncryptedContent == "" || size > maxCodexReplayBytes {
				return nil, false
			}
			if prefix != "" && prefix == r.Prefix {
				item := object{"type": "reasoning", "encrypted_content": p.EncryptedContent, "summary": []object{}}
				if p.ID != "" {
					item["id"] = p.ID
				}
				items = append(items, item)
			}
		case "message":
			if textAt > 0 {
				if !strings.HasPrefix(m.Text[textAt:], "\n\n") {
					return nil, false
				}
				textAt += 2
			}
			if p.TextBytes <= 0 || p.TextBytes > len(m.Text)-textAt || !validPhase(p.Phase) {
				return nil, false
			}
			text := m.Text[textAt : textAt+p.TextBytes]
			if !utf8.ValidString(text) {
				return nil, false
			}
			items = append(items, codexMessage(text, p.Phase))
			textAt += p.TextBytes
		case "function_call":
			if callAt >= len(m.Calls) || p.ID != m.Calls[callAt].ID {
				return nil, false
			}
			items = append(items, codexCall(m.Calls[callAt]))
			callAt++
		default:
			return nil, false
		}
	}
	return items, textAt == len(m.Text) && callAt == len(m.Calls)
}

type capturedItem struct {
	kind, id, encrypted, phase, callID, name string
	text, args                               strings.Builder
}

type codexOutput struct {
	items                       map[int]*capturedItem
	ids                         map[string]int
	next, bytes, encryptedBytes int
}

var errCodexConflict = errors.New("inconsistent Codex output items")

func (s *codexOutput) item(index *int, id, kind string) (*capturedItem, error) {
	if s.items == nil {
		s.items = make(map[int]*capturedItem)
		s.ids = make(map[string]int)
	}
	at := s.next
	if i, ok := s.ids[id]; id != "" && ok {
		at = i
	}
	if index != nil {
		at = *index
	}
	if at < 0 || len(id) > 1024 {
		return nil, fmt.Errorf("%w: invalid output identity", errCodexConflict)
	}
	entry := s.items[at]
	if entry == nil {
		if len(s.items) >= maxCodexItems {
			return nil, errors.New("too many Codex output items")
		}
		entry = &capturedItem{kind: kind}
		s.items[at] = entry
		for s.items[s.next] != nil {
			s.next++
		}
	}
	if entry.kind != kind {
		return nil, fmt.Errorf("%w: slot %d changed kind from %s to %s", errCodexConflict, at, entry.kind, kind)
	}
	if id != "" {
		prior, ok := s.ids[id]
		if (ok && prior != at) || (entry.id != "" && entry.id != id) {
			return nil, fmt.Errorf("%w: item identity changed at slot %d (prior slot %d, known %t)", errCodexConflict, at, prior, ok)
		}
		entry.id = id
		s.ids[id] = at
	}
	return entry, nil
}

// Done and terminal events can repeat a snapshot already seen in deltas.
func (s *codexOutput) write(buf *strings.Builder, value string, snapshot bool) error {
	if snapshot {
		if !strings.HasPrefix(value, buf.String()) {
			return fmt.Errorf("%w: snapshot differs from streamed prefix (%d and %d bytes)", errCodexConflict, len(value), buf.Len())
		}
		value = value[buf.Len():]
	}
	s.bytes += len(value)
	if s.bytes > maxEventSize {
		return errors.New("Codex output exceeds size limit")
	}
	buf.WriteString(value)
	return nil
}

func (s *codexOutput) capture(index *int, item responseItem) error {
	switch item.Type {
	case "message", "reasoning", "function_call":
	default:
		return nil
	}
	entry, err := s.item(index, item.ID, item.Type)
	if err != nil {
		return err
	}
	switch item.Type {
	case "reasoning":
		if item.EncryptedContent == "" {
			return nil
		}
		if entry.encrypted != "" && entry.encrypted != item.EncryptedContent {
			return fmt.Errorf("%w: encrypted snapshot changed (%d to %d bytes)", errCodexConflict, len(entry.encrypted), len(item.EncryptedContent))
		}
		if entry.encrypted == "" {
			s.encryptedBytes += len(item.EncryptedContent)
			if s.encryptedBytes > maxCodexReplayBytes {
				return errors.New("Codex replay exceeds size limit")
			}
			entry.encrypted = item.EncryptedContent
		}
	case "message":
		if item.Phase != "" {
			if !validPhase(item.Phase) || (entry.phase != "" && entry.phase != item.Phase) {
				return fmt.Errorf("%w: unsupported or conflicting message phase", errCodexConflict)
			}
			entry.phase = item.Phase
		}
		var text strings.Builder
		for _, p := range item.Content {
			switch p.Type {
			case "output_text":
				text.WriteString(p.Text)
			case "refusal":
				text.WriteString(p.Refusal)
			}
		}
		if text.Len() > 0 {
			return s.write(&entry.text, text.String(), true)
		}
	case "function_call":
		if len(item.Name) > 1024 || len(item.CallID) > 1024 {
			return errors.New("Codex tool identity exceeds size limit")
		}
		if item.Name != "" {
			if entry.name != "" && entry.name != item.Name {
				return fmt.Errorf("%w: tool name changed", errCodexConflict)
			}
			entry.name = item.Name
		}
		if item.CallID != "" {
			if entry.callID != "" && entry.callID != item.CallID {
				return fmt.Errorf("%w: call ID changed", errCodexConflict)
			}
			entry.callID = item.CallID
		}
		if item.Arguments != "" {
			return s.write(&entry.args, item.Arguments, true)
		}
	}
	return nil
}

func (s *codexOutput) finish(fallback string, reply conversation.Reply) (conversation.Reply, error) {
	order := make([]int, 0, len(s.items))
	for i := range s.items {
		order = append(order, i)
	}
	slices.Sort(order)
	r := &conversation.ProviderReplay{}
	var text strings.Builder
	var replay bool
	seenCalls := map[string]bool{}
	for _, i := range order {
		item := s.items[i]
		p := conversation.ReplayPart{Type: item.kind}
		switch item.kind {
		case "reasoning":
			if item.encrypted == "" {
				continue
			}
			p.ID, p.EncryptedContent = item.id, item.encrypted
			replay = true
		case "message":
			if item.text.Len() == 0 {
				continue
			}
			p.Phase, p.TextBytes = item.phase, item.text.Len()
			replay = replay || item.phase != "" || text.Len() != 0 || len(reply.Calls) != 0
			if text.Len() > 0 {
				text.WriteString("\n\n")
			}
			text.WriteString(item.text.String())
		case "function_call":
			args := json.RawMessage(item.args.String())
			var fields map[string]json.RawMessage
			if item.callID == "" || seenCalls[item.callID] || item.name == "" || json.Unmarshal(args, &fields) != nil || fields == nil {
				return conversation.Reply{}, errors.New("Codex returned an invalid tool proposal")
			}
			seenCalls[item.callID] = true
			reply.Calls = append(reply.Calls, conversation.Call{ID: item.callID, Name: item.name, Arguments: args})
			p.ID = item.callID
		}
		r.Parts = append(r.Parts, p)
	}
	reply.Text = text.String()
	if reply.Text == "" && fallback != "" {
		reply.Text = fallback
		r.Parts = append([]conversation.ReplayPart{{Type: "message", TextBytes: len(fallback)}}, r.Parts...)
	}
	if replay {
		data, err := json.Marshal(r.Parts)
		if err != nil || len(data) > maxCodexReplayBytes || len(r.Parts) > maxCodexItems {
			return conversation.Reply{}, errors.New("Codex replay exceeds size limit")
		}
		reply.ProviderReplay = r
	}
	return reply, nil
}
