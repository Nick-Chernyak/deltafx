package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"deltafx/internal/conversation"
	"deltafx/internal/hooks"
	"deltafx/internal/providers"
)

type nativeTurnState struct {
	stream    strings.Builder
	displayID string
	saved     int
	lastSave  time.Time
	compacted bool
	stops     int
}

func (c *Client) nativeTurn(ctx context.Context, p *nativeRuntime, q *SteeringQueue, manual bool) (string, error) {
	t := nativeTurnState{displayID: nativeUUID()}
	defer func() {
		if t.saved < t.stream.Len() {
			_ = appendJournalDraft(&c.j, t.stream.String()[t.saved:])
		}
	}()
	var latestSteer, awaitingReplay string
	if !manual && len(c.j.Native.PendingInputs) > 0 {
		awaitingReplay = c.j.Native.PendingInputs[len(c.j.Native.PendingInputs)-1]
	}
	var wake <-chan struct{}
	if awaitingReplay == "" {
		wake = q.notifications()
	}
	sendSteer := func() (bool, error) {
		next, id, err := c.nativeSteer(ctx, p, q)
		if err != nil || id == "" {
			return false, err
		}
		ctx, latestSteer, awaitingReplay = next, id, id
		wake = nil // preserve input order while this priority message is in flight
		return true, nil
	}
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-p.done:
			if p.err != nil {
				return "", p.err
			}
			return "", errors.New("Claude Code exited before the end of the turn")
		case <-wake:
			if _, err := sendSteer(); err != nil {
				return "", err
			}
		case req := <-p.tools.calls:
			if err := p.tools.execute(ctx, req, q); err != nil {
				if errors.Is(err, errNativeToolStop) {
					c.closeNative()
					return "Stopped by dfx hook.", nil
				}
				return "", err
			}
		case pkt := <-p.events:
			var answer nativeAnswer
			switch {
			case pkt.call != nil:
				// Claude sends only permission prompts that reached its host.
				// DFX-owned MCP calls run their own admission inside execute().
				wait, finish := q.interruptible(ctx)
				wait, cancel := context.WithCancel(wait)
				stop := context.AfterFunc(pkt.ctx, cancel)
				admission := &callAdmission{}
				if pkt.call.Name == "ExitPlanMode" {
					admission.promptContext = c.nativePlanPreview()
				}
				answer.err = c.approveTool(wait, *pkt.call, hooks.Ask, true, admission)
				stop()
				cancel()
				finish()
			case pkt.hook != "":
				answer.output, answer.err = c.nativeHook(ctx, p, &t, pkt.hook, pkt.fields)
			case pkt.event != nil:
				e := *pkt.event
				answer.err = c.recordNativeEvent(ctx, &t, e, manual)
				pkt.reply <- answer
				if answer.err != nil {
					return "", answer.err
				}
				if awaitingReplay != "" && (!slices.Contains(c.j.Native.PendingInputs, awaitingReplay) ||
					latestSteer == "" && (e.Kind == "assistant" || e.Kind == "delta")) {
					awaitingReplay = ""
					wake = q.notifications()
				}
				if e.Kind == "result" {
					// A priority-now input can finish the previous generation
					// before Claude starts answering the correction. Its stale
					// result still contributes usage but cannot finish this turn.
					if latestSteer != "" {
						ids := nativeResultUsers(e.Raw)
						if len(ids) != 0 && !slices.Contains(ids, latestSteer) {
							continue
						}
						if len(ids) == 0 && !e.IsError && slices.Contains(c.j.Native.PendingInputs, latestSteer) {
							continue // older CLI: wait for the user replay + following result
						}
					}
					if e.IsError {
						return "", fmt.Errorf("Claude Code: %s", e.Text)
					}
					if manual && t.compacted {
						return "Claude compacted the conversation. Full dfx history is available.", nil
					}
					if !manual && !q.closeIfIdle() {
						applied, err := sendSteer()
						if err != nil {
							return "", err
						}
						if applied {
							continue
						}
						// An attachment or a bound skill needs a new user turn.
						// Leave that input and its successors for CloseAndDrain.
					}
					return e.Text, nil
				}
				continue
			}
			pkt.reply <- answer
		}
	}
}

