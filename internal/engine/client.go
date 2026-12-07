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
)

type Image = conversation.Image
type Option struct{ ID, Name, Kind string }
type Event struct {
	Kind, Text, MessageID, ToolID, Status, RequestID string
	Options                                          []Option
}
type completion func(context.Context, conversation.Request, func(string)) (conversation.Reply, error)
type Client struct {
	ID       string
	mu       sync.Mutex
	lock     *os.File
	j        journal
	emit     func(Event)
	complete completion
	cancel   context.CancelFunc
	done     chan struct{}
	askID    string
	decision chan bool
	closed   bool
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
	c := &Client{ID: id, lock: lock, emit: emit, complete: providers.Complete}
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
	for i, m := range c.j.Messages {
		msgID := fmt.Sprint(i)
		switch m.Role {
		case "user":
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
	return c, nil
}
func (c *Client) Close() {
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
	if c.askID != id || c.decision == nil {
		return errors.New("permission request is no longer active")
	}
	if option != "" && option != "allow" && option != "deny" {
		return errors.New("unknown decision")
	}
	c.decision <- option == "allow"
	c.decision = nil
	c.askID = ""
	return nil
}
func (c *Client) approve(ctx context.Context, call conversation.Call) error {
	reply := make(chan bool, 1)
	id := makeID()
	c.mu.Lock()
	c.askID, c.decision = id, reply
	c.mu.Unlock()
	c.emit(Event{Kind: "permission", ToolID: call.ID, RequestID: id, Text: actionLabel(call) + "\n" + string(call.Arguments), Options: []Option{{"allow", "Allow once", "allow_once"}, {"deny", "Deny", "reject_once"}}})
	select {
	case allowed := <-reply:
		if !allowed {
			return errors.New("user denied tool call")
		}
		return nil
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

func (c *Client) Prompt(parent context.Context, text string, images []Image) error {
	if strings.TrimSpace(text) == "" && len(images) == 0 {
		return errors.New("empty message")
	}
	ctx, finish, err := c.beginOperation(parent)
	if err != nil {
		return err
	}
	defer finish()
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
	if c.j.Mode == "read-only" {
		filtered := tools[:0]
		for _, t := range tools {
			if !needsReview(t.Name) {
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
	system := systemPrompt + "\nWorkspace: " + c.j.Workspace + workspaceInstructions(c.j.Workspace) + "\n" + skillText
	if err := c.add(conversation.Message{Role: "user", Text: text, Images: images}); err != nil {
		return err
	}
	for step := 0; step < 40; step++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		msgID := fmt.Sprint(len(c.j.Messages))
		var streamed strings.Builder
		reply, err := c.complete(ctx, conversation.Request{Provider: c.j.Provider, Model: c.j.Model, Effort: c.j.Effort, System: system, Tools: tools, Messages: c.j.modelHistory()}, func(delta string) {
			streamed.WriteString(delta)
			c.emit(Event{Kind: "text", MessageID: msgID, Text: delta})
		})
		if err != nil {
			return err
		}
		if reply.Text == "" {
			reply.Text = streamed.String()
		}
		if len(reply.Calls) > 32 {
			return errors.New("provider returned too many tool calls")
		}
		for i := range reply.Calls {
			if reply.Calls[i].ID == "" {
				reply.Calls[i].ID = makeID()
			}
		}
		if reply.Text == "" && len(reply.Calls) == 0 {
			return errors.New("provider returned an empty reply")
		}
		if err := c.add(conversation.Message{Role: "assistant", Text: reply.Text, Calls: reply.Calls}); err != nil {
			return err
		}
		if reply.Text != "" && streamed.Len() == 0 {
			c.emit(Event{Kind: "text", Text: reply.Text, MessageID: msgID})
		}
		if len(reply.Calls) == 0 {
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
			var result string
			var toolErr error
			if c.j.Mode == "read-only" && needsReview(call.Name) {
				toolErr = errors.New("blocked by read-only mode")
			} else if !known[call.Name] {
				toolErr = errors.New("unknown tool")
			} else if needsReview(call.Name) {
				toolErr = c.approve(ctx, call)
			}
			if toolErr == nil {
				result, toolErr = execute(ctx, c.j.Workspace, call, known)
			}
			status := "finished"
			if toolErr != nil {
				status = "failed"
				result = strings.TrimSpace(result + "\n" + toolErr.Error())
			}
			result = clampText(result, 48<<10)
			if err := c.add(conversation.Message{Role: "tool", Name: call.Name, CallID: call.ID, Outcome: status, Text: result}); err != nil {
				return err
			}
			c.emit(Event{Kind: "tool", ToolID: call.ID, Text: result, Status: status})
		}
	}
	return errors.New("stopped after 40 model steps; inspect the chat before continuing")
}
func (c *Client) Configure(ctx context.Context, key, value string) ([]ConfigOption, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done != nil || c.closed {
		return nil, errors.New("finish the current turn first")
	}
	list := func() []ConfigOption {
		opts := []ConfigOption{{ID: "mode", Name: "Tool permissions", CurrentValue: c.j.Mode, Options: []ConfigValue{{Value: "ask", Name: "Ask before changes and MCP calls"}, {Value: "read-only", Name: "Read only"}}}}
		models := providers.Models(c.j.Provider)
		add := func(id, name, current string, values []string) {
			o := ConfigOption{ID: id, Name: name, CurrentValue: current}
			if current == "" {
				o.CurrentValue = "default"
			}
			for _, v := range values {
				o.Options = append(o.Options, ConfigValue{Value: v, Name: v})
			}
			opts = append(opts, o)
		}
		add("model", "Model", c.j.Model, models)
		add("effort", "Reasoning effort", c.j.Effort, providers.Efforts(c.j.Provider))
		return opts
	}
	if value == "" {
		return list(), nil
	}
	for _, o := range list() {
		if o.ID != key {
			continue
		}
		for _, v := range o.Options {
			if v.Value != value {
				continue
			}
			if value == "default" {
				value = ""
			}
			switch key {
			case "mode":
				c.j.Mode = value
			case "model":
				c.j.Model = value
			case "effort":
				c.j.Effort = value
			}
			return list(), saveJournal(&c.j)
		}
	}
	return nil, errors.New("unsupported setting or value")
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
		if m.Role == "user" {
			turns++
		}
		calls += len(m.Calls)
		pics += len(m.Images)
	}
	return fmt.Sprintf("%d user turns · %d tool calls · %d images", turns, calls, pics)
}
