package engine

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"deltafx/internal/conversation"
)

// Each record describes a completed provider attempt, including attempts that
// returned errors. It contains no prompts, response text or credentials.
type usageRecord struct {
	At       time.Time `json:"at"`
	Purpose  string    `json:"purpose"`
	Provider string    `json:"provider"`
	Model    string    `json:"model,omitempty"`
	Effort   string    `json:"effort,omitempty"`
	Outcome  string    `json:"outcome"`
	conversation.TokenUsage
}

func modelOutcome(err error) string {
	var incomplete *conversation.IncompleteError
	switch {
	case err == nil:
		return "completed"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.As(err, &incomplete):
		return "incomplete"
	default:
		return "failed"
	}
}

func (c *Client) recordUsage(purpose, outcome string, req conversation.Request, reply conversation.Reply) error {
	model, effort := reply.Model, reply.Effort
	if model == "" {
		model = req.Model
	}
	if effort == "" {
		effort = req.Effort
	}
	record := usageRecord{At: time.Now().UTC(), Purpose: purpose, Provider: req.Provider, Model: model, Effort: effort, Outcome: outcome, TokenUsage: reply.Usage}
	next := c.j
	next.Usage = append(next.Usage, record)
	if err := saveJournal(&next); err != nil {
		return fmt.Errorf("save model usage: %w", err)
	}
	c.j = next
	return nil
}

// Auxiliary calls have their own journal events and share the chat's totals.
func (c *Client) auxiliaryCompletion(ctx context.Context, purpose string, req conversation.Request) (conversation.Reply, error) {
	req, err := c.projectRequestImages(ctx, req)
	if err != nil {
		return conversation.Reply{}, err
	}
	reply, err := c.complete(ctx, req, nil)
	if e := c.recordUsage(purpose, modelOutcome(err), req, reply); e != nil {
		return conversation.Reply{}, e
	}
	return reply, err
}

type tokenCounter struct {
	total   int64
	reports int
}

func (c *tokenCounter) add(n *int64) {
	if n != nil {
		c.total += *n
		c.reports++
	}
}
func (c tokenCounter) label(n int) string {
	if c.reports == 0 {
		return "unknown"
	}
	s := strconv.FormatInt(c.total, 10)
	if c.reports < n {
		return fmt.Sprintf("%s (%d/%d calls reported)", s, c.reports, n)
	}
	return s
}

func usageStats(records []usageRecord) string {
	if len(records) == 0 {
		return "\nNo model usage recorded."
	}
	var input, output, cached, writes, reasoning tokenCounter
	for _, r := range records {
		input.add(r.Input)
		output.add(r.Output)
		cached.add(r.CacheRead)
		writes.add(r.CacheWrite)
		reasoning.add(r.Reasoning)
	}
	n := len(records)
	var out strings.Builder
	fmt.Fprintf(&out, "\n%d model calls · input %s · output %s", n, input.label(n), output.label(n))
	fmt.Fprintf(&out, "\nCache read %s", cached.label(n))
	if input.reports == n && cached.reports == n && input.total > 0 && cached.total <= input.total {
		fmt.Fprintf(&out, " (%.1f%% of input)", 100*float64(cached.total)/float64(input.total))
	}
	fmt.Fprintf(&out, " · cache write %s · reasoning %s", writes.label(n), reasoning.label(n))
	return out.String()
}