func nativeResultUsers(raw json.RawMessage) []string {
	var receipt struct {
		User  string   `json:"user_message_uuid"`
		Users []string `json:"user_message_uuids"`
	}
	_ = json.Unmarshal(raw, &receipt)
	if receipt.User != "" && !slices.Contains(receipt.Users, receipt.User) {
		return append(receipt.Users, receipt.User)
	}
	return receipt.Users
}

func (c *Client) recordNativeEvent(ctx context.Context, t *nativeTurnState, e providers.NativeEvent, manual bool) error {
	n := c.j.Native
	if e.SessionID != "" && e.SessionID != n.SessionID {
		return errors.New("Claude returned an event for a different session")
	}
	switch e.Kind {
	case "init":
		if e.Model != "" {
			c.emit(Event{Kind: "model", Text: e.Model, Status: c.j.Effort})
		}
		n.Started = true
		return saveJournal(&c.j)
	case "user":
		if e.MessageID != "" {
			c.ackNativeInput(e.MessageID)
			n.LastMessageID = e.MessageID
			return saveJournal(&c.j)
		}
	case "delta":
		if manual {
			return nil
		}
		c.emit(Event{Kind: "text", MessageID: t.displayID, Text: e.Text})
		t.stream.WriteString(e.Text)
		if t.stream.Len()-t.saved >= 8192 || time.Since(t.lastSave) > time.Second {
			if err := appendJournalDraft(&c.j, t.stream.String()[t.saved:]); err != nil {
				return err
			}
			t.saved, t.lastSave = t.stream.Len(), time.Now()
		}
	case "thinking":
		if e.Text != "" {
			c.emit(Event{Kind: "thought", MessageID: "thought-" + t.displayID, Text: e.Text})
		}
	case "assistant":
		if e.MessageID != "" {
			n.LastMessageID = e.MessageID
		}
		msg := conversation.Message{Role: "assistant", Text: e.Text, NativeMessageID: e.MessageID}
		for _, call := range e.Reply.Calls {
			if strings.HasPrefix(call.Name, "mcp__dfx__") {
				continue
			}
			msg.Calls = append(msg.Calls, call)
			c.emit(toolStarted(call))
		}
		if !manual && (msg.Text != "" || len(msg.Calls) > 0) {
			if err := c.add(msg); err != nil {
				return err
			}
			c.finishText(t.displayID, msg.Text, t.stream.String())
		} else if err := saveJournal(&c.j); err != nil {
			return err
		}
		t.stream.Reset()
		t.saved, t.displayID = 0, nativeUUID()
	case "tool_result":
		if e.MessageID != "" {
			n.LastMessageID = e.MessageID
		}
		// Native tool events and MCP acknowledgements share the same stream.
		// MCP already persisted its rich result and undo record in Go.
		if strings.HasPrefix(e.Call.Name, "mcp__dfx__") || nativeToolResultExists(c.j.Messages, e.Call.ID) {
			return saveJournal(&c.j)
		}
		status := "finished"
		if e.IsError {
			status = "failed"
		}
		msg := conversation.Message{Role: "tool", CallID: e.Call.ID, Name: e.Call.Name, Text: e.Text, Outcome: status, NativeMessageID: e.MessageID}
		if err := c.add(msg); err != nil {
			return err
		}
		c.emit(Event{Kind: "tool", ToolID: msg.CallID, ToolName: msg.Name, Text: msg.Text, Status: status})
	case "compact":
		t.compacted = true
		n.CompactedThrough = len(c.j.Messages)
		if e.MessageID != "" {
			n.LastMessageID = e.MessageID
		}
		c.emit(Event{Kind: "notice", Text: "Claude compacted the active context. DFX history is available in F7."})
		return saveJournal(&c.j)
	case "result":
		for _, id := range nativeResultUsers(e.Raw) {
			c.ackNativeInput(id)
		}
		outcome := "completed"
		if e.IsError {
			outcome = "failed"
		}
		purpose := "turn"
		if manual {
			purpose = "native compact"
		}
		var usage struct {
			Steps     *int            `json:"num_turns"`
			AllModels json.RawMessage `json:"modelUsage"`
		}
		_ = json.Unmarshal(e.Raw, &usage)
		before := n.UsageBaseline
		n.UsageBaseline = readNativeCumulative(usage.AllModels)
		// A crash can emit all-zero counters before a resumed process
		// restores the real totals. Do not retain that zero as a baseline.
		if n.UsageBaseline.decreasesFrom(before) || (e.IsError && before == nil) {
			n.UsageBaseline = nil
		}
		e.Reply.Usage = nativeResultUsage(before, n.UsageBaseline, e.Reply.Usage, t.compacted)
		mainOnly := !t.compacted && (before == nil || n.UsageBaseline == nil)
		err := c.storeUsage(purpose, outcome, conversation.Request{Provider: "claude", Model: c.j.Model, Effort: c.j.Effort}, e.Reply, true, usage.Steps, mainOnly)
		if err != nil {
			n.UsageBaseline = before
		}
		return err
	}
	return nil
}

