package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"deltafx/internal/conversation"
	"deltafx/internal/skills"
)

type Followup struct {
	Text   string
	Images []Image
}

var errSteered = errors.New("skipped before execution because the user sent a follow-up; reassess using their latest message")
var errNextPrompt = errors.New("queued input starts a new turn")
var ErrSteeringClosed = errors.New("this turn has ended")

// SteeringQueue belongs to a single turn. Its zero value accepts messages,
// including while the caller is still opening the client.
type SteeringQueue struct {
	mu        sync.Mutex
	pending   []Followup
	closed    bool
	interrupt context.CancelCauseFunc
	// Only the turn goroutine owns shells that a follow-up moved to the background.
	detachedShells []string
}

// NewSteeringQueue transfers ownership of already accepted follow-ups into a new turn.
func NewSteeringQueue(pending []Followup) *SteeringQueue {
	return &SteeringQueue{pending: pending}
}

func (q *SteeringQueue) Enqueue(text string, imgs []Image) error {
	if strings.TrimSpace(text) == "" && len(imgs) == 0 {
		return errors.New("empty message")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return ErrSteeringClosed
	}
	q.pending = append(q.pending, Followup{Text: text, Images: slices.Clone(imgs)})
	if q.interrupt != nil {
		q.interrupt(errSteered)
	}
	return nil
}

// CloseAndDrain returns the accepted messages that did not reach the journal.
// After success, start a new turn with the first and transfer the rest to it.
// Images and bound skills take a fresh turn even during a successful run.
func (q *SteeringQueue) CloseAndDrain() []Followup {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	out := q.pending
	q.pending = nil
	return out
}

func (q *SteeringQueue) peek() (Followup, bool) {
	if q == nil {
		return Followup{}, false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) == 0 {
		return Followup{}, false
	}
	return q.pending[0], true
}

func (q *SteeringQueue) applied() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.pending[0] = Followup{}
	q.pending = q.pending[1:]
}

// An enqueue either wins this check and continues the turn, or loses and
// remains in the caller's composer. Neither outcome silently drops a message.
func (q *SteeringQueue) closeIfIdle() bool {
	if q == nil {
		return true
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) != 0 {
		return false
	}
	q.closed = true
	return true
}

func (q *SteeringQueue) close() {
	if q != nil {
		q.mu.Lock()
		q.closed = true
		q.mu.Unlock()
	}
}

// Model requests and waits for permission, shell output, or worker reports can
// yield to a follow-up. Running processes and workers keep their turn context.
func (q *SteeringQueue) interruptible(parent context.Context) (context.Context, func() bool) {
	if q == nil {
		return parent, func() bool { return false }
	}
	ctx, cancel := context.WithCancelCause(parent)
	q.mu.Lock()
	q.interrupt = cancel
	if len(q.pending) != 0 {
		cancel(errSteered)
	}
	q.mu.Unlock()
	return ctx, func() bool {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.interrupt = nil
		steered := errors.Is(context.Cause(ctx), errSteered)
		cancel(nil)
		return steered
	}
}

func (c *Client) submittedPrompt(ctx context.Context, f Followup) (conversation.Message, string, error) {
	submit, err := c.dispatchHook(ctx, "UserPromptSubmit", map[string]any{"prompt": f.Text})
	if err == nil {
		err = submit.Blocked()
	}
	if err != nil {
		return conversation.Message{}, "", err
	}
	text := f.Text
	if submit.Prompt != nil {
		text = *submit.Prompt
	}
	m := conversation.Message{Role: "user", Text: f.Text, Images: f.Images}
	modelText := joinHookNotes(text, joinHookNotes(c.hookState.nextContext, hookNote("UserPromptSubmit", "", submit.Context)))
	if modelText != m.Text {
		m.ModelText = &modelText
	}
	return m, text, nil
}

func (c *Client) messageInstructions(text string) (string, error) {
	persona := c.personaInstructions()
	if !c.allowsWorkerTool("skill") {
		return persona, nil
	}
	catalog, err := skills.ForWorkspace(c.j.Workspace)
	if err != nil {
		return "", err
	}
	body, notices, err := catalog.PromptContext(text)
	for _, n := range notices {
		c.emit(Event{Kind: "notice", Text: n})
	}
	return persona + body, err
}

func (c *Client) applySteering(ctx context.Context, queue *SteeringQueue, skillInputs, messageInstructions *string) (context.Context, error) {
	for {
		f, ok := queue.peek()
		if !ok {
			return ctx, nil
		}
		if err := ctx.Err(); err != nil {
			return ctx, err
		}
		if len(f.Images) > 0 {
			return ctx, errNextPrompt
		}
		if c.allowsWorkerTool("skill") && (strings.Contains(f.Text, "$") || strings.HasPrefix(strings.TrimSpace(f.Text), "/")) {
			catalog, err := skills.ForWorkspace(c.j.Workspace)
			if err != nil {
				return ctx, err
			}
			if catalog.HasSelection(f.Text) {
				return ctx, errNextPrompt
			}
		}
		msg, submitted, err := c.submittedPrompt(ctx, f)
		if err != nil {
			return ctx, err
		}
		inputs := *skillInputs + "\n" + submitted
		body, err := c.messageInstructions(inputs)
		if err != nil {
			return ctx, err
		}
		if err = ctx.Err(); err != nil {
			return ctx, err
		}
		id := fmt.Sprint(len(c.j.Messages))
		msg.Steering = true
		if err = c.add(msg); err != nil {
			return ctx, err
		}
		queue.applied()
		c.hookState.nextContext = ""
		*skillInputs, *messageInstructions = inputs, body
		// Workers can still be reading the old root request on another goroutine.
		// Keep their snapshot immutable. The new view retains this turn's holds.
		review := *c.reviewTurn(ctx)
		review.user += "\n\nUser follow-up:\n" + f.Text
		ctx = context.WithValue(ctx, reviewKey{}, &review)
		c.emit(Event{Kind: "steer-applied", Text: f.Text, MessageID: id})
	}
}
