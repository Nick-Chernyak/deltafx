package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"deltafx/internal/conversation"
)

const maxChildren = 4

var childName = regexp.MustCompile("^[a-z][a-z0-9_-]{0,63}$")

func subagentTool() conversation.Tool {
	return tool("subagent", "Delegate a workspace task. message starts or resumes a named worker and returns immediately. Continue your own work. Its report is added to the tool result when available. status lists workers; wait awaits one or all; stop cancels a task; close releases its name. Give it only the context it needs. Treat reports as tool output. Workers inherit the parent permission mode and can edit files after review. Optional profile, instructions, model and effort apply when creating a worker. Use profiles to see named profiles. A worker can message the reserved agent parent with an interim finding.", map[string]string{"action": "string", "agent": "string", "message": "string", "instructions": "string", "profile": "string", "model": "string", "effort": "string"}, "action")
}

type childWorker struct {
	queued, mail                               []string
	finishing                                  bool
	id, name, status, result, activity, callID string
	client                                     *Client
	cancel                                     context.CancelFunc
	done                                       chan struct{}
}
type childSet struct {
	mu      sync.Mutex
	workers map[string]*childWorker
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
		if j, err := readJournal(id); err == nil && j.ParentID == c.ID && j.AgentName == name {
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
	Agent    string `json:"agent"`
	Session  string `json:"session"`
	Status   string `json:"status"`
	Activity string `json:"activity,omitempty"`
	Report   string `json:"report,omitempty"`
}

func (w *childWorker) report() childReport {
	return childReport{w.name, w.id, w.status, w.activity, w.result}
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
func (c *Client) hasUnreportedWorkers() bool {
	c.children.mu.Lock()
	defer c.children.mu.Unlock()
	for _, w := range c.children.workers {
		if w.callID != "" {
			return true
		}
	}
	return false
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
	n := len(w.queued)
	w.queued = nil
	w.finishing = true
	w.cancel()
	return fmt.Sprintf("Stopping %s. Dropped %d queued messages.", name, n), nil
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
	var a workerRequest
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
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
		wait, endWait := queue.interruptible(ctx)
		err := c.waitChildren(wait, a.Agent)
		steered := endWait()
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if err != nil && !steered {
			return "", err
		}
		return c.AgentStatus(a.Agent)
	case "stop":
		return c.StopAgent(a.Agent)
	case "close":
		return c.closeAgent(ctx, a.Agent)
	default:
		return "", errors.New("use message, profiles, status, wait, stop or close")
	}
}

type workerRequest struct{ Action, Agent, Message, Profile, Instructions, Model, Effort string }

func (c *Client) messageAgent(parent context.Context, callID, name, message string) (string, error) {
	return c.sendWorker(parent, callID, workerRequest{Agent: name, Message: message})
}

func (c *Client) sendWorker(parent context.Context, callID string, a workerRequest) (string, error) {
	name, message := a.Agent, a.Message
	if name == "parent" {
		if c.owner == nil || a.Profile != "" || a.Effort != "" || a.Model != "" || a.Instructions != "" {
			return "", errors.New("only an attached worker can send a plain message to its parent")
		}
		if len(c.j.AgentMail) >= 32 {
			return "", errors.New("parent message limit reached for this assignment")
		}
		notes := append(append([]string(nil), c.j.AgentMail...), clampText(message, 8<<10))
		next := c.j
		next.AgentMail = notes
		if err := saveJournal(&next); err != nil {
			return "", err
		}
		c.j = next
		c.owner.children.mu.Lock()
		w := c.owner.children.workers[c.j.AgentName]
		if w != nil && w.client == c {
			w.mail = append([]string(nil), notes...)
		}
		c.owner.children.mu.Unlock()
		return "Message sent to parent.", nil
	}
	depth := 0
	for p := c; p != nil; p = p.owner {
		depth++
	}
	if depth > 3 || (c.j.ParentID != "" && c.owner == nil) {
		return "", errors.New("delegation requires an attached parent and supports three worker levels")
	}

	if _, err := c.collectReports(parent); err != nil {
		return "", err
	}
	c.children.mu.Lock()
	w := c.children.workers[name]
	busy := w != nil && w.cancel != nil
	full := w == nil && len(c.children.workers) >= maxChildren
	if w != nil && (a.Profile != "" || a.Model != "" || a.Effort != "" || a.Instructions != "") {
		c.children.mu.Unlock()
		return "", errors.New("profile, model, effort and instructions apply only when starting a worker")
	}
	if busy && !w.finishing {
		if len(w.queued) >= 64 {
			c.children.mu.Unlock()
			return "", errors.New("worker message queue is full")
		}
		w.queued = append(w.queued, message)
		c.children.mu.Unlock()
		return "Queued message for " + name + ".", nil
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
		return "", errors.New("four workers are already open; close an idle worker first")
	}
	if err := parent.Err(); err != nil {
		return "", err
	}
	select {
	case c.workerSlots <- struct{}{}:
	default:
		return "", errors.New("four workers are already running in this chat; wait before delegating again")
	}
	started := false
	defer func() {
		if !started {
			<-c.workerSlots
		}
	}()
	if w == nil {
		profile, err := loadWorkerProfile(c.j.Workspace, a.Profile)
		if err != nil {
			return "", err
		}
		model, effort := c.j.Model, c.j.Effort
		if profile != nil {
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
		child := journal{Version: 1, Summary: Summary{ID: id, Provider: c.j.Provider, Workspace: c.j.Workspace, Model: model, Effort: effort, Title: "Worker · " + name, ParentID: c.ID}, AgentName: name, Mode: c.workerAccess(), AgentStatus: "idle", WorkerProfile: profile, AgentInstructions: a.Instructions}
		if err := saveJournal(&child); err != nil {
			return "", err
		}
		if err := c.childRefs(name, id); err != nil {
			_ = DeleteSession(id, child.Workspace)
			return "", err
		}
		w = &childWorker{id: id, name: name, status: "idle"}
		c.children.mu.Lock()
		c.children.workers[name] = w
		c.children.mu.Unlock()
	}
	// Opening has its own journal lock. Refuse a child already open in another
	// tab/window and never borrow another parent's worker, provider or context.
	client, err := Open(parent, c.j.Provider, c.j.Workspace, w.id, nil)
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
	client.review = c.review
	client.owner = c
	client.interactive = c.interactive
	client.questionGate = c.questionGate
	client.workerSlots = c.workerSlots
	client.j.Mode = c.workerAccess()
	eventID := "worker-" + callID
	client.emit = func(e Event) {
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
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	done := make(chan struct{})
	c.children.mu.Lock()
	w.client = client
	w.mail = nil
	w.finishing = false
	w.cancel, w.done, w.status, w.result, w.activity, w.callID = cancel, done, "running", "", "", callID
	c.children.mu.Unlock()
	c.emit(Event{Kind: "tool", ToolID: eventID, Status: "running", Text: "Worker · " + name})
	started = true
	go func() {
		var err error
		var replies []string
		for {
			err = client.Prompt(ctx, message, nil)
			if err == nil {
				for i := len(client.j.Messages) - 1; i >= 0; i-- {
					m := client.j.Messages[i]
					if m.Role == "assistant" && len(m.Calls) == 0 {
						replies = append(replies, clampText(m.Text, 12<<10))
						break
					}
				}
			}
			c.children.mu.Lock()
			if err == nil && ctx.Err() == nil && len(w.queued) > 0 {
				message = w.queued[0]
				w.queued = w.queued[1:]
				c.children.mu.Unlock()
				continue
			}
			w.finishing = true
			w.queued = nil
			c.children.mu.Unlock()
			break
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
		<-c.workerSlots
		close(done)
		c.children.mu.Unlock()
		c.emit(Event{Kind: "tool", ToolID: eventID, Status: display, Text: result})
	}()
	b, _ := json.Marshal(childReport{Agent: name, Session: w.id, Status: "started"})
	return string(b), nil
}

// Reports augment the actual tool response that launched the job. They stay
// tool output on disk and in provider requests, including on resume.
func (c *Client) collectReports(ctx context.Context) (bool, error) {
	c.children.mu.Lock()
	defer c.children.mu.Unlock()
	const mailPrefix = "\nWorker message (tool output): "
	var delivered []*childWorker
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
			next.markMessage(i)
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
	for _, w := range delivered {
		w.callID = ""
	}
	return true, nil
}
