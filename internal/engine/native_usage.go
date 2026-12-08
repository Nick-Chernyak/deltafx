package engine

import (
	"encoding/json"

	"deltafx/internal/conversation"
)

// modelUsage includes Claude's internal calls as well as the main loop, and
// survives resume. The CLI's result.usage only covers the current main loop.
type nativeTokenTotals struct {
	Fresh      int64  `json:"fresh"`
	CacheRead  int64  `json:"cacheRead"`
	CacheWrite int64  `json:"cacheWrite"`
	Output     int64  `json:"output"`
	Thinking   *int64 `json:"thinking,omitempty"`
}

func readNativeCumulative(raw json.RawMessage) *nativeTokenTotals {
	var models map[string]struct {
		InputTokens, OutputTokens, CacheReadInputTokens, CacheCreationInputTokens, ThinkingTokens *int64
	}
	if json.Unmarshal(raw, &models) != nil || len(models) == 0 {
		return nil
	}
	sum := nativeTokenTotals{Thinking: new(int64)}
	for _, m := range models {
		if m.InputTokens == nil || m.OutputTokens == nil || m.CacheReadInputTokens == nil || m.CacheCreationInputTokens == nil ||
			*m.InputTokens < 0 || *m.OutputTokens < 0 || *m.CacheReadInputTokens < 0 || *m.CacheCreationInputTokens < 0 {
			return nil
		}
		sum.Fresh += *m.InputTokens
		sum.Output += *m.OutputTokens
		sum.CacheRead += *m.CacheReadInputTokens
		sum.CacheWrite += *m.CacheCreationInputTokens
		if m.ThinkingTokens == nil || *m.ThinkingTokens < 0 {
			sum.Thinking = nil
		} else if sum.Thinking != nil {
			*sum.Thinking += *m.ThinkingTokens
		}
	}
	return &sum
}

func (n *nativeTokenTotals) decreasesFrom(before *nativeTokenTotals) bool {
	return n != nil && before != nil && (n.Fresh < before.Fresh || n.CacheRead < before.CacheRead ||
		n.CacheWrite < before.CacheWrite || n.Output < before.Output)
}

func nativeResultUsage(before, now *nativeTokenTotals, main conversation.TokenUsage, compacted bool) conversation.TokenUsage {
	if before == nil || now == nil {
		// Inherited accounting on a fork, older journals, missing telemetry
		// and a counter reset have no trustworthy cumulative delta. A compact
		// can report zero main-loop usage even when its summarizer was billed.
		if compacted {
			return conversation.TokenUsage{}
		}
		return main
	}
	read, write := now.CacheRead-before.CacheRead, now.CacheWrite-before.CacheWrite
	input, output := now.Fresh-before.Fresh+read+write, now.Output-before.Output
	u := conversation.TokenUsage{Input: &input, Output: &output, CacheRead: &read, CacheWrite: &write}
	if now.Thinking != nil && before.Thinking != nil && *now.Thinking >= *before.Thinking {
		delta := *now.Thinking - *before.Thinking
		u.Reasoning = &delta
	}
	return u
}
