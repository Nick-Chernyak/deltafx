// Package engine owns the conversation, model/tool loop and permissions in Go.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"deltafx/internal/conversation"
	"deltafx/internal/mcp"
	"deltafx/internal/providers"
	"deltafx/internal/skills"
	"deltafx/internal/terminal"
)

type Image = conversation.Image
type Option struct{ ID, Name, Kind string }
type Event struct {
	Questions                                        []Question
	Kind, Text, MessageID, ToolID, Status, RequestID string
	Options                                          []Option
}
type completion func(context.Context, conversation.Request, func(string)) (conversation.Reply, error)
type Client struct {
	closeOnce   sync.Once
	monitors    monitorGroup
	interactive bool
	question    *pendingQuestion
	children    childSet
	terminals   terminal.Set
	ID          string
	mu          sync.Mutex
	lock        *os.File
	j           journal
	emit        func(Event)
	complete    completion
	cancel      context.CancelFunc
	done        chan struct{}
	askID       string
	decision    chan string
	canRemember bool
	closed      bool
}

func Open(ctx context.Context, provider, workspace, id string, emit func(Event)) (*Client, error) {
	if provider != "claude" && provider != "codex" {
		return nil, errors.New("unknown provider")
	}
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	interactive := emit != nil
	if emit == nil {
		emit = func(Event) {}
	}
	fresh := id == ""
	if fresh {
		id = makeID()
	}
	lock, err := lockJournal(id)
	if err != nil {
		return nil, err
	}
	c := &Client{interactive: interactive, ID: id, lock: lock, emit: emit, complete: providers.Complete}
	if fresh {
		c.j = journal{Summary: Summary{ID: id, Workspace: abs, Provider: provider, Title: "New chat"}, Version: 1, Mode: "ask"}
		err = saveJournal(&c.j)
	} else {
		c.j, err = readJournal(id)
		if err == nil && (!strings.EqualFold(abs, c.j.Workspace) || provider != c.j.Provider) {
			err = errors.New("selected provider or workspace differs from the saved chat")
		}
	}
	if err != nil {
		lock.Close()
		return nil, err
	}
	if err := c.settleChange(); err != nil {
		emit(Event{Kind: "notice", Text: "A file change needs attention. Retry /undo after resolving: " + err.Error()})
	}
	// A process may have exited after saving a proposed tool call. Do not retry
	// side effects on resume; record an unknown outcome for each missing result.
	pending := map[string]conversation.Call{}
	for _, m := range c.j.Messages {
		for _, call := range m.Calls {
			pending[call.ID] = call
		}
		if m.Role == "tool" {
			delete(pending, m.CallID)
		}
	}
	if len(pending) > 0 {
		for _, call := range pending {
			c.j.Messages = append(c.j.Messages, conversation.Message{Role: "tool", CallID: call.ID, Name: call.Name, Outcome: "cancelled", Text: "Interrupted before the result was saved. Inspect the workspace before retrying."})
		}
		if err := saveJournal(&c.j); err != nil {
			lock.Close()
			return nil, err
		}
	}
	c.restoreChildren()
	for i, m := range c.j.Messages {
		msgID := fmt.Sprint(i)
		switch m.Role {
		case "user":
			if m.Recovery {
				continue
			}
			text := m.Text
			if len(m.Images) > 0 {
				text += fmt.Sprintf("  [%d image(s)]", len(m.Images))
			}
			emit(Event{Kind: "user", Text: text, MessageID: msgID})
		case "assistant":
			if m.Text != "" {
				emit(Event{Kind: "text", Text: m.Text, MessageID: msgID})
			}
			for _, call := range m.Calls {
				emit(Event{Kind: "tool", Text: actionLabel(call), ToolID: call.ID, Status: "running"})
			}
		case "tool":
			status := m.Outcome
			if status == "" {
				status = "finished"
			}
			emit(Event{Kind: "tool", Text: m.Text, ToolID: m.CallID, Status: status})
		}
	}
	source := "resume"
	if fresh {
		source = "startup"
	}
	c.observeHook(ctx, "SessionStart", map[string]any{"source": source})
	return c, nil
}
func (c *Client) Close() { c.closeOnce.Do(c.close) }

