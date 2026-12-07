package providers

import "deltafx/internal/conversation"

// Wire names differ across Responses, Chat Completions, and Messages.
// Pointers distinguish an observed zero from an unavailable measurement.
type wireUsage struct {
	Input             *int64           `json:"input_tokens"`
	Output            *int64           `json:"output_tokens"`
	Prompt            *int64           `json:"prompt_tokens"`
	Completion        *int64           `json:"completion_tokens"`
	CacheRead         *int64           `json:"cache_read_input_tokens"`
	CacheCreated      *int64           `json:"cache_creation_input_tokens"`
	InputDetails      cacheDetails     `json:"input_tokens_details"`
	PromptDetails     cacheDetails     `json:"prompt_tokens_details"`
	OutputDetails     reasoningDetails `json:"output_tokens_details"`
	CompletionDetails reasoningDetails `json:"completion_tokens_details"`
}

type cacheDetails struct {
	Read  *int64 `json:"cached_tokens"`
	Write *int64 `json:"cache_write_tokens"`
}

type reasoningDetails struct {
	Tokens *int64 `json:"reasoning_tokens"`
}

func nonnegative(n *int64) *int64 {
	if n != nil && *n < 0 {
		return nil
	}
	return n
}

func (u wireUsage) tokens(protocol string) conversation.TokenUsage {
	input, output, cache, reasoning := u.Input, u.Output, u.InputDetails, u.OutputDetails
	switch protocol {
	case "openai-chat-completions":
		input, output, cache, reasoning = u.Prompt, u.Completion, u.PromptDetails, u.CompletionDetails
	case "anthropic-messages":
		cache = cacheDetails{u.CacheRead, u.CacheCreated}
		// Anthropic counts fresh prompt tokens separately. Expose one total
		// with the same inclusive semantics as Responses.
		if input = nonnegative(input); input != nil {
			total := *input
			for _, n := range []*int64{cache.Read, cache.Write} {
				if n = nonnegative(n); n != nil {
					total += *n
				}
			}
			input = &total
		}
	}
	return conversation.TokenUsage{Input: nonnegative(input), Output: nonnegative(output), CacheRead: nonnegative(cache.Read), CacheWrite: nonnegative(cache.Write), Reasoning: nonnegative(reasoning.Tokens)}
}

func (u wireUsage) apply(reply *conversation.Reply, protocol string) {
	reply.Usage = u.tokens(protocol)
	if n := reply.Usage.Input; n != nil {
		reply.InputTokens = int(*n)
	}
}
