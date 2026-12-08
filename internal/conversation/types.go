// Package conversation contains the model-facing contract of the Go harness.
package conversation

import "encoding/json"

type Image struct {
	Data string `json:"data"`
	MIME string `json:"mime"`
	Name string `json:"name,omitempty"`
}
type Call struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}
type Tool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
}

// ToolReview is the admission decision kept locally with the tool result.
type ToolReview struct {
	Input  json.RawMessage `json:"input,omitempty"`
	Status string          `json:"status"`
	Text   string          `json:"text,omitempty"`
}

// ProviderReplay holds the non-display state needed to continue a stateless
// Responses conversation. Text and call arguments live once in Message.
type ProviderReplay struct {
	Provider string       `json:"provider"`
	Model    string       `json:"model"`
	Prefix   string       `json:"prefix"`
	Parts    []ReplayPart `json:"parts"`
}

type ReplayPart struct {
	Type             string `json:"type"`
	ID               string `json:"id,omitempty"`
	EncryptedContent string `json:"encrypted_content,omitempty"`
	Phase            string `json:"phase,omitempty"`
	TextBytes        int    `json:"text_bytes,omitempty"`
}

type Message struct {
	// NativeBefore is the retained provider entry before a user turn.
	// NativeMessageID identifies an acknowledged provider transcript entry.
	NativeBefore    string          `json:"nativeBefore,omitempty"`
	NativeMessageID string          `json:"nativeMessageId,omitempty"`
	InputID         string          `json:"inputId,omitempty"`
	ScopedRules     []ScopedRule    `json:"scopedRules,omitempty"`
	ProviderReplay  *ProviderReplay `json:"providerReplay,omitempty"`
	Review          *ToolReview     `json:"review,omitempty"`
	ModelText       *string         `json:"modelText,omitempty"`
	SavedOutput     string          `json:"savedOutput,omitempty"`
	Recovery        bool            `json:"recovery,omitempty"`
	Steering        bool            `json:"steering,omitempty"`
	Outcome         string          `json:"outcome,omitempty"`
	Role            string          `json:"role"`
	Text            string          `json:"text,omitempty"`
	Images          []Image         `json:"images,omitempty"`
	Calls           []Call          `json:"calls,omitempty"`
	CallID          string          `json:"callId,omitempty"`
	Name            string          `json:"name,omitempty"`
	// ReportIDs identifies the published subsession notes carried by this user input.
	ReportIDs []string `json:"reportIds,omitempty"`
}

func (m Message) StartsTurn() bool {
	return m.Role == "user" && !m.Recovery && !m.Steering
}

type Request struct {
	Provider, Model, Effort, System string
	Messages                        []Message
	Tools                           []Tool
}
type Reply struct {
	Usage                      TokenUsage
	ProviderReplay             *ProviderReplay
	InputTokens, ContextWindow int
	Model, Effort              string
	Text                       string
	FinalText                  bool // An explicitly empty final text also supersedes a streamed preview.
	Calls                      []Call
}
