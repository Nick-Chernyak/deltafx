// Package ui renders workspace tabs, chat history and interactive tool approvals.
package ui

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"deltafx/internal/images"
)

type Message struct{ Role, Text string }
type Chat struct {
	ID, Title, Provider       string
	BranchPath                string
	SessionID, BranchParentID string
	Messages                  []Message
}
type Workspace struct {
	ID, Path, Title, ActiveChat string
	Chats                       []Chat
	SavedBranchChats            []Chat
}
type State struct {
	WorkspaceSwitcher bool
	Workspaces        []Workspace
	ActiveWorkspace   string
}
type Option struct{ ID, Name, Kind string }
type Input struct {
	ID, Text string
	Images   []images.Image
}
type Event struct {
	Prompt                        *Input
	SessionID                     string
	ToolName, Input               string
	Path, Anchor                  string // show_document: canonical path and optional navigation target; Text holds the document.
	Questions                     []Question
	State                         *State
	ChatID, Kind, Text, RequestID string
	MessageID, ToolID, Status     string
	Options                       []Option
}
type Actions struct {
	Branches        func(chatID string) (BranchView, error)
	NewBranch       func(chatID, name string) (State, error)
	OpenBranch      func(chatID, targetSessionID string) (State, error)
	ActivateBranch  func(chatID string) error
	PublishBranch   func(chatID, publicationID, status, body string) error
	Usage           func(context.Context, string) (UsageReport, error)
	ForkPoints      func(chatID string) ([]ConfigValue, error)
	ForkBefore      func(chatID string, index int, includeWorkers *bool) (State, bool, error)
	ProviderOptions func() ([]Option, error)
	CachedSettings  func(string) []ConfigOption
	UndoPreview     func(chatID string) (UndoPreview, error)
	DeleteChat      func(chatID string) (State, error)
	Rename          func(workspaceID, chatID, title string) (State, error)
	CopyText        func(string) error
	History         func(workspaceID string) ([]HistoryItem, error)
	Resume          func(workspaceID, sessionID string) (State, error)
	AddWorkspace    func(string) (State, error)
	NewChat         func(workspaceID, provider string) (State, error)
	CloseTab        func(workspaceID, chatID string) (State, error)
	Select          func(workspaceID, chatID string) error
	Send            func(chatID, text string, pics []images.Image) error
	Steer           func(chatID, text string, pics []images.Image) error
	Withdraw        func(chatID string) (*Input, error)
	DraftReceived   func(sessionID, inputID string) error
	Cancel          func(chatID string) error
	CancelRequest   func(chatID, requestID string) error
	Answer          func(chatID, requestID, optionID string) error
	Activate        func(chatID string) error
	Login           func(provider string) *exec.Cmd
	Direct          func(chatID, name, arg string) (string, error)
	Configure       func(chatID, key, value string) ([]ConfigOption, error)
	InspectSettings func(chatID string) ([]ConfigOption, error)
	MCPCommand      func(workspaceID string, args []string) (*exec.Cmd, error)
	MCPChanged      func(workspaceID string, global bool)
	Events          <-chan Event
}

type entry struct {
	reviewStatus, reviewText, reviewInput string
	toolName, input                       string
	timing                                *toolTiming
	groupOpen                             bool
	Message
	id, status         string
	cacheWidth         int
	cacheLines         []string
	cacheDocumentSpans [][]documentSpan
}
type savedDraft struct {
	editor editor
	pics   []images.Image
}

// Tied to the visible turn so a delayed timer or a switch to another
// chat cannot confirm cancellation of unrelated work.
type stopGesture struct {
	thread *thread
	until  time.Time
	clear  bool
}

type thread struct {
	document      *documentPane
	dismissedDocs map[string]bool // manually closed previews, scoped to this tab
	approvalSince time.Time
	mode          string
	work          turnActivity
	feedback      turnFeedback
	openState     string
	question      *questionPage
	model, effort string
	settingsRev   uint64
	settings      []ConfigOption
	anchor        transcriptAnchor
	commandIndex  int
	draft         editor
	pics          []images.Image
	promptActive  bool
	sent          *savedDraft
	steering      []savedDraft
	waiting       []savedDraft
	history       []savedDraft
	historyBack   int
	historyDraft  savedDraft
	entries       []entry
	pending       []Event
	option        int
	details       int
	detailsPage   int
	busy          bool
	failed        bool
	cancelled     bool
	loading       bool
	reading       int
	scroll        int
	status        string
}

func (t *thread) hasDraft() bool {
	return len(t.draft.text) > 0 || len(t.pics) > 0
}

// Keep a newly typed draft in place when an earlier submission is returned.
func (t *thread) restoreDraft(d savedDraft) bool {
	if t.hasDraft() || t.reading > 0 {
		t.waiting = append(t.waiting, d)
		return false
	}
	t.draft, t.pics = d.editor, d.pics
	return true
}

func (t *thread) popSteering() (savedDraft, bool) {
	if len(t.steering) == 0 {
		return savedDraft{}, false
	}
	d := t.steering[0]
	t.steering[0] = savedDraft{}
	t.steering = t.steering[1:]
	return d, true
}

func (t *thread) finish(status string) {
	sent := t.sent
	t.sent = nil
	if status == "failed" && sent != nil {
		if t.restoreDraft(*sent) {
			t.status = "Draft restored. Enter to retry."
		}
		return
	}
	if !t.hasDraft() && t.reading == 0 && len(t.waiting) > 0 {
		t.switchDraft()
		t.status = "Previous draft restored."
	}
}

