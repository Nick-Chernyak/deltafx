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
	background bool
	ID         string
	Text       string
	Images     []Image
}

// ReportPrompt resumes the model after a worker or monitor reports to an idle chat.
func ReportPrompt() Followup { return Followup{background: true} }

func (f Followup) IsReport() bool { return f.background }

var errSteered = errors.New("skipped before execution because the user sent a follow-up; reassess using their latest message")
var errNextPrompt = errors.New("queued input starts a new turn")
var ErrSteeringClosed = errors.New("this turn has ended")

// SteeringQueue belongs to a single turn. Its zero value accepts messages,
// including while the caller is still opening the client.
type SteeringQueue struct {
	notify     chan struct{}
	mu         sync.Mutex
	pending    []Followup
	closed     bool
	claimed    bool
	interrupts map[context.Context]context.CancelCauseFunc
	// Only the turn goroutine owns shells that a follow-up moved to the background.
	detachedShells []string
}

// NewSteeringQueue transfers ownership of already accepted follow-ups into a new turn.
func NewSteeringQueue(pending []Followup) *SteeringQueue {
	return &SteeringQueue{pending: pending}
}

func (q *SteeringQueue) Enqueue(text string, imgs []Image) error {
	return q.EnqueueInput(Followup{Text: text, Images: slices.Clone(imgs)})
}

func (q *SteeringQueue) EnqueueInput(input Followup) error {
	if strings.TrimSpace(input.Text) == "" && len(input.Images) == 0 {
		return errors.New("empty message")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return ErrSteeringClosed
	}
	q.pending = append(q.pending, input)
	if q.notify != nil {
		select {
		case q.notify <- struct{}{}:
		default:
		}
	}
	for _, interrupt := range q.interrupts {
		interrupt(errSteered)
	}
	return nil
}

// An enqueue before the native session starts must wake its first read as well.
func (q *SteeringQueue) notifications() <-chan struct{} {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.notify == nil {
		q.notify = make(chan struct{}, 1)
	}
	if len(q.pending) > 0 {
		select {
		case q.notify <- struct{}{}:
		default:
		}
	}
	return q.notify
}

// Withdraw removes the newest unclaimed input. The durable withdrawal and
// the worker claiming an input are serialized, including while hooks run.
func (q *SteeringQueue) Withdraw(forget func(string) error) (Followup, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := len(q.pending)
	if q.closed || n == 0 || (n == 1 && q.claimed) {
		return Followup{}, false, nil
	}
	f := q.pending[n-1]
	if err := forget(f.ID); err != nil {
		return Followup{}, false, err
	}
	q.pending[n-1] = Followup{}
	q.pending = q.pending[:n-1]
	return f, true, nil
}

func (q *SteeringQueue) claim() (Followup, bool) {
	if q == nil {
		return Followup{}, false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) == 0 {
		return Followup{}, false
	}
	q.claimed = true
	return q.pending[0], true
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

func (q *SteeringQueue) pendingCount() int {
	if q == nil {
		return 0
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.pending)
}

func (q *SteeringQueue) applied() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.pending[0] = Followup{}
	q.pending = q.pending[1:]
	q.claimed = false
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
	if q.interrupts == nil {
		q.interrupts = make(map[context.Context]context.CancelCauseFunc)
	}
	q.interrupts[ctx] = cancel
	if len(q.pending) != 0 {
		cancel(errSteered)
	}
	q.mu.Unlock()
	return ctx, func() bool {
		q.mu.Lock()
		defer q.mu.Unlock()
		delete(q.interrupts, ctx)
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
	m := conversation.Message{Role: "user", Text: f.Text, Images: f.Images, InputID: f.ID}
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
		f, ok := queue.claim()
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
		c.settleInput(f.ID)
		c.hookState.nextContext = ""
		*skillInputs, *messageInstructions = inputs, body
		ctx = c.reviewFollowup(ctx, f.Text)
		c.emit(Event{Kind: "steer-applied", Text: f.Text, MessageID: id})
	}
}

func (c *Client) reviewFollowup(ctx context.Context, text string) context.Context {
	// A running worker can still be reading the old root request. Keep its
	// snapshot immutable while retaining the current turn's review holds.
	review := *c.reviewTurn(ctx)
	if c.owner != nil {
		review.worker += "\n\nAssignment update:\n" + text
	} else {
		review.user += "\n\nUser follow-up:\n" + text
	}
	return context.WithValue(ctx, reviewKey{}, &review)
}
