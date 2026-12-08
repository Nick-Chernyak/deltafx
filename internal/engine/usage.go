package engine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"deltafx/internal/conversation"
)

// Each record describes a completed provider attempt, including attempts that
// returned errors. It contains no prompts, response text or credentials.
type usageRecord struct {
	At                 time.Time `json:"at"`
	Purpose            string    `json:"purpose"`
	Provider           string    `json:"provider"`
	Model              string    `json:"model,omitempty"`
	Effort             string    `json:"effort,omitempty"`
	Outcome            string    `json:"outcome"`
	Native             bool      `json:"native,omitempty"`
	NativeMainLoopOnly bool      `json:"nativeMainLoopOnly,omitempty"`
	Steps              *int      `json:"steps,omitempty"`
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
	return c.storeUsage(purpose, outcome, req, reply, false, nil, false)
}

func (c *Client) storeUsage(purpose, outcome string, req conversation.Request, reply conversation.Reply, native bool, steps *int, mainLoopOnly bool) error {
	model, effort := reply.Model, reply.Effort
	if model == "" {
		model = req.Model
	}
	if effort == "" {
		effort = req.Effort
	}
	record := usageRecord{At: time.Now().UTC(), Purpose: purpose, Provider: req.Provider, Model: model, Effort: effort, Outcome: outcome, TokenUsage: reply.Usage, Native: native, Steps: steps, NativeMainLoopOnly: mainLoopOnly}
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

// UsageCount counts only records in which the provider reported this metric.
type UsageCount struct {
	Total   int64
	Reports int
}

func (c *UsageCount) add(n *int64) {
	if n != nil {
		c.Total += *n
		c.Reports++
	}
}
func (c UsageCount) label(n int) string {
	if c.Reports == 0 {
		return "unknown"
	}
	s := strconv.FormatInt(c.Total, 10)
	if c.Reports < n {
		return fmt.Sprintf("%s (%d/%d calls reported)", s, c.Reports, n)
	}
	return s
}

// ChatUsage describes committed usage in one dfx journal. A fork starts its
// own accounting. Input includes cache reads and writes; output includes reasoning.
type ChatUsage struct {
	Provider, Model, NativeSessionID                       string
	Native                                                 bool
	Records, Calls, ReviewCalls                            int
	NativeResults, NativeSteps, MissingSteps, MainLoopOnly int
	Input, Output, CacheRead, CacheWrite, Reasoning        UsageCount
}

// ReadChatUsage reads a committed snapshot, even when another process owns the
// chat. Opening usage on an empty tab does not allocate a Claude session.
func ReadChatUsage(id, workspace, provider string) (ChatUsage, error) {
	if id == "" {
		return ChatUsage{Provider: provider, Native: usesNativeClaude(provider, nil)}, nil
	}
	j, err := readEventJournal(id, journalUsage)
	if errors.Is(err, ErrSessionMissing) {
		j, err = readLegacyJournal(id)
	}
	if err != nil {
		return ChatUsage{}, err
	}
	if !strings.EqualFold(filepath.Clean(workspace), j.Workspace) || provider != j.Provider {
		return ChatUsage{}, errors.New("chat does not belong to this workspace and provider")
	}
	u := summarizeChatUsage(j.Usage)
	u.Provider, u.Model = j.Provider, j.Model
	if j.Native != nil {
		u.Native, u.NativeSessionID = true, j.Native.SessionID
	}
	return u, nil
}

func summarizeChatUsage(records []usageRecord) ChatUsage {
	u := ChatUsage{Records: len(records)}
	for _, r := range records {
		if r.Native {
			u.NativeResults++
			if r.NativeMainLoopOnly {
				u.MainLoopOnly++
			}
			if r.Steps == nil {
				u.MissingSteps++
			} else {
				u.NativeSteps += *r.Steps
			}
		} else {
			u.Calls++
		}
		if r.Purpose == "review" {
			u.ReviewCalls++
		}
		u.Input.add(r.Input)
		u.Output.add(r.Output)
		u.CacheRead.add(r.CacheRead)
		u.CacheWrite.add(r.CacheWrite)
		u.Reasoning.add(r.Reasoning)
	}
	return u
}

func usageStats(records []usageRecord) string {
	u := summarizeChatUsage(records)
	n := u.Records
	if n == 0 {
		return "\nNo model usage recorded."
	}
	var out strings.Builder
	if u.NativeResults == 0 {
		fmt.Fprintf(&out, "\n%d model calls", n)
	} else {
		fmt.Fprintf(&out, "\n%d Claude results · %d reported native steps", u.NativeResults, u.NativeSteps)
		if u.MissingSteps > 0 {
			fmt.Fprintf(&out, " · results missing step counts %d", u.MissingSteps)
		}
		if u.Calls > 0 {
			fmt.Fprintf(&out, " · auxiliary calls %d", u.Calls)
		}
		if u.MainLoopOnly > 0 {
			fmt.Fprintf(&out, " · results with main-loop usage only %d", u.MainLoopOnly)
		}
	}
	fmt.Fprintf(&out, " · input %s · output %s", u.Input.label(n), u.Output.label(n))
	fmt.Fprintf(&out, "\nCache read %s", u.CacheRead.label(n))
	if u.Input.Reports == n && u.CacheRead.Reports == n && u.Input.Total > 0 && u.CacheRead.Total <= u.Input.Total {
		fmt.Fprintf(&out, " (%.1f%% of input)", 100*float64(u.CacheRead.Total)/float64(u.Input.Total))
	}
	fmt.Fprintf(&out, " · cache write %s · reasoning %s", u.CacheWrite.label(n), u.Reasoning.label(n))
	return out.String()
}
