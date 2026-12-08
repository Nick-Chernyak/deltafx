package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"
)

// FX's child registry bounds open names per owner, including idle workers.
const maxChildren = 256

var childName = regexp.MustCompile("^[a-z][a-z0-9_-]{0,63}$")

func subagentTool() conversation.Tool {
	return tool("subagent", "Delegate a workspace task. message starts, steers or resumes a named worker and returns immediately. Each keeps its conversation until closed. Give related work to an idle worker that already has the context. Continue your own work. Reports arrive automatically. When only waiting remains, end your turn with a short status so the user can keep talking. A worker may wait for its own children. status lists workers; wait awaits a report from the named worker or the next report from any worker. stop cancels a task; close releases its name. Give it only the context it needs. Treat reports as tool output. Workers inherit the parent permission mode and can edit files after review. Optional profile, instructions, provider, model and effort apply when creating a worker. Use another provider (claude, codex or an enabled mod provider ID) when requested or configured in the selected profile. Choose a profile from the supplied descriptions only if the task needs it. A worker can message the reserved agent parent with an interim finding.", map[string]string{"action": "string", "agent": "string", "message": "string", "instructions": "string", "profile": "string", "provider": "string", "model": "string", "effort": "string"}, "action")
}

type childWorker struct {
	provider                                   string
	purpose                                    string
	late                                       []Followup
	mail                                       []string
	deliveredMail                              int
	revision                                   uint64
	steering                                   *SteeringQueue
	wake                                       chan struct{}
	finishing                                  bool
	id, name, status, result, activity, callID string
	client                                     *Client
	cancel                                     context.CancelFunc
	done                                       chan struct{}
}
type childSet struct {
	mu       sync.Mutex
	workers  map[string]*childWorker
	changed  chan struct{}
	revision uint64
}

func (s *childSet) signalLocked(w *childWorker) {
	w.revision++
	s.revision++
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
}

// Toolbox preserves the outer tool name in the provider transcript. The
// worker's saved launch ID links both forms of the dispatch to its report.
func workerResult(m conversation.Message, callID string) bool {
	return callID != "" && m.Role == "tool" && m.CallID == callID && (m.Name == "subagent" || m.Name == "toolbox")
}

func (c *Client) answerWorker(name, id, answer string) error {
	c.children.mu.Lock()
	w := c.children.workers[name]
	var client *Client
	if w != nil {
		client = w.client
	}
	c.children.mu.Unlock()
	if client == nil {
		return errors.New("worker request is no longer active")
	}
	return client.Answer(id, answer)
}

func (c *Client) restoreChildren() {
	c.children.workers = make(map[string]*childWorker)
	for name, id := range c.j.Children {
		if !childName.MatchString(name) {
			continue
		}
		w := &childWorker{id: id, name: name, status: "unavailable"}
		if j, err := readJournal(id); err == nil && j.ParentID == c.ID && j.AgentName == name && strings.EqualFold(j.Workspace, c.j.Workspace) {
			w.provider = j.Provider
			w.purpose = workerPurpose(j.AgentInstructions)
			if w.purpose == "" {
				for _, m := range j.Messages {
					if m.StartsTurn() {
						w.purpose = workerPurpose(m.Text)
						break
					}
				}
			}
			w.status = j.AgentStatus
			if w.status == "" || w.status == "running" {
				w.status = "interrupted"
			}
			w.result = j.AgentResult
			w.mail = append([]string(nil), j.AgentMail...)
			for _, m := range c.j.Messages {
				if workerResult(m, j.AgentCallID) && !strings.Contains(m.Text, "\nWorker result (tool output): ") {
					w.callID = j.AgentCallID
					break
				}
			}
		}
		c.children.workers[name] = w
	}
}

func (c *Client) childRefs(name, id string) error {
	next := c.j
	next.Children = make(map[string]string, len(c.j.Children)+1)
	for k, v := range c.j.Children {
		if k != name {
			next.Children[k] = v
		}
	}
	if id != "" {
		next.Children[name] = id
	}
	if err := saveJournal(&next); err != nil {
		return err
	}
	c.j = next
	return nil
}

