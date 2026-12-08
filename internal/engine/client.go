// Package engine owns the conversation, model/tool loop and permissions in Go.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"deltafx/internal/conversation"
	"deltafx/internal/hooks"
	"deltafx/internal/mcp"
	"deltafx/internal/profile"
	"deltafx/internal/providers"
	"deltafx/internal/terminal"
)

type Image = conversation.Image

const inlineToolResultBytes = 48 << 10

type Option struct{ ID, Name, Kind string }
type Event struct {
	Path, Anchor                                     string // show_document: workspace-relative path and optional heading
	Prompt                                           *Followup
	ToolName, Input                                  string
	Questions                                        []Question
	Kind, Text, MessageID, ToolID, Status, RequestID string
	Options                                          []Option
}
type completion func(context.Context, conversation.Request, func(string)) (conversation.Reply, error)
type Client struct {
	native       *nativeRuntime
	nativeRun    nativeRunner
	nativeMail   atomic.Bool
	inputMu      sync.Mutex
	hookState    hookState
	owner        *Client // non-nil while this worker is dispatched by its parent
	questionGate chan struct{}
	closeOnce    sync.Once
	monitors     monitorGroup
	interactive  bool
	question     *pendingQuestion
	children     childSet
	terminals    terminal.Set
	ID           string
	mu           sync.Mutex
	lock         *os.File
	j            journal
	emit         func(Event)
	complete     completion
	fetch        func(context.Context, json.RawMessage) (string, error)
	review       reviewFunc
	cancel       context.CancelFunc
	done         chan struct{}
	askID        string
	decision     chan string
	canRemember  bool
	closed       bool
}

