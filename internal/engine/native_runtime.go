package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"
	"deltafx/internal/skills"
)

type nativeRunner func(context.Context, providers.NativeOptions, <-chan providers.NativeInput, func(providers.NativeEvent) error) error

func (c *Client) nativeSkillPlugin() (string, error) {
	catalog, err := skills.ForWorkspace(c.j.Workspace)
	if err != nil {
		return "", err
	}
	dir, err := sessionDir(c.ID)
	if err != nil {
		return "", err
	}
	return catalog.WriteNativePlugin(dir)
}

// All journal changes are owned by the active Go turn. The CLI and MCP
// goroutines hand work to that turn, including callbacks for a permission UI.
type nativePacket struct {
	ctx    context.Context
	event  *providers.NativeEvent
	call   *conversation.Call
	hook   string
	fields map[string]any
	reply  chan nativeAnswer
}

type nativeAnswer struct {
	output map[string]any
	err    error
}

type nativeRuntime struct {
	reportedTools    []string
	permissionChecks map[string]conversation.Call
	fileGrants       map[string]nativeFileGrant
	fileScopes       map[string][]conversation.ScopedRule
	cancel           context.CancelFunc
	done             chan struct{}
	err              error // readable after done is closed
	in               chan providers.NativeInput
	events           chan nativePacket
	tools            *nativeTools
}

var nativeToolPolicy = []struct{ native, dfx string }{
	{"Read", "read_file"}, {"Glob", "glob_files"}, {"Grep", "grep_files"},
	{"Edit", "edit_file"}, {"Write", "write_file"},
	{"LSP", "read_file"}, {"WebSearch", "web_search"}, {"WebFetch", "web_fetch"},
	{"ToolSearch", ""}, {"Skill", "skill"}, {"EnterPlanMode", ""}, {"ExitPlanMode", ""},
}

func (c *Client) allowsNativeTool(native, dfx string) bool {
	if (native == "Write" || native == "Edit") && c.workerAccess() == "read-only" {
		return false
	}
	return dfx == "" || c.allowsWorkerTool(dfx)
}

func (c *Client) closeNative() {
	if p := c.native; p != nil {
		close(p.in)
		select {
		case <-p.done:
		case <-time.After(2 * time.Second):
			p.cancel()
		}
		<-p.done
		p.cancel()
		p.tools.close()
		c.native = nil
	}
}

func (c *Client) openNative(ctx context.Context) (*nativeRuntime, error) {
	if c.native != nil {
		select {
		case <-c.native.done:
			c.closeNative()
		default:
			return c.native, nil
		}
	}
	limit, err := modelStepLimit()
	if err != nil {
		return nil, err
	}
	life, cancel := context.WithCancel(context.Background())
	tools, err := startNativeTools(life, c)
	if err != nil {
		cancel()
		return nil, err
	}
	p := &nativeRuntime{cancel: cancel, done: make(chan struct{}), in: make(chan providers.NativeInput, 32), events: make(chan nativePacket), tools: tools}
	n := c.j.Native
	appendPrompt := c.workerPrompt(c.personaInstructions()) + c.hookState.startContext
	if tools.known["dfx_help"] {
		appendPrompt += helpGuidance("mcp__dfx__dfx_help")
	}
	appendPrompt += "\nWhen referring to a workspace Markdown document, always include a clickable workspace-relative Markdown link in your response, e.g. [Design](docs/design.md) or [Rollout](docs/design.md#rollout). For incidental references, give only the link; do not open the document."
	if tools.known["show_document"] {
		appendPrompt += "\nWhen a newly created document is the primary deliverable, offer to show it or show it with mcp__dfx__show_document. When proposing a specific section, offer to show that section or pass its heading anchor with the path. Include the link even after showing a preview. Use Read to inspect the contents yourself."
	}
	opt := providers.NativeOptions{Workspace: c.j.Workspace, SessionID: n.SessionID, Resume: n.Started, Model: c.j.Model, Effort: c.j.Effort, Append: appendPrompt, MCPURL: tools.url, MCPToken: tools.token}
	opt.MaxTurns = limit
	opt.AcceptEdits = c.workerAccess() == "auto"
	opt.DisallowedTools = []string{"NotebookEdit", "Bash", "PowerShell", "Agent", "Task"}
	for _, spec := range nativeToolPolicy {
		if c.allowsNativeTool(spec.native, spec.dfx) {
			opt.Tools = append(opt.Tools, spec.native)
		} else {
			opt.DisallowedTools = append(opt.DisallowedTools, spec.native)
		}
	}
	if slices.Contains(opt.Tools, "Skill") {
		opt.PluginDir, err = c.nativeSkillPlugin()
		if err != nil {
			cancel()
			tools.close()
			return nil, err
		}
	}
	exchange := func(ctx context.Context, packet nativePacket) nativeAnswer {
		packet.ctx = ctx
		packet.reply = make(chan nativeAnswer, 1)
		select {
		case p.events <- packet:
		case <-ctx.Done():
			return nativeAnswer{err: ctx.Err()}
		case <-life.Done():
			return nativeAnswer{err: life.Err()}
		}
		select {
		case answer := <-packet.reply:
			return answer
		case <-ctx.Done():
			return nativeAnswer{err: ctx.Err()}
		case <-life.Done():
			return nativeAnswer{err: life.Err()}
		}
	}
	opt.Allow = func(ctx context.Context, call conversation.Call) (bool, string) {
		reply := exchange(ctx, nativePacket{call: &call})
		if reply.err != nil {
			return false, reply.err.Error()
		}
		return true, ""
	}
	opt.Hook = func(ctx context.Context, name string, fields map[string]any) (map[string]any, error) {
		a := exchange(ctx, nativePacket{hook: name, fields: fields})
		return a.output, a.err
	}
	run := c.nativeRun
	if run == nil {
		run = providers.NativeRun
	}
	go func() {
		defer close(p.done)
		p.err = run(life, opt, p.in, func(e providers.NativeEvent) error {
			return exchange(life, nativePacket{event: &e}).err
		})
	}()
	c.native = p
	return p, nil
}