// A worker can still be waiting for its own answer after the parent's turn
// ends or replays. Its request-ended event owns that prompt's lifetime.
func (t *thread) finishParentRequests() {
	if t.question != nil && !strings.Contains(t.question.request, "/") {
		t.question = nil
	}
	if len(t.pending) > 0 && !strings.Contains(t.pending[0].RequestID, "/") {
		t.option, t.details = -1, 0
	}
	t.pending = slices.DeleteFunc(t.pending, func(e Event) bool { return !strings.Contains(e.RequestID, "/") })
}

func (t *thread) switchDraft() {
	if len(t.waiting) == 0 {
		return
	}
	next := t.waiting[0]
	t.waiting[0] = savedDraft{}
	t.waiting = t.waiting[1:]
	if t.hasDraft() {
		t.waiting = append(t.waiting, savedDraft{t.draft, t.pics})
	}
	t.draft, t.pics = next.editor, next.pics
	t.status = ""
}

type dialog struct {
	branch    branchPage
	usage     usagePage
	providers []Option
	rename    renameForm
	kind      string
	input     editor
	pick      int
	serial    int
	scroll    int
}

type Model struct {
	documentClick   dividerClick
	documentDrag    *documentPane
	documentTimer   bool
	transcriptCache visibleTranscript
	console         *consoleInput
	themeName       string
	userTone        string
	clock           func() time.Time
	alarm           *motionAlarm
	stopGesture     stopGesture
	reducedMotion   bool
	blurred         bool
	reuseTranscript bool
	nav             sidebar
	selection       *selection
	historyView     historyPage
	configView      *optionView
	mcp             mcpPanel
	skills          skillPanel
	state           State
	act             Actions
	threads         map[string]*thread
	dialog          dialog
	width, height   int
	status          string
	dialogSerial    int
}

func New(initial State, actions Actions) *Model {
	m := &Model{act: actions, threads: map[string]*thread{}, width: 80, height: 24, clock: time.Now, reducedMotion: prefersReducedMotion()}
	m.apply(initial)
	m.restoreTheme()
	return m
}

func (m *Model) apply(s State) {
	m.transcriptCache = visibleTranscript{}
	var oldActive string
	if c := activeChat(m.workspace()); c != nil {
		oldActive = c.ID
	}
	var keep tabRef
	if m.nav.focus {
		items := m.navItems()
		if m.nav.cursor >= 0 && m.nav.cursor < len(items) {
			keep = items[m.nav.cursor].target(m.state)
		}
	}
	if !s.WorkspaceSwitcher {
		// A restored catalog can contain other folders. Only the launch
		// folder owns visible tabs, pending badges and navigation shortcuts.
		i := slices.IndexFunc(s.Workspaces, func(w Workspace) bool { return w.ID == s.ActiveWorkspace })
		if i >= 0 {
			s.Workspaces = s.Workspaces[i : i+1 : i+1]
		} else {
			s.Workspaces = nil
		}
	}
	m.state = s
	if c := activeChat(m.workspace()); c != nil && c.ID != oldActive {
		m.revealChat(m.workspace(), c)
	}
	if m.dialog.kind == "dx" {
		if c := activeChat(m.workspace()); c == nil || c.ID != m.dialog.branch.chat {
			m.dialog = dialog{}
		}
	}
	if m.dialog.kind == "usage" {
		if c := activeChat(m.workspace()); c == nil || c.ID != m.dialog.usage.chat {
			m.closeUsage()
		}
	}
	if m.inlineRename() {
		if field, _ := m.dialog.rename.target.name(s); field == nil {
			m.dialog = dialog{}
			m.status = "The item you were renaming is no longer open."
		}
	}
	m.selection = nil
	live := make(map[string]*thread, len(m.threads))
	for _, w := range s.Workspaces {
		for _, c := range w.Chats {
			t := m.threads[c.ID]
			if t == nil {
				t = &thread{mode: "auto"}
				for _, item := range c.Messages {
					t.entries = append(t.entries, entry{Message: item})
				}
			}
			live[c.ID] = t
		}
	}
	m.threads = live
	if keep.workspace == "" {
		m.syncNavigator()
	} else {
		m.pointNavigator(keep)
	}
}

func (m *Model) workspace() *Workspace {
	for i := range m.state.Workspaces {
		if m.state.Workspaces[i].ID == m.state.ActiveWorkspace {
			return &m.state.Workspaces[i]
		}
	}
	return nil
}
func activeChat(w *Workspace) *Chat {
	if w != nil {
		for i := range w.Chats {
			if w.Chats[i].ID == w.ActiveChat {
				return &w.Chats[i]
			}
		}
	}
	return nil
}

type streamEvent struct{ event Event }

func next(ch <-chan Event) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return streamEvent{ev}
	}
}

func (m *Model) Init() tea.Cmd {
	// Input modes belong to the alternate screen that Bubble Tea has just opened.
	if m.console != nil {
		if err := m.console.start(); err != nil {
			m.console.failed(err)
			return tea.Quit
		}
	}
	return tea.Batch(next(m.act.Events), m.activate(), m.scheduleMotion())
}
func (m *Model) activate() tea.Cmd {
	c := activeChat(m.workspace())
	if c == nil {
		return nil
	}
	id := c.ID
	if m.act.Activate == nil {
		return m.inspectSettings(id)
	}
	open := func() tea.Msg {
		if err := m.act.Activate(id); err != nil {
			return issue{id, err}
		}
		return nil
	}
	return tea.Batch(open, m.inspectSettings(id))
}