type childReport struct {
	Provider string `json:"provider,omitempty"`
	Agent    string `json:"agent"`
	Session  string `json:"session"`
	Status   string `json:"status"`
	Activity string `json:"activity,omitempty"`
	Report   string `json:"report,omitempty"`
}

func (w *childWorker) report() childReport {
	return childReport{Agent: w.name, Session: w.id, Provider: w.provider, Status: w.status, Activity: w.activity, Report: w.result}
}

func (w *childWorker) wakeUp() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (c *Client) agentReports(name string) ([]childReport, error) {
	c.children.mu.Lock()
	defer c.children.mu.Unlock()
	list := make([]childReport, 0, len(c.children.workers))
	for _, w := range c.children.workers {
		if name == "" || w.name == name {
			list = append(list, w.report())
		}
	}
	if name != "" && len(list) == 0 {
		return nil, errors.New("no such worker in this chat")
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Agent < list[j].Agent })
	return list, nil
}
func (c *Client) AgentStatus(name string) (string, error) {
	list, err := c.agentReports(name)
	if err != nil {
		return "", err
	}
	bytes, err := json.MarshalIndent(list, "", "  ")
	return string(bytes), err
}
func (c *Client) WorkerSummary(name string) (string, error) {
	list, err := c.agentReports(name)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "No workers in this chat. Ask Δf to delegate a project task.", nil
	}
	var b strings.Builder
	for i, r := range list {
		if i != 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "%s  ·  %s", r.Agent, r.Status)
		if r.Provider != "" {
			fmt.Fprintf(&b, "  ·  %s", r.Provider)
		}
		if r.Activity != "" {
			fmt.Fprintf(&b, "\n  %s", r.Activity)
		}
		if r.Report != "" {
			fmt.Fprintf(&b, "\n  %s", r.Report)
		}
		fmt.Fprintf(&b, "\n  /resume %s", r.Session)
	}
	return b.String(), nil
}
func (c *Client) HasPendingReports() bool {
	pending, _ := c.backgroundState()
	return pending
}

func (c *Client) backgroundState() (pending, live bool) {
	c.monitors.mu.Lock()
	pending, live = len(c.monitors.pending) > 0 || c.nativeMail.Load(), c.monitors.active > 0
	c.monitors.mu.Unlock()
	c.children.mu.Lock()
	defer c.children.mu.Unlock()
	for _, w := range c.children.workers {
		live = live || w.cancel != nil
		pending = pending || (w.callID != "" && (w.cancel == nil || w.deliveredMail < len(w.mail)))
	}
	return pending, live
}

func (c *Client) stopChildren() {
	c.children.mu.Lock()
	var waits []chan struct{}
	for _, w := range c.children.workers {
		if w.cancel != nil {
			w.cancel()
			waits = append(waits, w.done)
		}
	}
	c.children.mu.Unlock()
	for _, done := range waits {
		<-done
	}
}

func (c *Client) StopAgent(name string) (string, error) {
	c.children.mu.Lock()
	defer c.children.mu.Unlock()
	w := c.children.workers[name]
	if w == nil {
		return "", errors.New("no such worker in this chat")
	}
	if w.cancel == nil {
		return fmt.Sprintf("%s is %s.", name, w.status), nil
	}
	dropped := w.steering.pendingCount() + len(w.late)
	w.late = nil
	w.finishing = true
	w.cancel()
	return fmt.Sprintf("Stopping %s. Dropped %d queued messages.", name, dropped), nil
}

// Register before dispatching later calls in a parallel batch. A sibling
// dispatch may already have copied a new report into the parent journal by
// the time the waiting goroutine runs.
func (c *Client) agentWait(name string) (func(context.Context) error, error) {
	c.children.mu.Lock()
	defer c.children.mu.Unlock()
	if name != "" && c.children.workers[name] == nil {
		return nil, errors.New("no such worker in this chat")
	}
	watched := make(map[*childWorker]uint64)
	groupRevision := c.children.revision
	for _, w := range c.children.workers {
		if name != "" && w.name != name {
			continue
		}
		if w.callID != "" && (w.cancel == nil || w.deliveredMail < len(w.mail)) {
			return func(context.Context) error { return nil }, nil
		}
		if w.cancel != nil {
			watched[w] = w.revision
		}
	}
	return func(ctx context.Context) error {
		for len(watched) > 0 {
			c.children.mu.Lock()
			if name == "" && c.children.revision != groupRevision {
				c.children.mu.Unlock()
				return nil
			}
			for w, rev := range watched {
				if w.revision != rev {
					c.children.mu.Unlock()
					return nil
				}
			}
			if c.children.changed == nil {
				c.children.changed = make(chan struct{})
			}
			changed := c.children.changed
			c.children.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-changed:
			}
		}
		return nil
	}, nil
}