func nativeToolResultExists(messages []conversation.Message, id string) bool {
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role == "tool" && m.CallID == id {
			return true
		}
		if m.StartsTurn() {
			break
		}
	}
	return false
}

func (c *Client) ackNativeInput(id string) {
	n := c.j.Native
	n.PendingInputs = slices.DeleteFunc(n.PendingInputs, func(other string) bool { return id == other })
}

func (c *Client) nativeHook(ctx context.Context, p *nativeRuntime, t *nativeTurnState, name string, fields map[string]any) (map[string]any, error) {
	tool, _ := fields["tool_name"].(string)
	if mode, ok := fields["permission_mode"].(string); ok {
		p.tools.plan = mode == "plan"
	}
	if strings.HasPrefix(tool, "mcp__dfx__") {
		return map[string]any{}, nil
	}
	if name == "PreToolUse" {
		allowed := false
		for _, spec := range nativeToolPolicy {
			if tool == spec.native && (spec.dfx == "" || c.allowsWorkerTool(spec.dfx)) {
				allowed = true
				break
			}
		}
		if !allowed || !c.nativeWorkerPathAllowed(tool, fields["tool_input"]) {
			return map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": name, "permissionDecision": "deny", "permissionDecisionReason": "Unavailable in this dfx chat or worker profile."}}, nil
		}
	}
	if name == "Stop" {
		last, _ := fields["last_assistant_message"].(string)
		if reason := c.stopContinuation(ctx, t.stops, last); reason != "" {
			t.stops++
			return map[string]any{"decision": "block", "reason": reason}, nil
		}
		return map[string]any{}, nil
	}
	out, err := c.dispatchHook(ctx, name, fields)
	if err != nil {
		return nil, err
	}
	if blocked := out.Blocked(); blocked != nil {
		return map[string]any{"decision": "block", "reason": blocked.Error()}, nil
	}
	specific := map[string]any{"hookEventName": name}
	if name == "PostToolUse" && tool == "EnterPlanMode" {
		out.Context = joinHookNotes(out.Context, "Present the proposed plan as assistant text before calling ExitPlanMode. The user reviews it in dfx.")
	}
	if out.Context != "" {
		specific["additionalContext"] = out.Context
	}
	if name == "PreToolUse" {
		// A DFX hook can tighten a native decision; Claude retains its own
		// permission policy for these tools.
		if out.Decision == hooks.Ask {
			specific["permissionDecision"] = "ask"
		}
		if len(out.Input) > 0 {
			var args map[string]any
			if err := json.Unmarshal(out.Input, &args); err != nil {
				return nil, err
			}
			if !c.nativeWorkerPathAllowed(tool, args) {
				return map[string]any{"decision": "block", "reason": "Rewritten path leaves the worker workspace."}, nil
			}
			specific["updatedInput"] = args
		}
	}
	if len(specific) == 1 {
		return map[string]any{}, nil
	}
	return map[string]any{"hookSpecificOutput": specific}, nil
}