type issue struct {
	id  string
	err error
}
type changed struct {
	state State
	err   error
}
type signedIn struct {
	provider string
	err      error
}
type pasted struct {
	id   string
	pics []images.Image
	text string
	err  error
}
type pathPaste struct {
	serial int
	text   string
	err    error
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if tick, ok := msg.(activityTick); ok {
		if tick.alarm == nil || tick.alarm != m.alarm {
			return m, nil
		}
		m.alarm = nil
		m.reuseTranscript = true
		return m, m.scheduleMotion()
	}
	m.reuseTranscript = false
	cmd := m.update(msg)
	return m, tea.Batch(cmd, m.scheduleMotion(), m.scheduleDocumentPoll())
}

func (m *Model) update(msg tea.Msg) tea.Cmd {
	switch v := msg.(type) {
	case documentPoll:
		m.documentTimer = false
		return m.refreshDocument()
	case documentRead:
		m.acceptDocument(v)
		return nil
	}
	if v, ok := msg.(forkOptions); ok {
		if m.dialog.kind != "fork-reading" || v.serial != m.dialog.serial {
			return nil
		}
		m.dialog = dialog{}
		if v.err != nil {
			m.status = v.err.Error()
			return nil
		}
		if len(v.options) == 0 {
			m.status = "Send a message before forking this chat."
			return nil
		}
		m.chooseSetting(v.chat, ConfigOption{ID: "fork-point", Name: "Fork before which message?", Options: v.options})
		return nil
	}
	if v, ok := msg.(forkCreated); ok {
		if v.ask {
			m.chooseSetting(v.chat, ConfigOption{ID: fmt.Sprintf("fork-workers/%d", v.index), Name: "Include this conversation’s workers?", Options: []ConfigValue{{Value: "no", Name: "Conversation only"}, {Value: "yes", Name: "Include workers"}}})
			return nil
		}
		return m.update(changed{state: v.state, err: v.err})
	}
	if v, ok := msg.(undoLoaded); ok {
		return m.undoLoaded(v)
	}
	if ok, cmd := m.skillsUpdate(msg); ok {
		return cmd
	}
	if ok, cmd := m.mcpUpdate(msg); ok {
		return cmd
	}
	switch v := msg.(type) {
	case branchOpened:
		m.dialog = dialog{}
		if v.err != nil {
			m.status = v.err.Error()
			return nil
		}
		m.status = ""
		m.apply(v.state)
		m.syncNavigator()
		return m.activateBranch()
	case branchesLoaded:
		return m.branchesReceived(v)
	case branchPublished:
		m.branchPublished(v)
	case usageLoaded:
		m.receiveUsage(v)
	case stopGesture:
		if m.stopGesture == v {
			m.stopGesture = stopGesture{}
		}
	case providerOptions:
		if m.dialog.kind == "provider" && m.dialog.serial == v.serial {
			if v.err != nil {
				m.status = v.err.Error()
			} else {
				m.dialog.providers = append(m.dialog.providers, v.items...)
			}
		}
	case historyLoaded:
		if m.dialog.kind == "history" && m.dialog.serial == v.serial {
			m.historyView = historyPage{items: v.items, err: v.err}
		}
	case copyResult:
		if t := m.threads[v.id]; t != nil {
			t.status = "Copied to clipboard."
			if v.err != nil {
				t.status = v.err.Error()
			}
		}
	case themeResult:
		m.themeReceived(v)
	case commandResult:
		return m.commandReceived(v)
	case configResult:
		return m.configReceived(v)
	case settingsLoaded:
		m.settingsLoaded(v)
	case questionPaste:
		t := m.threads[v.chat]
		if t != nil && t.question != nil && t.question.request == v.request && t.question.index == v.index && t.question.editing {
			if v.err != nil {
				t.question.notice = v.err.Error()
			} else {
				t.question.input.insert(plain(v.text))
			}
		}
	case tea.WindowSizeMsg:
		if m.width != v.Width || m.height != v.Height {
			m.resetDocumentGesture()
			m.selection = nil
		}
		m.width, m.height = max(1, v.Width), max(1, v.Height)
		m.showNavCursor(m.navItems())
	case tea.BlurMsg:
		m.resetDocumentGesture()
		m.stopGesture = stopGesture{}
		m.blurred = true
		m.nav.clearRenameClick()
	case tea.FocusMsg:
		m.blurred = false
	case streamEvent:
		if v.event.Kind == "show_document" {
			// A background turn must not replace the visible chat's document.
			if tab := activeChat(m.workspace()); tab != nil && tab.ID == v.event.ChatID {
				if d := m.prepareDocument(v.event.Path, v.event.Anchor, true); d != nil {
					d.revision++ // supersede any older poll; engine already validated these bytes
					m.acceptDocument(documentRead{chat: tab.ID, pane: d, revision: d.revision, canonical: v.event.Path, text: v.event.Text})
				}
			}
			return next(m.act.Events)
		}
		if v.event.Kind == "tabs" && v.event.State != nil {
			m.apply(*v.event.State)
			return tea.Batch(next(m.act.Events), m.activate())
		}
		m.record(v.event)
		return next(m.act.Events)
	case issue:
		if t := m.threads[v.id]; t != nil {
			t.status = v.err.Error()
		} else {
			m.status = v.err.Error()
		}
	case renameResult:
		m.renamed(v)
	case changed:
		m.dialog = dialog{}
		if v.err != nil {
			m.status = v.err.Error()
			break
		}
		m.status = ""
		m.apply(v.state)
		return m.activate()
	case signedIn:
		if v.err != nil {
			m.status = fmt.Sprintf("%s sign-in: %v", v.provider, v.err)
			break
		}
		m.status = v.provider + " sign-in finished"
		return m.activate()
	case pasted:
		t := m.threads[v.id]
		if t == nil {
			break
		}
		t.reading = max(0, t.reading-1)
		if v.err != nil {
			t.status = v.err.Error()
			break
		}
		if len(v.pics) > 0 {
			pics := append(t.pics, v.pics...)
			if err := images.ValidateBatch(pics); err != nil {
				t.status = err.Error()
				break
			}
			t.pics = pics
			t.status = ""
		} else if v.text != "" {
			t.draft.insert(plain(v.text))
		} else {
			t.status = "Clipboard is empty."
		}
	case pathPaste:
		if m.dialog.serial != v.serial {
			break
		}
		if m.dialog.kind == "dx" && m.dialog.branch.page != "report" {
			break
		}
		if v.err != nil {
			m.status = v.err.Error()
			break
		}
		if m.dialog.kind == "rename" {
			if !m.dialog.rename.saving {
				m.insertName(v.text)
			}
		} else {
			m.dialog.input.insert(plain(v.text))
		}
	case tea.MouseMsg:
		m.stopGesture = stopGesture{}
		return m.mouse(v)
	case tea.KeyMsg:
		return m.key(v)
	}
	return nil
}