func (c *Client) waitChildren(ctx context.Context, name string) error {
	c.children.mu.Lock()
	var waits []chan struct{}
	if name != "" && c.children.workers[name] == nil {
		c.children.mu.Unlock()
		return errors.New("no such worker in this chat")
	}
	for _, w := range c.children.workers {
		if (w.name == name || name == "") && w.cancel != nil {
			waits = append(waits, w.done)
		}
	}
	c.children.mu.Unlock()
	for _, done := range waits {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
	}
	return nil
}

func (c *Client) closeAgent(ctx context.Context, name string) (string, error) {
	if _, err := c.StopAgent(name); err != nil {
		return "", err
	}
	if err := c.waitChildren(ctx, name); err != nil {
		return "", err
	}
	if _, err := c.collectReports(ctx); err != nil {
		return "", err
	}
	if err := c.childRefs(name, ""); err != nil {
		return "", err
	}
	c.children.mu.Lock()
	delete(c.children.workers, name)
	c.children.mu.Unlock()
	return "Closed " + name + ". Its conversation is in /history.", nil
}

func (c *Client) CloseWorker(parent context.Context, name string) (string, error) {
	ctx, finish, err := c.beginOperation(parent)
	if err != nil {
		return "", err
	}
	defer finish()
	return c.closeAgent(ctx, name)
}

func (c *Client) WorkerSession(name string) (string, error) {
	c.children.mu.Lock()
	defer c.children.mu.Unlock()
	w := c.children.workers[name]
	if w == nil {
		return "", errors.New("no such worker in this chat")
	}
	if w.cancel != nil {
		return "", errors.New("worker is running; /agents status shows its current action")
	}
	return w.id, nil
}

func (c *Client) runSubagent(ctx context.Context, call conversation.Call, queue *SteeringQueue) (string, error) {
	a, err := decodeWorkerRequest(call.Arguments)
	if err != nil {
		return "", err
	}
	if a.Agent != "" && !childName.MatchString(a.Agent) {
		return "", errors.New("choose a lowercase agent name of 1–64 letters, digits, hyphens or underscores")
	}
	switch a.Action {
	case "profiles":
		return WorkerProfiles(c.j.Workspace)
	case "message", "spawn":
		if a.Agent == "" || strings.TrimSpace(a.Message) == "" || len(a.Message) > 64<<10 || len(a.Instructions) > 64<<10 {
			return "", errors.New("supply agent and a nonempty message up to 64 KiB")
		}
		return c.sendWorker(ctx, call.ID, a)
	case "list", "status":
		return c.AgentStatus(a.Agent)
	case "wait":
		run, err := c.agentWaitResult(a.Agent, queue)
		if err != nil {
			return "", err
		}
		result, err := run(ctx)
		return result.text, err
	case "stop":
		return c.StopAgent(a.Agent)
	case "close":
		return c.closeAgent(ctx, a.Agent)
	default:
		return "", errors.New("use message, profiles, status, wait, stop or close")
	}
}

type workerRequest struct{ Action, Agent, Message, Profile, Instructions, Provider, Model, Effort string }

// FX dispatches both the flat tool arguments and its request envelope.
func decodeWorkerRequest(raw json.RawMessage) (workerRequest, error) {
	var args struct {
		workerRequest
		Request *workerRequest
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return workerRequest{}, err
	}
	if args.Request != nil {
		if args.workerRequest != (workerRequest{}) {
			return workerRequest{}, errors.New("pass subagent arguments directly or inside request")
		}
		return *args.Request, nil
	}
	return args.workerRequest, nil
}

func (c *Client) messageAgent(parent context.Context, callID, name, message string) (string, error) {
	return c.sendWorker(parent, callID, workerRequest{Agent: name, Message: message})
}