// ExitPlanMode's wire arguments do not include the plan. Show the most
// recent assistant text preceding this request in the local approval UI.
func (c *Client) nativePlanPreview() string {
	for i := len(c.j.Messages) - 1; i >= 0; i-- {
		m := c.j.Messages[i]
		if m.Role == "assistant" && strings.TrimSpace(m.Text) != "" {
			return "Latest assistant message:\n" + m.Text
		}
		if m.StartsTurn() {
			break
		}
	}
	return "Claude is requesting permission to leave plan mode. This turn contains no plan text."
}

func (c *Client) nativeWorkerPathAllowed(tool string, input any) bool {
	if c.j.ParentID == "" {
		return true
	}
	var key, patternKey string
	switch tool {
	case "Read":
		key = "file_path"
	case "LSP":
		key = "filePath"
	case "Glob":
		key, patternKey = "path", "pattern"
	case "Grep":
		key, patternKey = "path", "glob" // Grep.pattern is a content regex
	default:
		return true
	}
	args, ok := input.(map[string]any)
	if !ok {
		return false
	}
	base, isString := args[key].(string)
	if _, present := args[key]; present && !isString {
		return false
	}
	if base == "" && patternKey == "" {
		return false
	}
	root, err := filepath.EvalSymlinks(c.j.Workspace)
	if err != nil {
		return false
	}
	if base == "" {
		base = root
	} else if !filepath.IsAbs(base) {
		if !filepath.IsLocal(base) || strings.HasPrefix(base, "~") {
			return false
		}
		base = filepath.Join(c.j.Workspace, base)
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, base)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	if patternKey == "" {
		return true
	}
	pattern, isString := args[patternKey].(string)
	if !isString {
		_, present := args[patternKey]
		return tool == "Grep" && !present
	}
	if tool == "Grep" && pattern == "" {
		return true
	}
	return nativeWorkerGlob(root, base, pattern)
}

// Brace and extglob choices must stay within one filename component. Limiting
// their alternatives to names prevents expansion into an absolute or parent
// path. Ordinary wildcard classes and extension choices remain available.
var nativeGlobChoices = regexp.MustCompile(`\{[\pL\pN_*?-]+(,[\pL\pN_*?-]+)+\}|[?*+@!]\([\pL\pN_*?-]+(\|[\pL\pN_*?-]+)*\)`)
var nativeGlobUnresolved = regexp.MustCompile(`[{}|]|[?*+@!]\(`)

func nativeWorkerGlob(root, base, pattern string) bool {
	pattern = strings.TrimLeft(filepath.ToSlash(pattern), "!")
	if !filepath.IsLocal(pattern) || strings.HasPrefix(pattern, "~") || strings.ContainsAny(pattern, ":\x00") {
		return false
	}
	// Check the existing literal prefix as well as the explicit search base:
	// a junction can appear before the first wildcard in a relative pattern.
	literal := true
	for _, part := range strings.Split(pattern, "/") {
		if strings.TrimRight(part, " ") == ".." {
			return false
		}
		choices := nativeGlobChoices.ReplaceAllString(part, "*")
		if nativeGlobUnresolved.MatchString(choices) {
			return false
		}
		if _, err := path.Match(choices, ""); err != nil {
			return false
		}
		if strings.ContainsAny(choices, "*?[") {
			literal = false
		}
		if literal {
			base = filepath.Join(base, part)
			resolved, err := filepath.EvalSymlinks(base)
			if errors.Is(err, os.ErrNotExist) {
				literal = false
			} else if err != nil {
				return false
			} else if rel, err := filepath.Rel(root, resolved); err != nil || !filepath.IsLocal(rel) {
				return false
			}
		}
	}
	return true
}
