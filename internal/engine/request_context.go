package engine

import (
	"context"
	"fmt"
	"strings"

	"deltafx/internal/conversation"
)

type requestSize struct{ textBytes, imageBytes, images int }

// Count the assembled model-facing fields. Saved output, approval records
// and the screen transcript are never part of the estimate.
func estimateRequest(req conversation.Request) requestSize {
	s := requestSize{textBytes: 96 + len(req.System) + len(req.Model) + len(req.Effort)}
	for _, t := range req.Tools {
		s.textBytes += 64 + len(t.Name) + len(t.Description) + len(t.InputSchema)
	}
	for _, m := range req.Messages {
		s.textBytes += 32 + len(m.Text) + len(m.Name) + len(m.CallID)
		for _, t := range m.Calls {
			s.textBytes += 48 + len(t.Arguments) + len(t.Name) + len(t.ID)
		}
		for _, im := range m.Images {
			s.imageBytes += len(im.Data)
			s.images++
		}
		if p := m.ProviderReplay; req.Provider == "codex" && p != nil && p.Provider == req.Provider && p.Prefix != "" && (req.Model == "" || req.Model == "default" || req.Model == p.Model) {
			for _, part := range p.Parts {
				s.textBytes += len(part.EncryptedContent) + len(part.ID) + 32
			}
		}
	}
	return s
}

func (s requestSize) tokens() int { return (s.textBytes+3)/4 + s.images*1024 }

type stepBudget struct {
	window, output          int
	lastEstimate, lastUsage int
}

func (b stepBudget) threshold() int {
	if b.window <= 0 {
		return 64 << 10 // Keep the existing fallback for providers without metadata.
	}
	reserve := max(b.window/5, b.output)
	return max(1, b.window-reserve)
}

func (b stepBudget) tight(s requestSize) bool {
	n := s.tokens()
	if b.lastUsage > 0 {
		// Calibrate the growing prefix against the last measured provider
		// input. Reset the baseline after any change of context projection.
		n = b.lastUsage + n - b.lastEstimate
	}
	return n >= b.threshold() || s.imageBytes >= 16<<20
}

func lastUserTurn(messages []conversation.Message) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].StartsTurn() {
			return i
		}
	}
	return 0
}

// Prefer complete recent turns. When one turn itself fills the window, cut
// before an assistant step. Its calls and all subsequent results stay together.
func (j *journal) stepCut(force bool, keepBytes int) int {
	prev := j.savedCheckpoint().Through
	root := lastUserTurn(j.Messages)
	cut := min(retainedStart(j.Messages), root)
	if force {
		cut = root
	}
	if cut > prev && !force {
		if estimateRequest(conversation.Request{Provider: j.Provider, Model: j.Model, Messages: j.historyFrom(cut)}).textBytes <= keepBytes {
			return cut
		}
	}
	latest, newest, size := -1, -1, 0
	for i := len(j.Messages) - 1; i > root && i > prev; i-- {
		m := j.Messages[i]
		req := conversation.Request{Model: j.Model, Messages: []conversation.Message{m}}
		if i >= j.ReplayOmittedThrough {
			req.Provider = j.Provider
		}
		size += estimateRequest(req).textBytes + len(m.Images)*4096
		if m.Role != "assistant" || len(m.Calls) == 0 {
			continue
		}
		if newest < 0 {
			newest = i
		}
		if latest >= 0 && (force || size > keepBytes) {
			break
		}
		latest = i
	}
	// At least one assistant step must move into notes. Summarizing only
	// the active user prompt and immediately pinning it would waste a call.
	for _, candidate := range []int{latest, newest} {
		if candidate > max(root+1, prev) {
			for _, m := range j.Messages[max(prev, root):candidate] {
				if m.Role == "assistant" {
					return candidate
				}
			}
		}
	}
	return max(prev, cut)
}