func (c *Client) sendWorker(parent context.Context, callID string, a workerRequest) (string, error) {
	name, message := a.Agent, a.Message
	if name == "parent" {
		if c.owner == nil || a.Profile != "" || a.Provider != "" || a.Effort != "" || a.Model != "" || a.Instructions != "" {
			return "", errors.New("only an attached worker can send a plain message to its parent")
		}
		if len(c.j.AgentMail) >= 32 {
			return "", errors.New("parent message limit reached for this assignment")
		}
		return "Message sent to parent.", c.publishWorkerMail(clampText(message, 8<<10))
	}
	if c.j.ParentID != "" && (c.owner == nil || c.owner.owner != nil) {
		return "", errors.New("delegation requires an attached parent and supports two worker levels")
	}

	if _, err := c.collectReports(parent); err != nil {
		return "", err
	}
	c.children.mu.Lock()
	w := c.children.workers[name]
	busy := w != nil && w.cancel != nil
	full := w == nil && len(c.children.workers) >= maxChildren
	if w != nil && (a.Profile != "" || a.Provider != "" || a.Model != "" || a.Effort != "" || a.Instructions != "") {
		c.children.mu.Unlock()
		return "", errors.New("profile, provider, model, effort and instructions apply only when starting a worker")
	}
	if busy && !w.finishing {
		if w.steering.pendingCount()+len(w.late) >= 64 {
			c.children.mu.Unlock()
			return "", errors.New("worker message queue is full")
		}
		err := w.steering.Enqueue(message, nil)
		if errors.Is(err, ErrSteeringClosed) {
			w.late = append(w.late, Followup{Text: message})
			err = nil
		}
		w.wakeUp()
		c.children.mu.Unlock()
		return "Sent message to " + name + ".", err
	}
	var finished chan struct{}
	if busy {
		finished = w.done
	}
	c.children.mu.Unlock()
	if finished != nil {
		select {
		case <-finished:
		case <-parent.Done():
			return "", parent.Err()
		}
		if _, err := c.collectReports(parent); err != nil {
			return "", err
		}
	}
	if full {
		return "", fmt.Errorf("%d workers are already open for this parent; close an idle worker first", maxChildren)
	}
	if err := parent.Err(); err != nil {
		return "", err
	}
	if w == nil {
		profile, err := loadWorkerProfile(c.j.Workspace, a.Profile)
		if err != nil {
			return "", err
		}
		provider := c.j.Provider
		if profile != nil && profile.Provider != "" {
			provider = profile.Provider
		}
		if a.Provider != "" {
			provider = a.Provider
		}
		if !providers.IsProviderRef(provider) {
			return "", fmt.Errorf("unknown worker provider %q", provider)
		}
		model, effort := c.j.Model, c.j.Effort
		if provider != c.j.Provider {
			model, effort = "", ""
			if strings.HasPrefix(provider, "mod/") {
				choices, err := providers.ModChoices()
				if err != nil {
					return "", err
				}
				if !slices.ContainsFunc(choices, func(item providers.EndpointChoice) bool { return item.ID == provider }) {
					return "", errors.New("the selected mod provider is not enabled")
				}
			}
		}
		if profile != nil && (profile.Provider == "" || profile.Provider == provider) {
			if profile.Model != "" {
				model = profile.Model
			}
			if profile.Effort != "" {
				effort = profile.Effort
			}
		}
		if a.Model != "" {
			model = a.Model
		}
		if a.Effort != "" {
			effort = a.Effort
		}
		profile = inheritWorkerProfile(profile, c.j.WorkerProfile)
		id := makeID()
		child := journal{Version: 1, Summary: Summary{ID: id, Provider: provider, Workspace: c.j.Workspace, Model: model, Effort: effort, Title: "Worker · " + name, ParentID: c.ID}, AgentName: name, Mode: c.workerAccess(), AgentStatus: "idle", WorkerProfile: profile, AgentInstructions: a.Instructions}
		if provider == "claude" && (c.j.Native != nil || os.Getenv("DFX_CLAUDE_NATIVE") == "1") {
			child.Native = newNativeSession()
		}
		if err := saveJournal(&child); err != nil {
			return "", err
		}
		if err := c.childRefs(name, id); err != nil {
			_ = DeleteSession(id, child.Workspace)
			return "", err
		}
		w = &childWorker{id: id, name: name, provider: provider, status: "idle", purpose: workerPurpose(a.Instructions, a.Message)}
		c.children.mu.Lock()
		c.children.workers[name] = w
		c.children.mu.Unlock()
	}
	// Opening has its own journal lock. Refuse a child already open in another
	// tab/window and never borrow another parent's worker, provider or context.
	client, err := Open(parent, w.provider, c.j.Workspace, w.id, nil)
	if err != nil {
		return "", err
	}
	if client.j.ParentID != c.ID || client.j.AgentName != name {
		client.Close()
		return "", errors.New("worker belongs to a different parent")
	}
	client.j.AgentStatus, client.j.AgentResult, client.j.AgentCallID = "running", "", callID
	client.j.AgentMail = nil
	if err = saveJournal(&client.j); err != nil {
		client.Close()
		return "", err
	}
	client.complete = c.complete
	client.nativeRun = c.nativeRun
	client.review = c.review
	client.owner = c
	client.interactive = c.interactive
	client.questionGate = c.questionGate
	client.j.Mode = c.workerAccess()
	eventID := "worker-" + callID
	w.wake = make(chan struct{}, 1)
	client.emit = func(e Event) {
		if e.Kind == "report-ready" {
			w.wakeUp()
			return
		}
		if e.Kind == "permission" || e.Kind == "question" || e.Kind == "request-ended" {
			e.RequestID = name + "/" + e.RequestID
			e.ToolID = eventID + "/" + e.ToolID
			if e.Kind == "permission" {
				e.Text = "Worker " + name + " · " + e.Text
			}
			if e.Kind == "question" && len(e.Questions) > 0 {
				e.Questions = append([]Question(nil), e.Questions...)
				e.Questions[0].Question = "Worker " + name + " · " + e.Questions[0].Question
			}
			c.emit(e)
			return
		}
		if e.Kind != "tool" && e.Kind != "review" {
			return
		}
		e.ToolID = eventID + "/" + e.ToolID
		if e.Status == "running" {
			c.children.mu.Lock()
			w.activity = clampText(e.Text, 180)
			c.children.mu.Unlock()
			e.Text = name + " · " + e.Text
		}
		c.emit(e)
	}
	// The assignment belongs to the chat. Finishing the dispatching turn must
	// leave it running until completion, StopAgent or Client.Close.
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	done := make(chan struct{})
	queue := &SteeringQueue{}
	c.children.mu.Lock()
	w.client = client
	w.mail = nil
	w.deliveredMail = 0
	w.steering = queue
	w.finishing = false
	w.cancel, w.done, w.status, w.result, w.activity, w.callID = cancel, done, "running", "", "", callID
	c.children.mu.Unlock()
	c.emit(Event{Kind: "tool", ToolID: eventID, Status: "running", Text: "Worker · " + name})
	go func() {
		var err error
		var replies []string
		input := Followup{Text: message}
		for {
			start := len(client.j.Messages)
			err = client.RunInput(ctx, input, queue)
			var latest string
			if err == nil {
				for i := len(client.j.Messages) - 1; i >= start; i-- {
					m := client.j.Messages[i]
					if m.Role == "assistant" && len(m.Calls) == 0 {
						latest = clampText(m.Text, 12<<10)
						replies = append(replies, latest)
						break
					}
				}
			}
			hasReport, live := client.backgroundState()
			if latest != "" && (hasReport || live) {
				err = client.publishWorkerMail(latest)
				if err == nil {
					replies = replies[:len(replies)-1]
				}
			}
			var more bool
			input, queue, more = c.nextWorkerInput(ctx, w, client, queue, err == nil)
			if !more {
				break
			}
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		status, result := "done", ""
		if err != nil {
			status, result = "failed", err.Error()
			if ctx.Err() != nil {
				status = "stopped"
			}
		} else {
			result = clampText(strings.Join(replies, "\n\n"), 32<<10)
		}
		client.j.AgentStatus, client.j.AgentResult = status, result
		if e := saveJournal(&client.j); e != nil {
			status = "failed"
			result = "Save worker report: " + e.Error()
		}
		client.Close()
		cancel()
		display := "finished"
		if status != "done" {
			display = "failed"
		}
		c.children.mu.Lock()
		w.client = nil
		w.status, w.result, w.activity, w.cancel = status, result, "", nil
		close(done)
		c.children.signalLocked(w)
		c.children.mu.Unlock()
		c.emit(Event{Kind: "tool", ToolID: eventID, Status: display, Text: result})
		c.emit(Event{Kind: "report-ready"})
	}()
	b, _ := json.Marshal(childReport{Agent: name, Session: w.id, Status: "started"})
	return string(b), nil
}

func (c *Client) publishWorkerMail(message string) error {
	next := c.j
	next.AgentMail = append(append([]string(nil), c.j.AgentMail...), message)
	if err := saveJournal(&next); err != nil {
		return err
	}
	c.j = next
	c.owner.children.mu.Lock()
	w := c.owner.children.workers[c.j.AgentName]
	if w != nil && w.client == c {
		w.mail = append([]string(nil), next.AgentMail...)
		c.owner.children.signalLocked(w)
	}
	c.owner.children.mu.Unlock()
	c.owner.emit(Event{Kind: "report-ready"})
	return nil
}

// Keep a worker's chat alive between turns while its own children or monitors
// can still report. A newly delivered parent instruction takes precedence.
func (c *Client) nextWorkerInput(ctx context.Context, w *childWorker, client *Client, queue *SteeringQueue, allowReports bool) (Followup, *SteeringQueue, bool) {
	for {
		c.children.mu.Lock()
		pending := append(queue.CloseAndDrain(), w.late...)
		w.late = nil
		if ctx.Err() == nil && len(pending) != 0 {
			w.steering = NewSteeringQueue(pending[1:])
			c.children.mu.Unlock()
			return pending[0], w.steering, true
		}
		hasReport, live := client.backgroundState()
		if ctx.Err() == nil && allowReports && hasReport {
			w.steering = &SteeringQueue{}
			c.children.mu.Unlock()
			return ReportPrompt(), w.steering, true
		}
		if ctx.Err() != nil || !allowReports || !live {
			w.finishing, w.steering = true, nil
			c.children.mu.Unlock()
			return Followup{}, nil, false
		}
		c.children.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-w.wake:
		}
	}
}

