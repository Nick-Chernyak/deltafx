package conversation

// ContextLimitError means the provider explicitly rejected the input length.
// Auth failures, timeouts, rate limits and content filters take separate paths.
type ContextLimitError struct {
	Message     string
	ReplayBytes int // encrypted reasoning actually included in the rejected request
}

func (e *ContextLimitError) Error() string { return "model context limit: " + e.Message }

type IncompleteError struct{ Reason string }

func (e *IncompleteError) Error() string { return "model response incomplete: " + e.Reason }