func (m *Model) record(ev Event) {
	t := m.threads[ev.ChatID]
	if t == nil {
		return
	}
	if m.stopGesture.thread == t {
		switch ev.Kind {
		case "done", "reset", "steer-started", "question", "permission", "request-ended", "busy", "background-started":
			m.stopGesture = stopGesture{}
		}
	}
	switch ev.Kind {
	case "mode":
		t.mode = ev.Text
	case "model":
		if ev.Text != "" {
			t.model = line(ev.Text)
		}
		if ev.Status != "" {
			t.effort = line(ev.Status)
		}
	case "reset":
		t.history, t.historyBack, t.historyDraft = nil, 0, savedDraft{}
		t.openState = ""
		t.failed = false
		t.cancelled = false
		t.feedback = turnFeedback{}
		t.finishParentRequests()
		t.entries = nil
		t.loading = true
		t.scroll = 0
		t.anchor = transcriptAnchor{}
		m.trackTool(ev.ChatID, -1)
	case "viewing":
		t.loading = false
		t.openState = "viewing"
		t.status = "Open in another window. F5 to retry, /fork to continue in a copy."
	case "open-error":
		t.loading = false
		t.openState = "unavailable"
		t.status = ev.Text + " · F5 to retry."
	case "ready":
		t.openState = ""
		t.loading = false
		t.status = ""
	case "title":
		m.setChatTitle(ev.ChatID, ev.Text)
	case "request-ended":
		if t.question != nil && t.question.request == ev.RequestID {
			t.question = nil
		}
		for i, p := range t.pending {
			if p.RequestID == ev.RequestID {
				t.pending = append(t.pending[:i], t.pending[i+1:]...)
				if i == 0 {
					t.option = -1
					t.details = 0
				}
				break
			}
		}
	case "permission":
		if len(t.pending) == 0 {
			t.approvalSince = m.now()
			t.option = -1
			t.details = 0
		}
		// A stray Enter does nothing. Make the first explicit choice fail closed.
		for i, opt := range ev.Options {
			if opt.ID == "deny" || strings.HasPrefix(opt.Kind, "reject") {
				if i != 0 {
					options := make([]Option, 0, len(ev.Options))
					options = append(options, opt)
					options = append(options, ev.Options[:i]...)
					ev.Options = append(options, ev.Options[i+1:]...)
				}
				break
			}
		}
		t.pending = append(t.pending, ev)
	case "background-started":
		t.promptActive = true
		t.startActivity(m.now())
		t.busy = true
	case "busy":
		t.startActivity(m.now())
		t.busy = true
	case "phase":
		if t.busy {
			t.work.phase = ev.Text
		}
	case "question":
		if len(ev.Questions) > 0 {
			t.question = newQuestion(ev)
		}
	case "done":
		t.completeFeedback(ev.Status, m.now())
		t.finishParentRequests()
		t.failed = ev.Status == "failed"
		t.cancelled = ev.Status == "cancelled"
		t.busy, t.promptActive = false, false
		if t.status == "Stopping turn…" {
			t.status = ""
		}
		t.finish(ev.Status)
		if ev.Status == "failed" {
			m.receivedDraft(t, ev.SessionID, ev.RequestID)
		}
	case "steer-applied":
		// Only the journalled event enters history, at its actual position
		// between assistant steps. Replay emits the same text as a user row.
		if ev.MessageID != "" {
			for i := len(t.entries) - 1; i >= 0; i-- {
				if e := &t.entries[i]; e.Role == "user" && e.id == ev.MessageID {
					return
				}
			}
		}
		t.popSteering()
		// The engine saved this follow-up, and thus also the original user
		// message. A later provider error must not offer that old prompt again.
		t.sent = nil
		t.entries = append(t.entries, entry{Message: Message{"user", ev.Text}, id: ev.MessageID})
	case "steer-returned":
		d, ok := t.popSteering()
		if !ok && ev.Prompt != nil {
			d, ok = draftFromInput(ev.Prompt), true
		}
		if ok && t.restoreDraft(d) {
			t.status = "Unsent follow-up restored. Enter to send."
		}
		if ev.Prompt != nil {
			m.receivedDraft(t, ev.SessionID, ev.Prompt.ID)
		}
	case "restore-input":
		if ev.Prompt != nil {
			t.restoreDraft(draftFromInput(ev.Prompt))
			t.status = "Recovered unsent input."
			m.receivedDraft(t, ev.SessionID, ev.Prompt.ID)
		}
	case "steer-started":
		// The engine promoted the oldest accepted input to a fresh turn.
		// The composer can already contain later, unsubmitted text or images.
		t.finishParentRequests()
		t.busy, t.promptActive = false, false
		t.sent = nil
		d, ok := t.popSteering()
		if !ok {
			d.editor.insert(ev.Text)
		}
		m.startPrompt(t, d)
	case "error":
		t.feedback.failed = true
		t.feedback.finished = time.Time{}
		t.entries = append(t.entries, entry{Message: Message{"error", ev.Text}})
	case "review":
		for i := len(t.entries) - 1; i >= 0; i-- {
			e := &t.entries[i]
			if e.Role != "tool" || e.id != ev.ToolID {
				continue
			}
			e.reviewStatus, e.reviewText = ev.Status, ev.Text
			if ev.Input != "" {
				e.reviewInput = ev.Input
			}
			if t.busy && !t.loading {
				heading, _, _ := strings.Cut(e.Text, "\n")
				if ev.Status == "checking" {
					t.work.phase = "Reviewing " + heading
				} else {
					t.work.phase = heading
				}
			}
			e.cacheLines = nil
			break
		}
	case "tool":
		if t.busy && !t.loading && (ev.Status == "running" || ev.Status == "in_progress") {
			t.work.phase = ev.Text
		}
		if ev.ToolID != "" {
			for i := len(t.entries) - 1; i >= 0; i-- {
				e := &t.entries[i]
				if e.Role != "tool" || e.id != ev.ToolID {
					continue
				}
				if ev.Status != "" {
					e.status = ev.Status
				}
				if ev.ToolName != "" {
					e.toolName = ev.ToolName
				}
				if ev.Input != "" {
					e.input = ev.Input
				}
				if ev.Text != "" && (ev.Text != e.Text || ev.Status != "running") {
					e.Text += "\n" + ev.Text
				}
				if t.busy && !t.loading {
					e.timeTool(ev.Status, m.now())
				}
				e.cacheLines = nil
				return
			}
		}
		e := entry{Message: Message{"tool", ev.Text}, id: ev.ToolID, status: ev.Status, toolName: ev.ToolName, input: ev.Input}
		if t.busy && !t.loading {
			e.timeTool(ev.Status, m.now())
		}
		t.entries = append(t.entries, e)
		m.trackTool(ev.ChatID, len(t.entries)-1)
	case "text", "thought", "user", "notice":
		if ev.Kind == "user" && ev.Prompt != nil {
			t.history = append(t.history, draftFromInput(ev.Prompt))
		}
		if ev.Kind == "text" && t.busy && !t.loading {
			t.work.phase = "Writing reply"
		}
		if ev.Text == "" && (ev.Kind != "text" || ev.Status != "replace" || ev.MessageID == "") {
			return
		}
		last := len(t.entries) - 1
		if ev.MessageID != "" {
			for i := last; i >= 0; i-- {
				e := &t.entries[i]
				if e.id == ev.MessageID && e.Role == ev.Kind {
					if ev.Kind == "text" && ev.Status == "replace" {
						e.Text = ev.Text
					} else {
						e.Text += ev.Text
					}
					e.cacheLines = nil
					return
				}
			}
		} else if (ev.Kind == "text" || ev.Kind == "thought") && last >= 0 && t.entries[last].Role == ev.Kind && t.entries[last].id == "" {
			e := &t.entries[last]
			e.Text += ev.Text
			e.cacheLines = nil
			return
		}
		if ev.Text != "" {
			t.entries = append(t.entries, entry{Message: Message{ev.Kind, ev.Text}, id: ev.MessageID})
		}
	}
}