// Reports augment the actual tool response that launched the job. They stay
// tool output on disk and in provider requests, including on resume.
func (c *Client) collectReports(ctx context.Context) (bool, error) {
	c.children.mu.Lock()
	defer c.children.mu.Unlock()
	if c.j.Native != nil {
		return c.collectNativeWorkers()
	}
	const mailPrefix = "\nWorker message (tool output): "
	var delivered []*childWorker
	var updated []*childWorker
	next := c.j
	changed := false
	for _, w := range c.children.workers {
		if w.callID == "" || (w.cancel != nil && len(w.mail) == 0) {
			continue
		}
		for i := len(next.Messages) - 1; i >= 0; i-- {
			m := next.Messages[i]
			if !workerResult(m, w.callID) {
				continue
			}
			count := strings.Count(m.Text, mailPrefix)
			if count >= len(w.mail) && w.cancel != nil {
				break
			}
			if !changed {
				next.Messages = append([]conversation.Message(nil), c.j.Messages...)
				changed = true
			}
			next.markReport(i)
			updated = append(updated, w)
			for n := count; n < len(w.mail); n++ {
				raw, _ := json.Marshal(w.mail[n])
				next.Messages[i].Text += mailPrefix + string(raw)
			}
			if w.cancel == nil {
				raw, err := json.Marshal(w.report())
				if err != nil {
					return false, err
				}
				next.Messages[i].Text += "\nWorker result (tool output): " + string(raw)
				delivered = append(delivered, w)
			}
			if m.SavedOutput != "" {
				next.Messages[i].SavedOutput += strings.TrimPrefix(next.Messages[i].Text, m.Text)
			}
			break
		}
	}
	if !changed {
		return false, nil
	}
	if err := saveJournal(&next); err != nil {
		return false, err
	}
	c.j = next
	for _, w := range updated {
		w.deliveredMail = len(w.mail)
	}
	for _, w := range delivered {
		w.callID = ""
	}
	return true, nil
}