func Open(ctx context.Context, provider, workspace, id string, emit func(Event)) (*Client, error) {
	if !providers.IsProviderRef(provider) {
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
	c := &Client{questionGate: make(chan struct{}, 1), interactive: interactive, ID: id, lock: lock, emit: emit, complete: providers.Complete, fetch: fetchURL}
	if fresh {
		c.j = journal{Summary: Summary{ID: id, Workspace: abs, Provider: provider, Title: "New chat"}, Version: 1, Mode: "auto", CompletedTurn: &branchBoundary{}}
		c.j.Native = initialNativeSession(provider, nil)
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
	if err := c.settleInterruptedTurn(); err != nil {
		lock.Close()
		return nil, err
	}
	c.restoreChildren()
	if c.j.Native != nil {
		c.nativeMail.Store(c.hasQueuedNativeReport())
		if len(c.j.Native.PendingInputs) != 0 {
			emit(Event{Kind: "notice", Text: "A previous Claude input has unconfirmed delivery. Inspect the saved conversation before sending it again."})
		}
	}
	emit(Event{Kind: "mode", Text: c.workerAccess()})
	c.j.replay(emit)
	c.hookState.source = "resume"
	if fresh {
		c.hookState.source = "startup"
	}
	return c, nil
}

func (c *Client) settleInterruptedTurn() error {
	if err := c.preserveInterruptedReply(); err != nil {
		return err
	}
	if err := c.settleChange(); err != nil {
		c.emit(Event{Kind: "notice", Text: "A file change needs attention. Retry /undo after resolving: " + err.Error()})
	}
	// A process may have exited after saving a proposed tool call. Do not retry
	// side effects on resume; record an unknown outcome for each missing result.
	var batch []conversation.Call
	pending := make(map[string]int)
	for _, m := range c.j.Messages {
		for _, call := range m.Calls {
			pending[call.ID] = len(batch)
			batch = append(batch, call)
		}
		if m.Role == "tool" {
			delete(pending, m.CallID)
			if len(pending) == 0 {
				batch = batch[:0]
			}
		}
	}
	if len(pending) > 0 {
		for i, call := range batch {
			if at, ok := pending[call.ID]; !ok || at != i {
				continue
			}
			c.j.Messages = append(c.j.Messages, conversation.Message{Role: "tool", CallID: call.ID, Name: call.Name, Outcome: "cancelled", Text: "Interrupted before the result was saved. Inspect the workspace before retrying."})
		}
		return saveJournal(&c.j)
	}
	return nil
}

// RecoverCancelled replays the committed history while keeping the chat's
// writer lock, background shells and monitors.
func (c *Client) RecoverCancelled(ctx context.Context) error {
	ctx, finish, err := c.beginOperation(ctx)
	if err != nil {
		return err
	}
	defer finish()
	if err = ctx.Err(); err != nil {
		return err
	}
	saved, err := readJournal(c.ID)
	if err != nil {
		return err
	}
	c.j = saved
	c.emit(Event{Kind: "reset"})
	if err = c.settleInterruptedTurn(); err != nil {
		return err
	}
	c.emit(Event{Kind: "mode", Text: c.workerAccess()})
	c.j.replay(c.emit)
	return nil
}
func (c *Client) Close() { c.closeOnce.Do(c.close) }

func (c *Client) close() {
	defer mcp.CloseSession(c.ID)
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
	c.closeNative()
	c.stopChildren()
	c.terminals.Close()
	c.stopMonitors()
	if c.hookState.started {
		c.closingHook("SessionEnd", map[string]any{"reason": "exit"})
	}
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
	if name, childID, ok := strings.Cut(id, "/"); ok {
		return c.answerWorker(name, childID, option)
	}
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

// CancelRequest stops the turn that still owns the displayed question or
// approval. A worker can ask on the parent chat's screen.
func (c *Client) CancelRequest(id string, stop context.CancelFunc) error {
	if name, childID, ok := strings.Cut(id, "/"); ok {
		c.children.mu.Lock()
		w := c.children.workers[name]
		if w == nil || w.client == nil || w.cancel == nil {
			c.children.mu.Unlock()
			return errors.New("worker request is no longer active")
		}
		client, cancel := w.client, w.cancel
		c.children.mu.Unlock()
		return client.CancelRequest(childID, cancel)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if stop == nil || !((c.askID == id && c.decision != nil) || (c.question != nil && c.question.id == id)) {
		return errors.New("request is no longer active")
	}
	stop()
	return nil
}

func (c *Client) approve(ctx context.Context, call conversation.Call) error {
	return c.approveTool(ctx, call, hooks.Proceed, false, &callAdmission{})
}
func (c *Client) approveTool(ctx context.Context, call conversation.Call, hint hooks.Decision, mandatory bool, a *callAdmission) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	turn := c.reviewTurn(ctx)
	if held, ok := turn.holds[reviewID(call)]; ok {
		a.report(c, call, "cached", held.Text)
		return errors.New(held.Text)
	}
	mode := c.workerAccess()
	if mode != "always" && hint == hooks.Allow && !mandatory {
		return nil
	}
	scope, err := allowScope(c.j.Workspace)
	var rule allowRule
	if err == nil {
		rule, err = exactRule(scope, call)
	}
	canRemember := err == nil && a.promptContext == ""
	if mode != "always" && canRemember && hint != hooks.Ask && !mandatory {
		allowed, readErr := isAllowed(rule)
		if readErr != nil {
			canRemember = false
			c.emit(Event{Kind: "notice", Text: "Saved approvals unavailable: " + readErr.Error()})
		} else if allowed {
			return ctx.Err()
		}
	}
	hookInput := map[string]any{"tool_name": call.Name, "tool_use_id": call.ID, "tool_input": call.Arguments}
	hookInput["permission_label"] = actionLabel(call)
	var decision hooks.Outcome
	if !a.permissionHookChecked {
		decision, err = c.dispatchHook(ctx, "PermissionRequest", hookInput)
		if err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if blocked := decision.Blocked(); blocked != nil {
		_, blockErr := c.permissionDenied(ctx, call, hookInput, blocked)
		return blockErr
	}
	if decision.Decision == hooks.Allow && hint != hooks.Ask && !mandatory {
		return nil
	}
	if hint != hooks.Ask && decision.Decision != hooks.Ask {
		switch mode {
		case "always":
			a.mode = mode
			return nil
		case "auto":
			if !a.outside {
				a.mode = mode
				prompt, err := c.reviewAction(ctx, call, a, turn)
				if err != nil || !prompt {
					return err
				}
			}
		}
	}
	if !c.interactive && a.review != nil {
		return errors.New(a.review.Text)
	}
	if !c.interactive {
		return errors.New("this action requires permission in an interactive chat")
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
	label := actionLabel(call)
	if a.promptContext != "" {
		label += "\n\n" + a.promptContext
	} else {
		label += "\n" + call.Name + " " + string(call.Arguments)
	}
	if a.review != nil && a.review.Status == "unavailable" {
		label = a.review.Text + "\n" + label
	}
	c.emit(Event{Kind: "permission", ToolID: call.ID, RequestID: id, Text: label, Options: options})
	defer c.emit(Event{Kind: "request-ended", RequestID: id})
	select {
	case decision := <-reply:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch decision {
		case "allow":
			a.didAskHuman = true
			if a.review != nil {
				a.report(c, call, "manual", "Safety reviewer unavailable · user allowed this action once")
			}
			return nil
		case "allow-workspace":
			if err := remember(rule); err != nil {
				return err
			}
			a.didAskHuman = true
			if a.review != nil {
				a.report(c, call, "manual", "Safety reviewer unavailable · user allowed this exact action in this workspace")
			}
			return nil
		default:
			if a.outside || a.review != nil {
				turn.humanDenied(call)
			}
			if a.review != nil {
				a.report(c, call, "held", "Safety reviewer unavailable · user denied this action")
			}
			return errors.New("user denied tool call")
		}
	case <-ctx.Done():
		return ctx.Err()
	}
}

// A trusted PermissionDenied hook may invite a new proposal. It cannot grant
// the rejected call or consume more than the turn's retry allowance.
func (c *Client) permissionDenied(ctx context.Context, call conversation.Call, input map[string]any, blocked error) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if c.hookState.deniedRetries < 3 {
		input["reason"] = blocked.Error()
		retry, _ := c.dispatchHook(ctx, "PermissionDenied", input)
		if retry.Retry {
			c.hookState.deniedRetries++
			return true, fmt.Errorf("%w\n%s", blocked, hookNote("PermissionDenied", call.Name, "A user hook allows one retry of this denied call. Try it again only if a change makes it safe."))
		}
	}
	return false, blocked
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
	return context.WithValue(ctx, imageCacheKey{}, &imageProjectionCache{}), finish, nil
}

func (c *Client) Prompt(parent context.Context, text string, images []Image) error {
	return c.PromptWithSteering(parent, text, images, nil)
}

func modelStepLimit() (uint64, error) {
	if n, err := strconv.ParseUint(strings.TrimSpace(os.Getenv("FX_MAX_AGENT_STEPS")), 10, 64); err == nil {
		return n, nil
	}
	dir, err := ProfileDir()
	if err != nil {
		return 0, err
	}
	f, err := os.Open(filepath.Join(dir, "settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var settings struct {
		Steps uint64 `json:"max_agent_steps"`
	}
	if err := json.NewDecoder(f).Decode(&settings); err != nil {
		return 0, fmt.Errorf("read max_agent_steps from settings.json: %w", err)
	}
	return settings.Steps, nil
}

func (c *Client) nameFromPrompt(text string) error {
	if c.j.Title != "New chat" || c.j.Named {
		return nil
	}
	c.j.Title = clampText(strings.Join(strings.Fields(text), " "), 54)
	if c.j.Title == "" {
		c.j.Title = "Image chat"
	}
	return saveJournal(&c.j)
}

func (c *Client) PromptWithSteering(parent context.Context, text string, images []Image, queue *SteeringQueue) (turnErr error) {
	return c.RunInput(parent, Followup{Text: text, Images: images}, queue)
}

func (c *Client) RunInput(parent context.Context, input Followup, queue *SteeringQueue) (turnErr error) {
	text, images := input.Text, input.Images
	defer queue.close()
	if !input.background && strings.TrimSpace(text) == "" && len(images) == 0 {
		return errors.New("empty message")
	}
	ctx, finish, err := c.beginOperation(mcp.WithSession(parent, c.ID))
	if err != nil {
		return err
	}
	defer finish()
	defer func() {
		if ctx.Err() != nil && queue != nil {
			for _, id := range queue.detachedShells {
				_, _ = c.terminals.Stop(context.Background(), id)
			}
		}
	}()
	defer func() {
		if turnErr != nil && c.j.Draft != "" {
			turnErr = errors.Join(turnErr, c.preserveInterruptedReply())
		}
	}()
	if input.background {
		if !c.HasPendingReports() {
			return nil
		}
		// Reports are tool output. Only actual user input supplies the review goal.
		var goal []string
		for _, m := range c.j.Messages[lastUserTurn(c.j.Messages):] {
			if m.Role == "user" && !m.Recovery {
				goal = append(goal, m.Text)
			}
		}
		text = strings.Join(goal, "\n\n")
	}
	ctx = c.startReviewTurn(ctx, text)
	c.hookState.turnID = len(c.j.Messages) + 1
	defer func() { c.hookState.turnID = 0 }()
	if c.j.ParentID != "" {
		c.j.Mode = c.workerAccess()
	}
	defer func() {
		if ctx.Err() != nil {
			c.closingHook("Interrupt", nil)
		}
	}()
	if !c.hookState.started {
		if c.j.ParentID != "" {
			c.observeHook(ctx, "SubagentStart", nil)
		} else {
			c.observeHook(ctx, "SessionStart", map[string]any{"source": c.hookState.source})
		}
		c.hookState.started = true
	}
	c.hookState.deniedRetries = 0
	user := conversation.Message{Role: "user", Recovery: true, Text: "Background tool output has arrived. Read the updated worker or monitor result and continue the user's task."}
	skillInputs := text
	if !input.background {
		user, skillInputs, err = c.submittedPrompt(ctx, input)
		if err != nil {
			return err
		}
	}
	if c.j.Native != nil {
		return c.runNativeInput(ctx, user, input, queue)
	}
	c.emit(Event{Kind: "phase", Text: "Loading workspace instructions and skills"})
	messageInstructions, err := c.messageInstructions(skillInputs)
	if err != nil {
		return err
	}
	tools := append(builtins(), subagentTool())
	var catalog mcpToolbox
	if c.j.Mode != "read-only" {
		c.emit(Event{Kind: "phase", Text: "Reading workspace tools"})
		if c.allowsWorkerTool("toolbox") {
			catalog.servers, err = mcp.ServersFor(ctx, c.j.Workspace, c.j.WorkerProfile.allowsServer)
			for i := range tools {
				if tools[i].Name == "toolbox" && len(catalog.servers) > 0 {
					tools[i].Description += " Available MCP servers: " + strings.Join(catalog.servers, ", ") + "."
				}
			}
		} else {
			// A worker profile can disable toolbox and explicitly grant direct MCP tools.
			var direct []mcp.Tool
			direct, err = mcp.ToolsFor(ctx, c.j.Workspace, c.j.WorkerProfile.allowsServer)
			catalog.direct = make(map[string]mcp.Tool, len(direct))
			for _, t := range direct {
				catalog.direct[t.Name] = t
				tools = append(tools, mcpDefinition(t))
			}
		}
		if errors.Is(err, mcp.ErrRequiredServer) {
			return err
		}
		if err != nil {
			c.emit(Event{Kind: "notice", Text: "MCP: " + err.Error()})
		}
	}
	admitted := tools[:0]
	for _, t := range tools {
		if strings.HasPrefix(c.j.Provider, "mod/") && t.Name == "web_search" {
			continue
		}
		if c.allowsWorkerTool(t.Name) && (c.j.Mode != "read-only" || !needsReview(t.Name)) {
			admitted = append(admitted, t)
		}
	}
	tools = admitted
	known := map[string]bool{"list_files": c.allowsWorkerTool("glob_files"), "run_command": c.allowsWorkerTool("shell")}
	for _, t := range tools {
		known[t.Name] = true
	}
	var delegation string
	if known["subagent"] {
		delegation = c.workerGuidance()
	}
	instructions := workspaceInstructions(c.j.Workspace)
	if instructions != "" {
		out, err := c.dispatchHook(ctx, "InstructionsLoaded", map[string]any{"load_reason": "session_start", "file_path": filepath.Join(c.j.Workspace, "AGENTS.md")})
		if err != nil {
			return err
		}
		if err = out.Blocked(); err != nil {
			instructions = ""
			c.emit(Event{Kind: "notice", Text: "Skipped workspace instructions: " + err.Error()})
		}
	}

	if !input.background {
		contextNote, err := c.attachBranchReports(&user)
		if err != nil {
			return err
		}
		if contextNote != "" {
			body := user.Text
			if user.ModelText != nil {
				body = *user.ModelText
			}
			combined := contextNote + "\n\n" + body
			user.ModelText = &combined
		}
	}
	if err := c.add(user); err != nil {
		return err
	}
	c.settleInput(input.ID)
	c.hookState.nextContext = ""
	continuations := 0
	silentSteps := 0
	nudged := false
	window, output := providers.ContextLimits(c.j.Provider, c.j.Model)
	budget := stepBudget{window: window, output: output}
	var rejected *rejectedInput
	retriedOverflow, continuedCut := false, false
	stepLimit, err := modelStepLimit()
	if err != nil {
		return err
	}
	for step := uint64(0); stepLimit == 0 || step < stepLimit; {
		if err := c.collectMonitorReports(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := c.collectReports(ctx); err != nil {
			return err
		}
		ctx, err = c.applySteering(ctx, queue, &skillInputs, &messageInstructions)
		if errors.Is(err, errNextPrompt) {
			return c.nameFromPrompt(text)
		}
		if err != nil {
			return err
		}
		if !known["read_tool_result"] && c.allowsWorkerTool("read_tool_result") && c.j.needsRecall() {
			tools = append(tools, recallTool())
			known["read_tool_result"] = true
		}
		msgID := fmt.Sprint(len(c.j.Messages))
		var streamed strings.Builder
		basePrompt := systemPrompt
		if known["show_document"] {
			basePrompt += "\n" + documentPreviewGuidance + "\n"
		}
		system := c.workerPrompt(basePrompt)
		if known["dfx_help"] {
			system += helpGuidance("dfx_help")
		}
		system += runtimeContext(c.j.Workspace, c.j.Mode) + delegation + scopedGuidance + instructions + "\n" + messageInstructions
		system = joinHookNotes(system, c.hookState.startContext)
		requestCtx, endRequest := queue.interruptible(ctx)
		if requestCtx.Err() != nil {
			endRequest()
			if err := ctx.Err(); err != nil {
				return err
			}
			continue
		}
		req := conversation.Request{Provider: c.j.Provider, Model: c.j.Model, Effort: c.j.Effort, System: system, Tools: tools, Messages: c.j.modelHistory()}
		req, err = c.prepareStep(requestCtx, req, &budget, rejected, known)
		tools = req.Tools
		if err != nil || requestCtx.Err() != nil {
			if endRequest() && ctx.Err() == nil {
				continue
			}
			if err != nil {
				return fmt.Errorf("prepare conversation context: %w", err)
			}
			return ctx.Err()
		}
		size := estimateRequest(req)
		if rejected != nil {
			if size.tokens() >= rejected.size.tokens() && size.imageBytes >= rejected.size.imageBytes {
				if endRequest() && ctx.Err() == nil {
					continue
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				failure := fmt.Errorf("could not reduce this request while preserving the active task: %w", rejected.cause)
				c.observeHook(ctx, "StopFailure", map[string]any{"error": failure.Error(), "status": nil})
				return failure
			}
			rejected = nil
			retriedOverflow = true
		}
		c.observeHook(requestCtx, "PreModelRequest", map[string]any{"provider": c.j.Provider, "model": c.j.Model, "message_count": len(req.Messages)})
		c.emit(Event{Kind: "phase", Text: "Waiting for model"})
		step++
		modelCtx, stopModel := context.WithCancel(requestCtx)
		var draftErr error
		savedBytes := 0
		var lastSave time.Time
		flushDraft := func() {
			if draftErr != nil || savedBytes == streamed.Len() {
				return
			}
			draftErr = appendJournalDraft(&c.j, streamed.String()[savedBytes:])
			if draftErr != nil {
				stopModel()
				return
			}
			savedBytes, lastSave = streamed.Len(), time.Now()
		}
		reply, err := c.complete(modelCtx, req, func(delta string) {
			streamed.WriteString(delta)
			c.emit(Event{Kind: "text", MessageID: msgID, Text: delta})
			if streamed.Len()-savedBytes >= 8<<10 || time.Since(lastSave) >= time.Second {
				flushDraft()
			}
		})
		if err != nil || ctx.Err() != nil {
			flushDraft()
		}
		stopModel()
		steered := endRequest()
		if draftErr != nil {
			return fmt.Errorf("save streamed reply: %w", draftErr)
		}
		outcome := modelOutcome(err)
		if err != nil && steered && ctx.Err() == nil {
			outcome = "steered"
		}
		if e := c.recordUsage("turn", outcome, req, reply); e != nil {
			return e
		}
		u := reply.Usage
		c.observeHook(ctx, "PostModelRequest", map[string]any{"provider": c.j.Provider, "model": reply.Model, "success": err == nil, "outcome": outcome, "input_tokens": u.Input, "output_tokens": u.Output, "cache_read_tokens": u.CacheRead, "cache_write_tokens": u.CacheWrite, "reasoning_tokens": u.Reasoning})
		if err != nil {
			if outcome == "steered" {
				if streamed.Len() > 0 {
					if err := c.add(conversation.Message{Role: "assistant", Text: streamed.String()}); err != nil {
						return err
					}
				}
				nudged, silentSteps = false, 0
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var overflow *conversation.ContextLimitError
			var cut *conversation.IncompleteError
			if !retriedOverflow && streamed.Len() == 0 && reply.Text == "" && len(reply.Calls) == 0 && errors.As(err, &overflow) {
				rejected = &rejectedInput{cause: overflow, size: size}
				c.emit(Event{Kind: "notice", Text: "The model's context is full. Repacking the request…"})
				continue
			}
			if errors.As(err, &cut) && cut.Reason == "max_output_tokens" {
				if e := c.noteOutputCut(reply, streamed.String(), msgID, !continuedCut); e != nil {
					return e
				}
				if !continuedCut {
					continuedCut = true
					continue
				}
			}
			c.observeHook(ctx, "StopFailure", map[string]any{"error": err.Error(), "status": nil})
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		continuedCut = false
		budget.lastUsage, budget.lastEstimate = reply.InputTokens, size.tokens()
		if reply.ContextWindow > 0 {
			budget.window = reply.ContextWindow
		}
		if reply.Text == "" && !reply.FinalText {
			reply.Text = streamed.String()
		}
		if reply.Model != "" {
			c.emit(Event{Kind: "model", Text: reply.Model, Status: reply.Effort})
		}
		for i := range reply.Calls {
			if reply.Calls[i].ID == "" {
				reply.Calls[i].ID = makeID()
			}
		}
		if strings.TrimSpace(reply.Text) == "" && len(reply.Calls) == 0 {
			if reply.FinalText {
				c.finishText(msgID, reply.Text, streamed.String())
			}
			if _, pending := queue.peek(); pending {
				continue
			}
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
		if err := c.add(conversation.Message{Role: "assistant", Text: reply.Text, Calls: reply.Calls, ProviderReplay: reply.ProviderReplay}); err != nil {
			return err
		}
		c.finishText(msgID, reply.Text, streamed.String())
		if len(reply.Calls) == 0 {
			if _, pending := queue.peek(); pending {
				continue
			}
			if note := c.stopContinuation(ctx, continuations, reply.Text); note != "" {
				continuations++
				if err := c.add(conversation.Message{Role: "user", Recovery: true, Text: note}); err != nil {
					return err
				}
				continue
			}
			if !queue.closeIfIdle() {
				continue
			}
			if err := c.completeBranchTurn(); err != nil {
				return err
			}
			return c.nameFromPrompt(text)
		}
		stopReason := ""
		var hookCalls []map[string]any
		scopes := newScopedBatch(&c.j)
		var group []toolJob
		for i, call := range reply.Calls {
			hookCalls = append(hookCalls, map[string]any{"tool_name": call.Name, "tool_use_id": call.ID, "tool_input": call.Arguments})
			if len(group) == 0 && stopReason == "" {
				if n := readGroupLen(reply.Calls[i:]); n >= 2 {
					group = c.runReadGroup(ctx, reply.Calls[i:i+n], known, tools, queue, scopes, &catalog)
				} else if n := agentGroupLen(reply.Calls[i:]); n >= 2 {
					group = c.runAgentGroup(ctx, reply.Calls[i:i+n], known, tools, queue, scopes, &catalog)
				}
			}
			var output toolOutput
			var toolErr error
			if len(group) > 0 {
				output, toolErr = group[0].output, group[0].err
				group = group[1:]
			} else {
				c.emit(toolStarted(call))
				if stopReason == "" {
					output, toolErr = c.performToolWithSteering(ctx, call, known, tools, queue, scopes, &catalog)
				} else {
					toolErr = fmt.Errorf("hook stopped the turn: %s", stopReason)
				}
			}
			if stopReason == "" {
				stopReason = output.stop
			}
			msg := toolResultMessage(call, output, toolErr, len(c.j.Messages)+1)
			if i == len(reply.Calls)-1 {
				msg.ScopedRules = scopes.resultNotes()
			}
			if err := c.add(msg); err != nil {
				return err
			}
			c.emit(Event{Kind: "tool", ToolID: call.ID, Text: msg.Text, Status: msg.Outcome})
		}
		batch, e := c.dispatchHook(ctx, "PostToolBatch", map[string]any{"tool_count": len(reply.Calls), "tool_calls": hookCalls})
		if e != nil && ctx.Err() == nil {
			c.emit(Event{Kind: "notice", Text: e.Error()})
		}
		if stopReason == "" {
			stopReason = batch.Stop
		}
		if stopReason != "" {
			c.emit(Event{Kind: "notice", Text: "Hook stopped the turn: " + stopReason})
			return nil
		}
		if note := hookNote("PostToolBatch", "", batch.Context); note != "" {
			if err := c.add(conversation.Message{Role: "user", Recovery: true, Text: note}); err != nil {
				return err
			}
		}
	}
	return fmt.Errorf("stopped at the configured limit of %d model steps", stepLimit)
}

// A terminal response can supply message boundaries or text missed by deltas.
// Keep the visible reply identical to the one committed to the journal.
func (c *Client) finishText(id, final, streamed string) {
	if final == streamed {
		return
	}
	ev := Event{Kind: "text", MessageID: id}
	if suffix, ok := strings.CutPrefix(final, streamed); ok {
		ev.Text = suffix
	} else {
		ev.Text, ev.Status = final, "replace"
	}
	c.emit(ev)
}

func (c *Client) Rename(title string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.done != nil {
		return errors.New("chat is busy or closed")
	}
	return c.j.rename(title)
}

func (j *journal) rename(title string) error {
	title, err := profile.DisplayTitle(title)
	if err != nil {
		return err
	}
	if j.Branch != nil {
		names, err := lockBranchNames(j.Branch.ParentID)
		if err != nil {
			return err
		}
		defer names.Close()
		if _, err := availableBranchName(j.Workspace, j.Branch.ParentID, j.ID, title); err != nil {
			return err
		}
		// Publish captures the source title under the same workspace lock.
		tree, err := lockBranchWorkspace(j.Workspace)
		if err != nil {
			return err
		}
		defer tree.Close()
	}
	next := *j
	next.Title, next.Named = title, true
	if err := saveJournal(&next); err != nil {
		return err
	}
	*j = next
	return nil
}

func (c *Client) ManualTitle() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.j.Title, c.j.Named
}
func (c *Client) Fork() (Summary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done != nil {
		return Summary{}, errors.New("chat is busy")
	}
	return forkJournal(c.j)
}

func forkJournal(j journal) (Summary, error) {
	if j.Native != nil {
		var created []string
		fork, err := copyForkTree(j, "", time.Time{}, false, &created)
		if err != nil {
			for _, id := range created {
				err = errors.Join(err, removeSessionFiles(id))
			}
		}
		return fork, err
	}
	if j.Draft != "" {
		j.Messages = append(append([]conversation.Message(nil), j.Messages...), conversation.Message{Role: "assistant", Text: j.Draft, Outcome: "interrupted"})
		j.Draft = ""
	}
	j.ID = makeID()
	j.Branch, j.InheritedReports = nil, nil
	j.Changes = nil
	j.Usage = nil // a fork starts accounting for its own requests
	j.WorkerProfile = nil
	j.AgentInstructions = ""
	j.AgentMail = nil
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
		if m.StartsTurn() {
			turns++
		}
		calls += len(m.Calls)
		pics += len(m.Images)
	}
	summary := fmt.Sprintf("%d user turns · %d tool calls · %d images", turns, calls, pics)
	if bytes, err := sessionBytes(c.ID); err == nil {
		size := float64(bytes)
		unit := "KiB"
		size /= 1024
		if size >= 1024 {
			size /= 1024
			unit = "MiB"
		}
		summary += fmt.Sprintf(" · %.1f %s on disk", size, unit)
	}
	return summary + usageStats(c.j.Usage)
}