func (m *Model) choose(wi, ci int) tea.Cmd {
	if wi < 0 || wi >= len(m.state.Workspaces) {
		return nil
	}
	w := &m.state.Workspaces[wi]
	id := w.ActiveChat
	if ci >= 0 && ci < len(w.Chats) {
		id = w.Chats[ci].ID
	}
	if m.state.ActiveWorkspace == w.ID && id == w.ActiveChat {
		return nil
	}
	if m.act.Select != nil {
		if err := m.act.Select(w.ID, id); err != nil {
			m.status = err.Error()
			return nil
		}
	}
	m.selection = nil
	m.state.ActiveWorkspace, w.ActiveChat = w.ID, id
	if ci >= 0 && ci < len(w.Chats) {
		m.revealChat(w, &w.Chats[ci])
	}
	m.syncNavigator()
	m.status = ""
	if w.linkedChat(activeChat(w)) {
		return m.activateBranch()
	}
	return m.activate()
}

func (m *Model) activateBranch() tea.Cmd {
	c := activeChat(m.workspace())
	if c == nil || m.act.ActivateBranch == nil {
		return nil
	}
	id := c.ID
	return func() tea.Msg {
		if err := m.act.ActivateBranch(id); err != nil {
			return issue{id, err}
		}
		return nil
	}
}

func (m *Model) cycle(workspace bool, delta int) tea.Cmd {
	if workspace && !m.state.WorkspaceSwitcher {
		return nil
	}
	ws := m.state.Workspaces
	for wi, w := range ws {
		if w.ID != m.state.ActiveWorkspace {
			continue
		}
		if workspace {
			return m.choose((wi+delta+len(ws))%len(ws), -1)
		}
		for ci, c := range w.Chats {
			if c.ID == w.ActiveChat {
				return m.choose(wi, (ci+delta+len(w.Chats))%len(w.Chats))
			}
		}
	}
	return nil
}