func (p *nativeRuntime) send(ctx context.Context, item providers.NativeInput) error {
	select {
	case p.in <- item:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-p.done:
		if p.err != nil {
			return p.err
		}
		return errors.New("Claude Code closed the session before accepting input")
	}
}

func (c *Client) runNativeInput(ctx context.Context, m conversation.Message, f Followup, q *SteeringQueue) (err error) {
	p, err := c.openNative(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			c.closeNative()
		}
	}()
	if _, err := c.collectReports(ctx); err != nil {
		return err
	}
	if err := c.collectMonitorReports(); err != nil {
		return err
	}
	mail := c.nativeQueuedReports()
	if f.background && !c.hasQueuedNativeReport() {
		return nil
	}
	if f.background {
		if err := c.sendNativeBackground(ctx, p, mail); err != nil {
			return err
		}
	} else if err := c.sendNativeMessage(ctx, p, m, "user", mail); err != nil {
		return err
	}
	_, err = c.nativeTurn(ctx, p, q, false)
	if err == nil && !f.background {
		err = c.nameFromPrompt(f.Text)
	}
	return err
}

func (c *Client) runNativeCompact(ctx context.Context, focus string) (string, error) {
	if !c.j.Native.Started {
		return "No earlier Claude conversation to compact.", nil
	}
	p, err := c.openNative(ctx)
	if err != nil {
		return "", err
	}
	// This is an actual CLI command in the existing session; do not send a
	// second summarization prompt or insert its summary as a user message.
	if err := p.send(ctx, providers.NativeInput{ID: nativeUUID(), Kind: "compact", Text: focus}); err != nil {
		c.closeNative()
		return "", err
	}
	result, err := c.nativeTurn(ctx, p, nil, true)
	if err != nil {
		c.closeNative()
	}
	return result, err
}

func (c *Client) sendNativeMessage(ctx context.Context, p *nativeRuntime, m conversation.Message, kind string, mail []int) error {
	m.NativeBefore = c.j.Native.LastMessageID
	m.NativeMessageID = nativeUUID()
	text := m.Text
	if m.ModelText != nil {
		text = *m.ModelText
	}
	if c.allowsWorkerTool("skill") {
		if cat, err := skills.ForWorkspace(c.j.Workspace); err == nil {
			text = cat.NativePrompt(text)
		}
	}
	projection, err := c.projectRequestImages(ctx, conversation.Request{Provider: "claude", Model: c.j.Model, Messages: []conversation.Message{m}})
	if err != nil {
		return err
	}
	var reportNote string
	if kind == "user" {
		reportNote, err = c.attachBranchReports(&m)
		if err != nil {
			return err
		}
	}
	n := c.j.Native
	index := len(c.j.Messages)
	n.PendingInputs = append(n.PendingInputs, m.NativeMessageID)
	if err := c.add(m); err != nil {
		n.PendingInputs = n.PendingInputs[:len(n.PendingInputs)-1]
		return err
	}
	c.settleInput(m.InputID)
	c.hookState.nextContext = ""
	item := providers.NativeInput{Kind: kind, ID: m.NativeMessageID, Text: text, Images: projection.Messages[0].Images}
	if len(mail) > 0 {
		item.Context, err = c.submitNativeMail(mail, item.ID)
		if err != nil {
			return errors.Join(err, c.releaseUnsentBranchReports(index))
		}
	}
	if reportNote != "" {
		item.Context = append(item.Context, reportNote)
	}
	if err := p.send(ctx, item); err != nil {
		return errors.Join(err, c.releaseUnsentBranchReports(index))
	}
	return nil
}

func (c *Client) nativeSteer(ctx context.Context, p *nativeRuntime, q *SteeringQueue) (context.Context, string, error) {
	f, ok := q.peek()
	if !ok {
		return ctx, "", nil
	}
	if len(f.Images) != 0 {
		return ctx, "", nil
	}
	if strings.ContainsAny(f.Text, "/$") && c.allowsWorkerTool("skill") {
		cat, err := skills.ForWorkspace(c.j.Workspace)
		if err != nil {
			return ctx, "", err
		}
		if cat.HasSelection(f.Text) {
			return ctx, "", nil
		}
	}
	f, ok = q.claim()
	if !ok {
		return ctx, "", nil
	}
	m, _, err := c.submittedPrompt(ctx, f)
	if err != nil {
		return ctx, "", err
	}
	m.Steering = true
	index := len(c.j.Messages)
	err = c.sendNativeMessage(ctx, p, m, "steer", nil)
	if len(c.j.Messages) > index {
		// Once the UUID is durable, interrupted delivery must be reconciled
		// against Claude's receipt instead of resending it from the composer.
		q.applied()
	}
	if err != nil {
		return ctx, "", err
	}
	c.emit(Event{Kind: "steer-applied", Text: f.Text, MessageID: fmt.Sprint(index)})
	return c.reviewFollowup(ctx, f.Text), c.j.Messages[index].NativeMessageID, nil
}
