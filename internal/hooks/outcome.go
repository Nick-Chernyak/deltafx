package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type Decision uint8

const (
	Proceed Decision = iota
	Allow
	Ask
	Deny
)

func (d Decision) String() string {
	switch d {
	case Allow:
		return "allow"
	case Ask:
		return "ask"
	case Deny:
		return "deny"
	default:
		return "proceed"
	}
}

func (d Decision) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// Outcome is the merged response of all matching handlers, in config order.
// Pointers distinguish an intentional empty replacement from no replacement.
type Outcome struct {
	Decision                Decision
	Reason                  string
	Input                   json.RawMessage
	Prompt, Output          *string
	Context, Continue, Stop string
	Notices                 []string
	Retry                   bool
}

func (o Outcome) Blocked() error {
	if o.Stop != "" {
		return errors.New(o.Stop)
	}
	if o.Decision == Deny {
		return errors.New(orDefault(o.Reason, "blocked by a hook"))
	}
	return nil
}
func orDefault(s, fallback string) string {
	if s != "" {
		return s
	}
	return fallback
}

func limited(s string) string {
	const limit = 10000
	n := 0
	for i := range s {
		if n == limit {
			return s[:i]
		}
		n++
	}
	return s
}

func (o *Outcome) merge(next Outcome) {
	if next.Decision > o.Decision {
		o.Decision, o.Reason = next.Decision, limited(next.Reason)
	}
	if o.Input == nil {
		o.Input = next.Input
	}
	if o.Prompt == nil {
		o.Prompt = next.Prompt
	}
	if o.Output == nil {
		o.Output = next.Output
	}
	if o.Decision == Deny {
		o.Input = nil
		o.Prompt = nil
	}
	if o.Stop == "" {
		o.Stop = limited(next.Stop)
	}
	if o.Continue == "" {
		o.Continue = limited(next.Continue)
	}
	if next.Context != "" {
		if o.Context != "" {
			o.Context += "\n\n"
		}
		o.Context += limited(next.Context)
	}
	for _, n := range next.Notices {
		o.Notices = append(o.Notices, limited(n))
	}
	o.Retry = o.Retry || next.Retry
}

func canDeny(event string) bool {
	switch event {
	case "UserPromptSubmit", "PreToolUse", "PermissionRequest", "InstructionsLoaded", "PreCompact", "ConfigChange", "PreModelSwitch":
		return true
	}
	return false
}
func onBlock(event, reason string) (o Outcome) {
	switch event {
	case "Stop", "SubagentStop":
		o.Continue = orDefault(reason, "A Stop hook asked fx to keep going.")
	case "PostToolBatch":
		o.Stop = orDefault(reason, "A hook stopped the turn.")
	case "PostToolUse", "PostToolUseFailure":
		o.Context = reason
	default:
		if canDeny(event) {
			o.Decision, o.Reason = Deny, orDefault(reason, "blocked by a hook")
		} else if reason != "" {
			o.Notices = []string{reason}
		}
	}
	return
}