func (m *Model) begin(kind string) {
	if kind == "close" && !m.state.WorkspaceSwitcher {
		if activeChat(m.workspace()) == nil {
			return
		}
		kind = "close-confirm"
	}
	m.nav.clearRenameClick()
	m.dialogSerial++
	m.dialog = dialog{kind: kind, serial: m.dialogSerial}
	m.status = ""
	if kind == "provider" || kind == "login" {
		m.dialog.providers = []Option{{ID: "claude", Name: "Claude Code"}, {ID: "codex", Name: "Codex"}}
	}
	if c := activeChat(m.workspace()); (kind == "login" || kind == "provider") && c != nil && c.Provider == "codex" {
		m.dialog.pick = 1
	}
	if kind == "close" && activeChat(m.workspace()) == nil {
		m.dialog.pick = 1
	}
}

type providerOptions struct {
	serial int
	items  []Option
	err    error
}

func (m *Model) providerPicker() tea.Cmd {
	m.begin("provider")
	serial := m.dialog.serial
	if m.act.ProviderOptions == nil {
		return nil
	}
	return func() tea.Msg { items, err := m.act.ProviderOptions(); return providerOptions{serial, items, err} }
}

func (m *Model) handleDialog(k tea.KeyMsg) tea.Cmd {
	d := &m.dialog
	if d.kind == "dx" {
		return m.branchKey(k)
	}
	if d.kind == "usage" {
		return m.usageKey(k)
	}
	if d.kind == "rename" {
		return m.renameKey(k)
	}
	if d.kind == "history" {
		return m.historyKey(k)
	}
	if d.kind == "commands" || d.kind == "config-choice" || d.kind == "cmd-output" || d.kind == "cmd-wait" {
		return m.commandDialog(k)
	}
	if strings.HasPrefix(d.kind, "skill-") {
		return m.skillsKey(k)
	}
	if strings.HasPrefix(d.kind, "mcp-") {
		return m.mcpKey(k)
	}
	if d.kind == "working" {
		return nil
	}
	if k.Type == tea.KeyEsc || ((k.String() == "f1" || k.String() == "ctrl+g") && d.kind == "keys") {
		m.dialog = dialog{}
		return nil
	}
	switch d.kind {
	case "tool-log":
		return m.toolLogKey(k)
	case "keys":
		step := max(1, m.height-6)
		switch k.String() {
		case "pgup", "up":
			d.scroll = max(0, d.scroll-step)
		case "pgdown", "down":
			d.scroll += step
		}
		return nil
	case "quit":
		if k.String() == "y" {
			return tea.Quit
		}
		if k.String() == "n" {
			m.dialog = dialog{}
		}
	case "close":
		switch k.String() {
		case "tab", "shift+tab", "up", "down", "left", "right":
			if activeChat(m.workspace()) != nil {
				d.pick = 1 - d.pick
			}
		case "enter":
			d.kind = "close-confirm"
		}
	case "close-confirm":
		if k.String() == "n" {
			m.dialog = dialog{}
			return nil
		}
		if k.String() != "y" || m.act.CloseTab == nil {
			return nil
		}
		w := m.workspace()
		if w == nil {
			m.dialog = dialog{}
			return nil
		}
		wid, id := w.ID, ""
		if d.pick == 0 {
			id = w.ActiveChat
		}
		if !m.state.WorkspaceSwitcher && id == "" {
			m.dialog = dialog{}
			return nil
		}
		m.dialog = dialog{kind: "working"}
		return func() tea.Msg { s, err := m.act.CloseTab(wid, id); return changed{s, err} }
	case "provider", "login":
		n := len(d.providers)
		if n == 0 {
			return nil
		}
		switch k.String() {
		case "tab", "down", "right":
			d.pick = (d.pick + 1) % n
		case "shift+tab", "up", "left":
			d.pick = (d.pick + n - 1) % n
		case "1":
			d.pick = 0
		case "2":
			d.pick = 1
		case "l", "enter":
			p := d.providers[d.pick].ID
			if k.String() == "l" && p != "claude" && p != "codex" {
				m.status = "Authentication is configured by this mod."
				return nil
			}
			if d.kind == "login" || k.String() == "l" {
				m.dialog = dialog{}
				if m.act.Login == nil {
					return nil
				}
				cmd := m.act.Login(p)
				if cmd == nil {
					m.status = "Sign-in unavailable for " + p
					return nil
				}
				return m.loginCommand(cmd, p)
			}
			w := m.workspace()
			if w == nil || m.act.NewChat == nil {
				return nil
			}
			id := w.ID
			m.dialog = dialog{kind: "working"}
			return func() tea.Msg { s, err := m.act.NewChat(id, p); return changed{s, err} }
		}
	case "workspace", "file":
		if k.String() == "f4" || k.String() == "ctrl+p" || k.String() == "ctrl+v" {
			serial := d.serial
			return func() tea.Msg { s, err := images.ClipboardText(); return pathPaste{serial, s, err} }
		}
		if k.Type != tea.KeyEnter || k.Alt {
			d.input.key(k)
			return nil
		}
		input := strings.TrimSpace(string(d.input.text))
		if input == "" {
			return nil
		}
		if d.kind == "workspace" && m.act.AddWorkspace != nil {
			input = strings.Trim(input, "\"")
			m.dialog = dialog{kind: "working"}
			return func() tea.Msg { s, err := m.act.AddWorkspace(input); return changed{s, err} }
		}
		if d.kind == "file" {
			w := m.workspace()
			c := activeChat(w)
			m.dialog = dialog{}
			if c != nil {
				m.threads[c.ID].reading++
				return loadPaths(c.ID, w.Path, splitPaths(input))
			}
		}
	}
	return nil
}