func (c *Client) close() {
	c.mu.Lock()
	c.closed = true
	if c.cancel != nil {
		c.cancel()
	}
	done := c.done
	c.mu.Unlock()
	if done != nil {
		<-done
	}
	c.stopChildren()
	c.terminals.Close()
	c.stopMonitors()
	c.closingHook("SessionEnd", map[string]any{"reason": "exit"})
	if err := c.collectMonitorReports(); err != nil {
		c.emit(Event{Kind: "notice", Text: "Save monitor output: " + err.Error()})
	}
	c.mu.Lock()
	if c.lock != nil {
		c.lock.Close()
		c.lock = nil
	}
	c.mu.Unlock()
}
func (c *Client) Answer(id, option string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if q := c.question; q != nil && q.id == id {
		if err := q.answer(option); err != nil {
			return err
		}
		c.question = nil
		return nil
	}
	if c.askID != id || c.decision == nil {
		return errors.New("permission request is no longer active")
	}
	if option != "" && option != "allow" && option != "deny" && !(option == "allow-workspace" && c.canRemember) {
		return errors.New("unknown decision")
	}
	c.decision <- option
	c.decision = nil
	c.askID = ""
	return nil
}
func (c *Client) approve(ctx context.Context, call conversation.Call) error {
	scope, err := allowScope(c.j.Workspace)
	var rule allowRule
	if err == nil {
		rule, err = exactRule(scope, call)
	}
	canRemember := err == nil
	if canRemember {
		allowed, readErr := isAllowed(rule)
		if readErr != nil {
			canRemember = false
			c.emit(Event{Kind: "notice", Text: "Saved approvals unavailable: " + readErr.Error()})
		} else if allowed {
			return ctx.Err()
		}
	}
	hookInput := map[string]any{"tool_name": call.Name, "tool_use_id": call.ID, "tool_input": call.Arguments}
	if err := c.runHook(ctx, "PermissionRequest", hookInput); err != nil {
		c.observeHook(ctx, "PermissionDenied", hookInput)
		return err
	}
	reply := make(chan string, 1)
	id := makeID()
	c.mu.Lock()
	c.askID, c.decision, c.canRemember = id, reply, canRemember
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.askID == id {
			c.askID, c.decision, c.canRemember = "", nil, false
		}
		c.mu.Unlock()
	}()
	options := []Option{{"allow", "Allow once", "allow_once"}, {"deny", "Deny", "reject_once"}}
	if canRemember {
		options = append(options, Option{"allow-workspace", "Always - exact in workspace", "allow_always"})
	}
	c.observeHook(ctx, "Notification", map[string]any{"notification_type": "permission_prompt", "message": actionLabel(call)})
	c.emit(Event{Kind: "permission", ToolID: call.ID, RequestID: id, Text: actionLabel(call) + "\n" + call.Name + " " + string(call.Arguments), Options: options})
	select {
	case decision := <-reply:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch decision {
		case "allow":
			return nil
		case "allow-workspace":
			return remember(rule)
		default:
			c.observeHook(ctx, "PermissionDenied", hookInput)
			return errors.New("user denied tool call")
		}
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) add(m conversation.Message) error {
	c.j.Messages = append(c.j.Messages, m)
	if err := saveJournal(&c.j); err != nil {
		c.j.Messages = c.j.Messages[:len(c.j.Messages)-1]
		return err
	}
	return nil
}

func workspaceInstructions(dir string) string {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ""
	}
	defer root.Close()
	f, err := root.Open("AGENTS.md")
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 32769))
	if err != nil || len(b) > 32768 || !utf8.Valid(b) {
		return ""
	}
	return "\nWorkspace instructions (AGENTS.md):\n" + string(b)
}
func (c *Client) beginOperation(parent context.Context) (context.Context, func(), error) {
	ctx, cancel := context.WithCancel(parent)
	c.mu.Lock()
	if c.closed || c.done != nil {
		c.mu.Unlock()
		cancel()
		return nil, nil, errors.New("chat is busy or closed")
	}
	done := make(chan struct{})
	c.done, c.cancel = done, cancel
	c.mu.Unlock()
	finish := func() {
		cancel()
		c.mu.Lock()
		c.done, c.cancel, c.decision = nil, nil, nil
		c.askID = ""
		close(done)
		c.mu.Unlock()
	}
	return ctx, finish, nil
}