func parseOutput(event string, raw []byte) (Outcome, error) {
	raw = bytes.TrimSpace(raw)
	var out Outcome
	if len(raw) == 0 {
		return out, nil
	}
	if raw[0] != '{' {
		switch event {
		case "SessionStart", "UserPromptSubmit", "PostModelSwitch", "PreCompact":
			out.Context = string(raw)
		}
		return out, nil
	}
	var data struct {
		Decision, Reason, StopReason, SystemMessage string
		Continue                                    *bool
		HookSpecificOutput                          struct {
			HookEventName, PermissionDecision, PermissionDecisionReason, AdditionalContext string
			Decision                                                                       *struct{ Behavior, Message string }
			UpdatedPrompt                                                                  *string
			UpdatedInput, UpdatedToolOutput, UpdatedMCPToolOutput                          json.RawMessage
			Retry                                                                          bool
		}
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return out, fmt.Errorf("invalid hook output: %w", err)
	}
	h := data.HookSpecificOutput
	if h.HookEventName != "" && h.HookEventName != event {
		return out, errors.New("hook output names a different event")
	}
	if data.Decision == "block" && event != "PermissionRequest" {
		out = onBlock(event, data.Reason)
	}
	if data.Decision == "approve" && event == "PreToolUse" {
		out.Decision = Allow
	}
	if data.SystemMessage != "" {
		out.Notices = append(out.Notices, data.SystemMessage)
	}
	if data.Continue != nil && !*data.Continue {
		switch event {
		case "UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure", "PostToolBatch":
			out.Stop = orDefault(data.StopReason, "A hook stopped the turn.")
		}
	}
	switch event {
	case "PreToolUse", "PreModelSwitch":
		switch h.PermissionDecision {
		case "":
		case "defer":
			out.Decision = Proceed
		case "allow":
			if event == "PreToolUse" {
				out.Decision = Allow
			}
		case "ask":
			if event == "PreToolUse" {
				out.Decision = Ask
			}
		case "deny":
			out.Decision = Deny
		default:
			return Outcome{}, errors.New("invalid permissionDecision")
		}
		if h.PermissionDecisionReason != "" {
			out.Reason = h.PermissionDecisionReason
		}
		if event == "PreToolUse" {
			if len(h.UpdatedInput) > 0 && h.UpdatedInput[0] != '{' {
				return Outcome{}, errors.New("updatedInput must be a JSON object")
			}
			if tooDeep(h.UpdatedInput, 256) {
				return Outcome{}, errors.New("updatedInput nests too deeply")
			}
			out.Input = h.UpdatedInput
			out.Context = h.AdditionalContext
		}
	case "PermissionRequest":
		if h.Decision != nil {
			switch h.Decision.Behavior {
			case "allow":
				out.Decision = Allow
			case "deny":
				out.Decision = Deny
			default:
				return Outcome{}, errors.New("permission decision.behavior must be allow or deny")
			}
			out.Reason = h.Decision.Message
		} else if h.PermissionDecision == "deny" {
			out.Decision, out.Reason = Deny, h.PermissionDecisionReason
		} // Existing Δf deny rules keep working.
	case "PermissionDenied":
		out.Retry = h.Retry
	case "UserPromptSubmit":
		out.Prompt = h.UpdatedPrompt
		out.Context = h.AdditionalContext
	case "Stop", "SubagentStop":
		if out.Continue == "" {
			out.Continue = h.AdditionalContext
		}
	case "PostToolUse":
		replacement := h.UpdatedToolOutput
		if replacement == nil {
			replacement = h.UpdatedMCPToolOutput
		}
		if replacement != nil {
			if tooDeep(replacement, 256) {
				return Outcome{}, errors.New("updatedToolOutput nests too deeply")
			}
			text := string(replacement)
			if len(replacement) > 0 && replacement[0] == '"' {
				if err := json.Unmarshal(replacement, &text); err != nil {
					return Outcome{}, err
				}
			}
			out.Output = &text
		}
		if h.AdditionalContext != "" {
			out.Context = h.AdditionalContext
		}
	case "PostToolUseFailure", "PostToolBatch", "SessionStart", "SubagentStart", "PreCompact", "PostModelSwitch":
		if h.AdditionalContext != "" {
			out.Context = h.AdditionalContext
		}
	}
	return out, nil
}

// The raw field has already been validated by json.Unmarshal. Track nesting
// without decoding attacker-sized arrays or counting delimiters inside strings.
func tooDeep(raw []byte, maxDepth int) bool {
	depth := 0
	quoted, escaped := false, false
	for _, b := range raw {
		if quoted {
			if escaped {
				escaped = false
			} else if b == 0x5c {
				escaped = true
			} else if b == '"' {
				quoted = false
			}
			continue
		}
		switch b {
		case '"':
			quoted = true
		case '[', '{':
			depth++
			if depth > maxDepth {
				return true
			}
		case ']', '}':
			depth--
		}
	}
	return false
}

func missingScript(text string) bool {
	return strings.Contains(text, "No such file") || strings.Contains(text, "Can't open") || strings.Contains(text, "CommandNotFoundException")
}