func (m *Model) key(k tea.KeyMsg) tea.Cmd {
	m.resetDocumentGesture()
	if k.Type != tea.KeyEsc || m.dialog.kind != "" || m.nav.focus || m.selection != nil {
		m.stopGesture = stopGesture{}
	}
	if m.dialog.kind != "" {
		return m.handleDialog(k)
	}
	if s := m.selection; s != nil {
		switch k.String() {
		case "ctrl+c", "ctrl+shift+c", "f8":
			if text := s.text(); text != "" {
				m.selection = nil
				return m.copyChatText(s.id, text)
			}
			m.selection = nil
			return nil
		case "esc":
			m.selection = nil
			return nil
		default:
			m.selection = nil
		}
	}
	if k.Type == tea.KeyCtrlC {
		return nil
	}
	if k.String() == "f8" || k.String() == "ctrl+shift+c" {
		if c := activeChat(m.workspace()); c != nil {
			return m.copyPicker(c.ID)
		}
		return nil
	}
	if m.documentKey(k) {
		return nil
	}
	if handled, cmd := m.navKey(k); handled {
		return cmd
	}
	w := m.workspace()
	c := activeChat(w)
	var t *thread
	if c != nil {
		t = m.threads[c.ID]
	}
	if t != nil && t.question == nil && len(t.pending) == 0 && !(t.historyBack > 0 && (k.Type == tea.KeyUp || k.Type == tea.KeyDown)) {
		if ok, cmd := m.commandKey(k, t, c); ok {
			return cmd
		}
	}
	switch k.String() {
	case "f1", "ctrl+g":
		m.begin("keys")
		return nil
	case "ctrl+y":
		return m.historyCommand("")
	case "ctrl+d", "f7":
		if t != nil {
			m.openTools(t)
		}
		return nil
	case "ctrl+o":
		if m.state.WorkspaceSwitcher {
			m.begin("workspace")
		}
		return nil
	case "ctrl+t":
		if w != nil {
			return m.providerPicker()
		}
		if m.state.WorkspaceSwitcher {
			m.begin("workspace")
		}
		return nil
	case "ctrl+l":
		m.begin("login")
		return nil
	case "ctrl+k":
		if w != nil && m.act.CloseTab != nil {
			m.begin("close")
		}
		return nil
	case "ctrl+q":
		for _, other := range m.threads {
			if other.busy || other.hasDraft() || len(other.waiting) > 0 {
				m.begin("quit")
				return nil
			}
		}
		return tea.Quit
	case "tab":
		return m.cycle(false, 1)
	case "shift+tab":
		return m.cycle(false, -1)
	case "f6", "alt+right", "ctrl+b":
		return m.cycle(true, 1)
	case "alt+left":
		return m.cycle(true, -1)
	}
	if t == nil {
		return nil
	}
	if t.question != nil {
		return m.questionKey(c.ID, t, k)
	}
	if len(t.pending) > 0 {
		p := t.pending[0]
		switch k.String() {
		case "pgup":
			t.details = max(0, t.details-max(1, t.detailsPage))
		case "pgdown":
			step := t.detailsPage
			if step == 0 {
				step = max(1, m.height/4)
			}
			t.details += step
		case "left", "up":
			t.option = max(0, t.option-1)
		case "right", "down":
			t.option = min(max(0, len(p.Options)-1), t.option+1)
		case "enter":
			if len(p.Options) > 0 && m.act.Answer != nil {
				if t.option < 0 {
					return nil
				}
				if err := m.act.Answer(c.ID, p.RequestID, p.Options[t.option].ID); err != nil {
					t.status = err.Error()
					return nil
				}
				t.status = ""
				m.record(Event{ChatID: c.ID, Kind: "notice", Text: "Decision sent · " + line(p.Options[t.option].Name)})
				t.pending = t.pending[1:]
				t.option = -1
				t.details = 0
			}
		case "esc":
			return m.cancelRequest(c.ID, t, p.RequestID)
		}
		return nil
	}
	switch k.String() {
	case "up", "down":
		return m.browseInput(c.ID, t, k)
	case "f9":
		t.toggleToolGroups()
	case "f5":
		if t.openState != "" {
			return m.activate()
		}
	case "f4", "ctrl+v", "alt+v", "ctrl+p", "shift+insert":
		t.reading++
		return pasteClipboard(c.ID)
	case "f2", "ctrl+f":
		m.begin("file")
	case "ctrl+x":
		if n := len(t.pics); n > 0 {
			t.pics = t.pics[:n-1]
			t.status = ""
		}
	case "ctrl+r":
		if t.reading == 0 {
			t.switchDraft()
		}
	case "esc":
		if t.busy {
			if accepted, cmd := m.pressEscape(t, false); !accepted {
				return cmd
			}
			return m.cancel(c.ID, t)
		}
		if t.hasDraft() && t.reading == 0 {
			if accepted, cmd := m.pressEscape(t, true); !accepted {
				return cmd
			}
			t.draft, t.pics = editor{}, nil
		}
		t.status = ""
		m.status = ""
	case "pgup":
		t.scroll += max(1, m.height/2)
	case "pgdown":
		t.scroll = max(0, t.scroll-max(1, m.height/2))
	case "ctrl+end":
		t.scroll = 0
	case "enter":
		if t.reading > 0 || (strings.TrimSpace(string(t.draft.text)) == "" && len(t.pics) == 0) {
			return nil
		}
		if t.openState != "" {
			t.status = "F5 to reopen this chat, /fork for an independent copy. Draft kept."
			return nil
		}
		if t.busy {
			if !t.promptActive || m.act.Steer == nil {
				t.status = "Wait for this operation to finish, then press Enter. Draft kept."
				return nil
			}
			if err := m.act.Steer(c.ID, string(t.draft.text), t.pics); err != nil {
				t.status = err.Error()
				return nil
			}
			t.steering = append(t.steering, savedDraft{t.draft, t.pics})
			t.rememberInput()
			t.draft, t.pics = editor{}, nil
			t.status, m.status = "", ""
			return nil
		}
		if m.act.Send == nil {
			return nil
		}
		if err := m.act.Send(c.ID, string(t.draft.text), t.pics); err != nil {
			t.status = err.Error()
			return nil
		}
		m.startPrompt(t, savedDraft{t.draft, t.pics})
		t.rememberInput()
		t.draft = editor{}
		t.pics = nil
		m.status = ""
		return nil
	default:
		if k.Paste {
			if len(k.Runes) == 0 {
				t.reading++
				id := c.ID
				return func() tea.Msg {
					pics, err := images.Clipboard()
					return pasted{id: id, pics: pics, err: err}
				}
			}
			if paths := droppedPaths(string(k.Runes)); len(paths) > 0 {
				t.reading++
				return loadPaths(c.ID, w.Path, paths)
			}
		}
		t.draft.key(k)
	}
	return nil
}