// An individual exchange can exceed the remaining room. Shorten only the
// projected text; the newest results retain both ends and their journal handles.
func (j *journal) excerptToolResults(req *conversation.Request, limit int) bool {
	changed := false
	for i, m := range req.Messages {
		if m.Role != "tool" || len(m.Text) <= limit {
			continue
		}
		handle := len(j.Messages) - len(req.Messages) + i + 1
		raw := j.Messages[handle-1]
		if raw.ModelText != nil {
			raw.Text = *raw.ModelText
		}
		if len(raw.Text) <= limit {
			continue // instructions alone may be large
		}
		if !changed {
			req.Messages = append([]conversation.Message(nil), req.Messages...)
			changed = true
		}
		raw.Text = boundedExcerpt(raw.Text, limit) + fmt.Sprintf("\n[read_tool_result handle T%d]", handle)
		req.Messages[i].Text = carriedScopeText(raw)
	}
	return changed
}

type rejectedInput struct {
	cause *conversation.ContextLimitError
	size  requestSize
}

func (c *Client) prepareStep(ctx context.Context, req conversation.Request, budget *stepBudget, rejected *rejectedInput, known map[string]bool) (conversation.Request, error) {
	req, err := c.projectRequestImages(ctx, req)
	if err != nil {
		return req, err
	}
	size := estimateRequest(req)
	force := rejected != nil
	if !force && !budget.tight(size) {
		return req, nil
	}
	cut := c.j.stepCut(force, min(16<<10, budget.threshold())*2) // aim for half the input budget
	compacted := cut > c.j.savedCheckpoint().Through
	if compacted {
		c.emit(Event{Kind: "notice", Text: "Summarizing earlier work for the next model step…"})
		_, err := c.compactBefore(ctx, cut, "", "auto", min(64<<10, max(512, budget.threshold())))
		if err != nil {
			return req, err
		}
		req.Messages = c.j.modelHistory()
		req, err = c.projectRequestImages(ctx, req)
		if err != nil {
			return req, err
		}
		budget.lastUsage = 0
	}
	shortened := false
	packed := estimateRequest(req)
	if force && rejected.cause.ReplayBytes > 0 && (budget.tight(packed) || packed.tokens() >= rejected.size.tokens()) {
		// The transport counted these opaque bytes on the rejected wire request.
		// Do not retry merely because a different-model replay exists in storage.
		next := c.j
		next.ReplayOmittedThrough = len(next.Messages)
		if err := saveJournal(&next); err != nil {
			return req, err
		}
		c.j = next
		req.Messages = c.j.modelHistory()
		req, err = c.projectRequestImages(ctx, req)
		if err != nil {
			return req, err
		}
		packed = estimateRequest(req)
		budget.lastUsage = 0
	}
	if budget.tight(packed) || (force && packed.tokens() >= rejected.size.tokens() && packed.imageBytes >= rejected.size.imageBytes) {
		shortened = c.j.excerptToolResults(&req, min(8<<10, max(256, budget.threshold()/4)))
	}
	if (compacted || shortened) && !known["read_tool_result"] && c.allowsWorkerTool("read_tool_result") {
		req.Tools = append(req.Tools, recallTool())
		known["read_tool_result"] = true
	}
	return req, nil
}

// An incomplete response has no admitted calls. Only visible partial text
// can be continued, and a second output cut is returned to the caller.
func (c *Client) noteOutputCut(reply conversation.Reply, streamed, msgID string, recover bool) error {
	text := reply.Text
	if text == "" {
		text = streamed
	}
	if strings.TrimSpace(text) != "" {
		if err := c.add(conversation.Message{Role: "assistant", Text: text}); err != nil {
			return err
		}
		c.finishText(msgID, text, streamed)
	}
	if !recover {
		return nil
	}
	c.emit(Event{Kind: "notice", Text: "Model reached its output limit. Continuing in a smaller step…"})
	return c.add(conversation.Message{Role: "user", Recovery: true, Text: "Your last response reached its output limit. No tool calls from that response were executed. Continue from any visible text without repeating it. Give a concise answer or request one small, complete tool call."})
}
