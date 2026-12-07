package conversation

// ScopedRule is harness-authored context carried by a tool result. An empty
// body is a later-turn reminder referring to a full rule still in history.
type ScopedRule struct {
	Scope   string `json:"scope,omitempty"`
	Body    string `json:"body,omitempty"`
	Omitted bool   `json:"omitted,omitempty"`
}
