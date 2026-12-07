package conversation

// TokenUsage holds reported counts for one provider request. Input includes
// cache reads and writes, and Output includes reasoning. A nil counter means
// the provider did not report it.
type TokenUsage struct {
	Input      *int64 `json:"input_tokens,omitempty"`
	Output     *int64 `json:"output_tokens,omitempty"`
	CacheRead  *int64 `json:"cache_read_tokens,omitempty"`
	CacheWrite *int64 `json:"cache_write_tokens,omitempty"`
	Reasoning  *int64 `json:"reasoning_tokens,omitempty"`
}
