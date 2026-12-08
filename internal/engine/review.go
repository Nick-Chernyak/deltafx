package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"
	"deltafx/internal/riskreview"
)

// Review holds, unavailable I/O and answers expire together at the end of one
// agent turn. Workers receive the user's original goal, with a separate cache
// for their own proposals. No provider call ID is an authorization token.
const maxTurnReviewHolds = 64
const maxTurnUnavailableReviews = 64

type reviewKey struct{}
type turnReviews struct {
	user, worker string
	start        int
	answers      []riskreview.Answer
	holds        map[[32]byte]conversation.ToolReview
	unavailable  int
}
type reviewFunc func(context.Context, riskreview.Input) (riskreview.Result, error)

func (c *Client) startReviewTurn(ctx context.Context, text string) context.Context {
	turn := &turnReviews{start: len(c.j.Messages)}
	if c.owner != nil {
		turn.worker = text
		if parent, ok := ctx.Value(reviewKey{}).(*turnReviews); ok {
			turn.user = parent.user
		}
	} else {
		turn.user = text
	}
	return context.WithValue(ctx, reviewKey{}, turn)
}
func reviewID(call conversation.Call) [32]byte {
	return sha256.Sum256([]byte("fx.permission-action.v1\x00" + call.Name + "\x00" + string(call.Arguments)))
}

type callAdmission struct {
	permissionHookChecked bool
	mode                  string // automatic mode used to authorize this call
	nativeFile            bool
	didAskHuman           bool
	promptContext         string
	rewritten             json.RawMessage
	outside               bool
	schema                *conversation.Tool
	review                *conversation.ToolReview
	file                  *autoFile
}

func (a *callAdmission) report(c *Client, call conversation.Call, status, text string) {
	a.review = &conversation.ToolReview{Status: status, Text: text, Input: a.rewritten}
	c.emit(Event{Kind: "review", ToolID: call.ID, ToolName: call.Name, Status: status, Text: text, Input: string(a.rewritten)})
}
func (c *Client) reviewAction(ctx context.Context, call conversation.Call, a *callAdmission, turn *turnReviews) (bool, error) {
	// A normal workspace edit goes through applyWrite's guarded undo journal.
	// Privileged paths need an actual reviewer; its decision is tied to the
	// original file's digest and rechecked immediately before mutation.
	if call.Name == "write_file" || call.Name == "edit_file" {
		proof, err := inspectAutoFile(c.j.Workspace, call, a.nativeFile)
		if errors.Is(err, riskreview.ErrIncomplete) {
			a.report(c, call, "held", "Safety review held: "+err.Error())
			return false, c.holdReview(ctx, call, a, turn)
		}
		if err != nil {
			return false, err
		}
		a.file = proof
		if !proof.sensitive {
			a.report(c, call, "direct", "Reversible workspace edit")
			return false, nil
		}
	}
	input := riskreview.Input{Provider: c.j.Provider, Model: c.j.Model, Workspace: c.j.Workspace, Call: call, UserRequest: turn.user, Origin: "root", WorkerTask: turn.worker, Answers: turn.answers}
	if c.owner != nil {
		input.Origin = "subagent"
	}
	if a.file != nil {
		input.FileEvidence = a.file.evidence()
	}
	if a.schema != nil {
		schema, err := json.Marshal(struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		}{a.schema.Name, a.schema.Description, a.schema.InputSchema})
		if err == nil {
			input.Schema = schema
		}
	}
	if turn.start >= 0 && turn.start < len(c.j.Messages) {
		input.Prior = c.j.Messages[turn.start:]
	}
	if call.Name == "shell" || call.Name == "run_command" {
		var r shellRequest
		if err := json.Unmarshal(call.Arguments, &r); err != nil {
			return false, err
		}
		if r.Action == "interact" {
			if r.Chars == "" {
				a.report(c, call, "direct", "Read output from this chat's terminal")
				return false, nil
			}
			label, cwd, screen, err := c.terminals.ReviewReceiver(r.SessionID)
			if err != nil {
				return false, err
			}
			input.Receiver = &riskreview.Receiver{SessionID: r.SessionID, LaunchCommand: label, CWD: cwd, Screen: screen}
		}
	}
	if turn.unavailable >= maxTurnUnavailableReviews {
		a.report(c, call, "unavailable", "Safety reviewer unavailable: this turn used all of its unavailable reviews.")
		return true, nil
	}
	a.report(c, call, "checking", "Checking this action with the safety reviewer")
	review := c.review
	var usageErr error
	if review == nil {
		review = func(ctx context.Context, in riskreview.Input) (riskreview.Result, error) {
			return riskreview.ReviewWithStep(ctx, in, func(ctx context.Context, req conversation.Request) (conversation.Reply, error) {
				reply, err := providers.ReviewStep(ctx, req)
				usageErr = c.recordUsage("review", modelOutcome(err), req, reply)
				if usageErr != nil {
					return conversation.Reply{}, usageErr
				}
				return reply, err
			})
		}
	}
	result, err := review(ctx, input)
	if usageErr != nil {
		return false, usageErr
	}
	if ctx.Err() != nil {
		a.report(c, call, "held", "Safety review interrupted; the action did not run")
		return false, ctx.Err()
	}
	switch {
	case errors.Is(err, riskreview.ErrIncomplete):
		a.report(c, call, "held", "Safety review held: evidence is incomplete. Use a narrower action or ask the user to clarify.")
	case err != nil || result.Decision != "clear" && result.Decision != "caution":
		turn.unavailable++
		a.report(c, call, "unavailable", "Safety reviewer unavailable. A human decision is required for this action.")
		return true, nil
	case result.Decision == "clear":
		a.report(c, call, "clear", fmt.Sprintf("Safety review cleared · %s · %s", result.Risk, result.Rationale))
		return false, nil
	case result.Decision == "caution":
		a.report(c, call, "held", fmt.Sprintf("Safety review held · %s · %s", result.Risk, result.Rationale))
	}
	return false, c.holdReview(ctx, call, a, turn)
}
func (c *Client) holdReview(ctx context.Context, call conversation.Call, a *callAdmission, turn *turnReviews) error {
	retry, blocked := c.permissionDenied(ctx, call, map[string]any{"tool_name": call.Name, "tool_use_id": call.ID, "tool_input": call.Arguments}, errors.New(a.review.Text))
	if !retry && len(turn.holds) < maxTurnReviewHolds {
		if turn.holds == nil {
			turn.holds = make(map[[32]byte]conversation.ToolReview)
		}
		turn.holds[reviewID(call)] = *a.review
	}
	return blocked
}
func (c *Client) reviewTurn(ctx context.Context) *turnReviews {
	if turn, ok := ctx.Value(reviewKey{}).(*turnReviews); ok {
		return turn
	}
	return &turnReviews{start: len(c.j.Messages)}
}
func (t *turnReviews) humanDenied(call conversation.Call) {
	if len(t.holds) >= maxTurnReviewHolds {
		return
	}
	if t.holds == nil {
		t.holds = make(map[[32]byte]conversation.ToolReview)
	}
	t.holds[reviewID(call)] = conversation.ToolReview{Status: "held", Text: "The user denied this action earlier in this turn. Do not retry it."}
}
func (c *Client) lookupTool(tools []conversation.Tool, name string) *conversation.Tool {
	if !strings.HasPrefix(name, "mcp__") {
		return nil
	}
	for i := range tools {
		if tools[i].Name == name {
			return &tools[i]
		}
	}
	return nil
}