// Ordinary work requires two presses in one second. Clearing a draft uses
// the shorter half-second gesture, and can never confirm stopping a turn.
func (m *Model) pressEscape(t *thread, clear bool) (bool, tea.Cmd) {
	now := m.now()
	if g := m.stopGesture; g.thread == t && g.clear == clear && !now.After(g.until) {
		m.stopGesture = stopGesture{}
		return true, nil
	}
	delay := time.Second
	if clear {
		delay /= 2
	}
	g := stopGesture{thread: t, until: now.Add(delay), clear: clear}
	m.stopGesture = g
	return false, tea.Tick(delay, func(time.Time) tea.Msg { return g })
}

func (m *Model) cancelRequest(id string, t *thread, request string) tea.Cmd {
	m.stopGesture = stopGesture{}
	if m.act.CancelRequest == nil {
		return m.cancel(id, t)
	}
	if err := m.act.CancelRequest(id, request); err != nil {
		t.status = err.Error()
		if t.question != nil {
			t.question.notice = t.status
		}
	}
	return nil
}

func (m *Model) startPrompt(t *thread, d savedDraft) {
	display := string(d.editor.text)
	if len(d.pics) > 0 {
		var names []string
		for _, p := range d.pics {
			names = append(names, p.Name)
		}
		display = strings.TrimRight(display, "\n") + "\n▧ " + strings.Join(names, " · ")
	}
	t.entries = append(t.entries, entry{Message: Message{"user", strings.TrimSpace(display)}})
	t.sent = &d
	t.startActivity(m.now())
	t.busy, t.promptActive = true, true
	t.scroll = 0
	t.status = ""
}

func (m *Model) cancel(id string, t *thread) tea.Cmd {
	m.stopGesture = stopGesture{}
	if m.act.Cancel != nil {
		if err := m.act.Cancel(id); err != nil {
			t.status = err.Error()
		} else {
			t.status = "Stopping turn…"
		}
	}
	return nil
}

func (m *Model) mouse(v tea.MouseMsg) tea.Cmd {
	if m.width < 22 || m.height < 12 {
		return nil
	}
	if v.Action == tea.MouseActionPress && (v.X < 0 || v.X >= m.railWidth()) {
		m.nav.clearRenameClick()
	}
	if m.dialog.kind != "" {
		m.resetDocumentGesture()
		if (m.dialog.kind == "tool-log" || m.dialog.kind == "usage") && tea.MouseEvent(v).IsWheel() {
			if v.Button == tea.MouseButtonWheelDown {
				m.dialog.scroll += 3
			} else {
				m.dialog.scroll = max(0, m.dialog.scroll-3)
			}
			return nil
		}
		if m.dialog.kind == "config-choice" || m.dialog.kind == "history" || m.dialog.kind == "commands" || m.dialog.kind == "dx" {
			left, width := m.paneGeometry()
			v.X -= left
			pane := *m
			pane.width = width
			start, _ := pane.visiblePanel()
			v.Y -= start
			if v.X >= 0 && v.X < width && v.Y >= 0 {
				if m.dialog.kind == "dx" {
					return m.branchMouse(v)
				}
				return m.selectorMouse(v)
			}
		}
		return nil
	}
	if m.documentMouse(v) {
		return nil
	}
	if handled, cmd := m.composerClick(v); handled {
		return cmd
	}
	if divider, _, ok := m.documentGeometry(); ok && divider < 0 {
		return nil
	} // No transcript or rail below the document.
	if handled, cmd := m.selectMouse(v); handled {
		return cmd
	}
	if handled, cmd := m.navMouse(v); handled {
		return cmd
	}
	if tea.MouseEvent(v).IsWheel() {
		if c := activeChat(m.workspace()); c != nil {
			t := m.threads[c.ID]
			switch v.Button {
			case tea.MouseButtonWheelUp:
				t.scroll += 3
			case tea.MouseButtonWheelDown:
				t.scroll = max(0, t.scroll-3)
			}
		}
	}
	if v.Button != tea.MouseButtonLeft || v.Action != tea.MouseActionPress {
		return nil
	}
	m.nav.focus = false
	left, _ := m.paneGeometry()
	x := v.X - left
	if v.Y == 0 && m.railWidth() == 0 && x >= 0 && x < ansi.StringWidth(sidebarOpener()) {
		m.nav.focus = true
		m.syncNavigator()
		return nil
	}

	return nil
}

func workName(path string) string {
	base := filepath.Base(path)
	if base == "." || base == string(filepath.Separator) {
		return path
	}
	return base
}