func (c *Client) Prompt(parent context.Context, text string, images []Image) (turnErr error) {
	if strings.TrimSpace(text) == "" && len(images) == 0 {
		return errors.New("empty message")
	}
	ctx, finish, err := c.beginOperation(parent)
	if err != nil {
		return err
	}
	defer finish()
	defer func() {
		if ctx.Err() != nil {
			c.closingHook("Interrupt", nil)
		} else if turnErr != nil {
			c.observeHook(ctx, "StopFailure", map[string]any{"error": turnErr.Error()})
		}
	}()
	if err := c.runHook(ctx, "UserPromptSubmit", map[string]any{"prompt": text}); err != nil {
		return err
	}
	if err := c.prepareContext(ctx); err != nil {
		return fmt.Errorf("prepare conversation context: %w", err)
	}
	catalog, err := skills.ForWorkspace(c.j.Workspace)
	if err != nil {
		return err
	}
	skillText, notices, err := catalog.PromptContext(text)
	if err != nil {
		return err
	}
	for _, n := range notices {
		c.emit(Event{Kind: "notice", Text: n})
	}
	tools := builtins()
	if c.j.ParentID == "" {
		tools = append(tools, subagentTool())
	}
	if c.j.Mode == "read-only" || c.j.ParentID != "" {
		filtered := tools[:0]
		for _, t := range tools {
			if !needsReview(t.Name) && (c.j.ParentID == "" || workerMayUse(t.Name)) {
				filtered = append(filtered, t)
			}
		}
		tools = filtered
	} else {
		mt, err := mcp.Tools(ctx, c.j.Workspace)
		if err != nil {
			c.emit(Event{Kind: "notice", Text: "MCP: " + err.Error()})
		}
		for _, t := range mt {
			tools = append(tools, conversation.Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema})
		}
	}
	known := map[string]bool{"list_files": true, "run_command": true}
	for _, t := range tools {
		known[t.Name] = true
	}
	instructions := workspaceInstructions(c.j.Workspace)
	if instructions != "" {
		if err := c.runHook(ctx, "InstructionsLoaded", map[string]any{"load_reason": "session_start", "file_path": filepath.Join(c.j.Workspace, "AGENTS.md")}); err != nil {
			return err
		}
	}

	if err := c.add(conversation.Message{Role: "user", Text: text, Images: images}); err != nil {
		return err
	}
	silentSteps := 0
	nudged := false
	for step := 0; step < 40; step++ {
		if err := c.collectMonitorReports(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := c.collectReports(ctx); err != nil {
			return err
		}
		if !known["read_tool_result"] && c.j.ParentID == "" && c.j.needsRecall() {
			tools = append(tools, recallTool())
			known["read_tool_result"] = true
		}
		holdOutput := c.hasUnreportedWorkers()
		msgID := fmt.Sprint(len(c.j.Messages))
		var streamed strings.Builder
		system := systemPrompt + runtimeContext(c.j.Workspace, c.j.Mode) + instructions + "\n" + skillText
		c.observeHook(ctx, "PreModelRequest", map[string]any{"provider": c.j.Provider, "model": c.j.Model})
		reply, err := c.complete(ctx, conversation.Request{Provider: c.j.Provider, Model: c.j.Model, Effort: c.j.Effort, System: system, Tools: tools, Messages: c.j.modelHistory()}, func(delta string) {
			streamed.WriteString(delta)
			if !holdOutput {
				c.emit(Event{Kind: "text", MessageID: msgID, Text: delta})
			}
		})
		c.observeHook(ctx, "PostModelRequest", map[string]any{"provider": c.j.Provider, "model": reply.Model, "success": err == nil})
		if err != nil {
			return err
		}
		if reply.Text == "" {
			reply.Text = streamed.String()
		}
		if reply.Model != "" {
			c.emit(Event{Kind: "model", Text: reply.Model, Status: reply.Effort})
		}
		if len(reply.Calls) > 32 {
			return errors.New("provider returned too many tool calls")
		}
		for i := range reply.Calls {
			if reply.Calls[i].ID == "" {
				reply.Calls[i].ID = makeID()
			}
		}
		if strings.TrimSpace(reply.Text) == "" && len(reply.Calls) == 0 {
			if nudged {
				return errors.New("provider returned two empty replies")
			}
			nudge := "Your last reply had no text and no tool call. Continue the task: call the next tool you need, or give your final answer."
			if silentSteps >= 2 {
				nudge = "Summarize what you just did."
			}
			if err := c.add(conversation.Message{Role: "user", Recovery: true, Text: nudge}); err != nil {
				return err
			}
			nudged = true
			continue
		}
		nudged = false
		if strings.TrimSpace(reply.Text) == "" {
			silentSteps++
		} else {
			silentSteps = 0
		}
		if holdOutput && len(reply.Calls) == 0 {
			if err := c.waitChildren(ctx, ""); err != nil {
				return err
			}
			delivered, err := c.collectReports(ctx)
			if err != nil {
				return err
			}
			if delivered {
				continue
			}
		}
		if err := c.add(conversation.Message{Role: "assistant", Text: reply.Text, Calls: reply.Calls}); err != nil {
			return err
		}
		if reply.Text != "" && (streamed.Len() == 0 || holdOutput) {
			c.emit(Event{Kind: "text", Text: reply.Text, MessageID: msgID})
		}
		if len(reply.Calls) == 0 {
			c.observeHook(ctx, "Stop", map[string]any{"last_assistant_message": reply.Text})
			if c.j.Title == "New chat" {
				c.j.Title = clampText(strings.Join(strings.Fields(text), " "), 54)
				if c.j.Title == "" {
					c.j.Title = "Image chat"
				}
				return saveJournal(&c.j)
			}
			return nil
		}
		for _, call := range reply.Calls {
			c.emit(Event{Kind: "tool", ToolID: call.ID, Text: actionLabel(call), Status: "running"})
			output, toolErr := c.performTool(ctx, call, known, tools)
			result := output.text
			status := "finished"
			if toolErr != nil {
				status = "failed"
				result = strings.TrimSpace(result + "\n" + toolErr.Error())
			}
			saved := ""
			if len(result) > 48<<10 {
				saved = clampText(result, 256<<10)
				result = clampText(result, 48<<10) + fmt.Sprintf("\n[read_tool_result handle T%d]", len(c.j.Messages)+1)
			}
			if err := c.add(conversation.Message{Role: "tool", Name: call.Name, CallID: call.ID, Outcome: status, Text: result, SavedOutput: saved, Images: output.images}); err != nil {
				return err
			}
			c.emit(Event{Kind: "tool", ToolID: call.ID, Text: result, Status: status})
		}
		c.observeHook(ctx, "PostToolBatch", map[string]any{"tool_count": len(reply.Calls)})
	}
	return errors.New("stopped after 40 model steps; inspect the chat before continuing")
}
func (c *Client) Rename(title string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done != nil {
		return errors.New("chat is busy")
	}
	title = strings.TrimSpace(title)
	if title == "" || len([]rune(title)) > 160 {
		return errors.New("choose a title of 1–160 characters")
	}
	c.j.Title = title
	return saveJournal(&c.j)
}
func (c *Client) Fork() (Summary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done != nil {
		return Summary{}, errors.New("chat is busy")
	}
	j := c.j
	j.ID = makeID()
	j.Changes = nil
	j.Children = nil
	j.ParentID, j.AgentName, j.AgentStatus, j.AgentResult, j.AgentCallID = "", "", "", "", ""
	j.Title = clampText("Fork · "+j.Title, 160)
	err := saveJournal(&j)
	return j.Summary, err
}
func (c *Client) Stats() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done != nil {
		return "Turn in progress."
	}
	var turns, calls, pics int
	for _, m := range c.j.Messages {
		if m.Role == "user" && !m.Recovery {
			turns++
		}
		calls += len(m.Calls)
		pics += len(m.Images)
	}
	return fmt.Sprintf("%d user turns · %d tool calls · %d images", turns, calls, pics)
}
