package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"deltafx/internal/catalog"
	"deltafx/internal/engine"
	"deltafx/internal/images"
	"deltafx/internal/mcp"
	"deltafx/internal/providers"
	"deltafx/internal/ui"
)

type chatProcess struct {
	client      *engine.Client
	loading     bool
	working     bool
	publishing  bool
	reportReady bool
	cancel      context.CancelFunc
	steering    *engine.SteeringQueue
	// Input admitted after the engine closed this queue and before the app
	// published turn completion. It follows everything still in steering.
	late []engine.Followup
}

type app struct {
	ctx      context.Context
	stop     context.CancelFunc
	store    *catalog.Store
	exe      string
	folderID string // Set at launch in single-folder mode, independently of other windows.
	events   chan ui.Event
	mu       sync.Mutex
	chats    map[string]*chatProcess
	wg       sync.WaitGroup
}

func newApp(store *catalog.Store, exe string) *app {
	ctx, stop := context.WithCancel(context.Background())
	return &app{ctx: ctx, stop: stop, store: store, exe: exe, events: make(chan ui.Event, 128), chats: make(map[string]*chatProcess)}
}

func (a *app) screenState(st catalog.State) ui.State {
	state := ui.State{ActiveWorkspace: st.ActiveWorkspace, WorkspaceSwitcher: a.folderID == ""}
	if a.folderID != "" {
		state.ActiveWorkspace = a.folderID
		all := st.Workspaces
		st.Workspaces = nil
		for i := range all {
			if all[i].ID == a.folderID {
				st.Workspaces = all[i : i+1]
				break
			}
		}
	}
	var saved map[string][]engine.Summary
	for _, w := range st.Workspaces {
		ws := ui.Workspace{ID: w.ID, Path: w.Path, Title: w.Title, ActiveChat: w.ActiveChat}
		hasSessions := false
		for _, c := range w.Chats {
			hasSessions = hasSessions || c.Session != ""
			ws.Chats = append(ws.Chats, ui.Chat{ID: c.ID, SessionID: c.Session, Title: c.Title, Provider: c.Provider})
		}
		if hasSessions {
			if saved == nil {
				saved = sidebarSessions(st)
			}
			populateBranchTree(&ws, saved[strings.ToLower(w.Path)])
		}
		state.Workspaces = append(state.Workspaces, ws)
	}
	return state
}

func (a *app) actions() ui.Actions {
	return ui.Actions{
		ForkPoints: a.forkPoints, ForkBefore: a.forkBefore,
		Branches: a.branches, NewBranch: a.newBranch, OpenBranch: a.openBranch, PublishBranch: a.publishBranch,
		ActivateBranch: func(id string) error { return a.activateChat(id, false) },
		ProviderOptions: func() ([]ui.Option, error) {
			choices, err := providers.ModChoices()
			var opts []ui.Option
			for _, p := range choices {
				opts = append(opts, ui.Option{ID: p.ID, Name: p.Name})
			}
			return opts, err
		},
		UndoPreview: a.previewUndo,
		Usage:       a.usage,
		DeleteChat:  a.deleteChat,
		Rename:      a.rename,
		AddWorkspace: func(path string) (ui.State, error) {
			s, err := a.store.Workspace(path, "claude")
			return a.screenState(s), err
		},
		NewChat: func(w, p string) (ui.State, error) { s, err := a.store.NewChat(w, p); return a.screenState(s), err },
		Select:  a.store.Select, Activate: a.activate, Send: a.send, Steer: a.steer, Withdraw: a.withdraw, DraftReceived: engine.ForgetInput, Cancel: a.cancelTurn, CancelRequest: a.cancelRequest, Answer: a.answer, CloseTab: a.closeTab,
		Direct: a.direct, Configure: a.configure, CachedSettings: a.cachedSettings, InspectSettings: a.inspectSettings, MCPCommand: a.mcpCommand,
		MCPChanged: func(id string, global bool) {
			if global {
				go mcp.Invalidate("")
				return
			}
			if path, err := a.workspacePath(id); err == nil {
				go mcp.Invalidate(path)
			}
		},
		History: a.history, Resume: a.resume, Login: providers.Login,
		Events: a.events,
	}
}

func (a *app) emit(e ui.Event) {
	select {
	case a.events <- e:
	case <-a.ctx.Done():
	}
}

func (a *app) info(id string) (catalog.Workspace, catalog.Chat, error) {
	st, err := a.store.Read()
	if err != nil {
		return catalog.Workspace{}, catalog.Chat{}, err
	}
	w, c, ok := st.FindChat(id)
	if !ok {
		return w, c, errors.New("chat not found")
	}
	return w, c, nil
}

func (a *app) usage(ctx context.Context, id string) (ui.UsageReport, error) {
	w, c, err := a.info(id)
	if err != nil {
		return ui.UsageReport{}, err
	}
	chat, chatErr := engine.ReadChatUsage(c.Session, w.Path, c.Provider)
	if c.Legacy != "" && c.Session == "" {
		// Old FX tabs stay on the legacy runtime when first opened.
		chat.Native = false
	}
	report := ui.UsageReport{Chat: chat}
	if chatErr != nil {
		chatErr = fmt.Errorf("read chat usage: %w", chatErr)
	}
	if c.Provider == "claude" {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(a.ctx, cancel)
		defer stop()
		report.Account, err = providers.ClaudeLimits(ctx, w.Path)
	}
	report.FetchedAt = time.Now()
	return report, errors.Join(chatErr, err)
}

// open attaches the saved session to this tab before accepting its first prompt.
func (a *app) open(w catalog.Workspace, c *catalog.Chat) (*engine.Client, error) {
	return a.openWithEmitter(w, c, a.chatEmitter(c.ID))
}

func (a *app) openWithEmitter(w catalog.Workspace, c *catalog.Chat, emit func(engine.Event)) (*engine.Client, error) {
	if c.Legacy != "" && c.Session == "" {
		session, err := engine.ImportLegacy(c.Legacy, w.Path, c.Provider, c.Title)
		if err != nil {
			return nil, err
		}
		if err = a.store.Bind(c.ID, session); err != nil {
			return nil, err
		}
		c.Session = session
	}
	if c.Session == "" {
		var own *engine.Client
		id, err := a.store.Claim(c.ID, func() (string, error) {
			cli, err := engine.Open(a.ctx, c.Provider, w.Path, "", emit)
			if err != nil {
				return "", err
			}
			own = cli
			return cli.ID, nil
		})
		if err != nil {
			if own != nil {
				own.Close()
				err = errors.Join(err, engine.DeleteSession(own.ID, w.Path))
			}
			return nil, err
		}
		c.Session = id
		if own != nil {
			return own, nil
		}
	}
	return engine.Open(a.ctx, c.Provider, w.Path, c.Session, emit)
}

func (a *app) chatEmitter(id string) func(engine.Event) {
	return func(raw engine.Event) {
		if raw.Kind == "report-ready" {
			a.wakeForReports(id, true)
			return
		}
		ev := ui.Event{ToolName: raw.ToolName, Input: raw.Input, Questions: raw.Questions, ChatID: id, Kind: raw.Kind, Text: raw.Text, RequestID: raw.RequestID,
			MessageID: raw.MessageID, ToolID: raw.ToolID, Status: raw.Status, Path: raw.Path, Anchor: raw.Anchor}
		if raw.Prompt != nil {
			ev.Prompt = composerInput(*raw.Prompt)
		}
		for _, o := range raw.Options {
			ev.Options = append(ev.Options, ui.Option{ID: o.ID, Name: o.Name, Kind: o.Kind})
		}
		a.emit(ev)
	}
}

// Reports stay with the engine until its next model step. An idle chat needs
// a turn of its own; a busy one rechecks after its current turn or command.
func (a *app) wakeForReports(id string, notified bool) {
	if a.ctx.Err() != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.chats[id]
	if a.ctx.Err() != nil || p == nil {
		return
	}
	p.reportReady = p.reportReady || notified
	if !p.reportReady || p.client == nil || p.loading || p.working || p.publishing {
		return
	}
	p.reportReady = false
	if !p.client.HasPendingReports() {
		return
	}
	w, c, err := a.info(id)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	queue := &engine.SteeringQueue{}
	client := p.client
	p.working, p.cancel, p.steering = true, cancel, queue
	a.wg.Add(1)
	go func() {
		a.emit(ui.Event{ChatID: id, Kind: "background-started"})
		a.runPrompts(w, c, p, client, ctx, cancel, queue, engine.ReportPrompt())
	}()
}

func (a *app) activate(id string) error {
	return a.activateChat(id, true)
}

func (a *app) activateChat(id string, resumeWorkerReports bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.ctx.Err(); err != nil {
		return err
	}
	w, c, err := a.info(id)
	if err != nil {
		return err
	}
	if c.Session == "" && c.Legacy == "" {
		return nil
	}
	if a.chats[id] != nil {
		return nil
	}
	p := &chatProcess{loading: true}
	a.chats[id] = p
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		a.emit(ui.Event{ChatID: id, Kind: "reset"})
		client, err := a.open(w, &c)
		viewing := errors.Is(err, engine.ErrSessionInUse)
		if viewing {
			err = engine.ViewSnapshot(c.Session, w.Path, c.Provider, a.chatEmitter(id))
		}
		// The journal owns an explicit title. Repair just this tab if its
		// catalog write was interrupted or another window renamed it.
		if err == nil {
			var title string
			var named bool
			if client != nil {
				title, named = client.ManualTitle()
			} else if viewing {
				title, named = engine.SavedName(c.Session, w.Path, c.Provider)
			}
			if named && title != c.Title {
				if client != nil {
					// Only the writer can repair the cache. A read-only view
					// could already have been superseded by another rename.
					if e := a.store.Rename(id, title); e != nil {
						a.emit(ui.Event{ChatID: id, Kind: "notice", Text: "Could not update tab title: " + e.Error()})
					}
				}
				a.emit(ui.Event{ChatID: id, Kind: "title", Text: title})
			}
		}
		if err != nil && c.Pending && errors.Is(err, engine.ErrSessionMissing) {
			err = a.store.ForgetPending(id, c.Session)
			if err == nil {
				a.emit(ui.Event{ChatID: id, Kind: "notice", Text: "The previous turn ended before it was saved. This tab is ready for a new message."})
			}
		}
		if client != nil && err == nil {
			a.restoreInputs(id, client)
		}
		a.mu.Lock()
		p.client, p.loading = client, false
		if client == nil {
			delete(a.chats, id)
		}
		a.mu.Unlock()
		switch {
		case err != nil:
			a.emit(ui.Event{ChatID: id, Kind: "open-error", Text: err.Error()})
		case viewing:
			a.emit(ui.Event{ChatID: id, Kind: "viewing"})
		default:
			a.emit(ui.Event{ChatID: id, Kind: "ready"})
			if resumeWorkerReports {
				a.wakeForReports(id, true)
			}
		}
	}()
	return nil
}

func (a *app) send(id, text string, pics []images.Image) error {
	a.mu.Lock()
	if err := a.ctx.Err(); err != nil {
		a.mu.Unlock()
		return err
	}
	w, c, err := a.info(id)
	if err != nil {
		a.mu.Unlock()
		return err
	}
	p := a.chats[id]
	if p == nil && (c.Session != "" || c.Legacy != "") {
		a.mu.Unlock()
		if err = a.activate(id); err != nil {
			return err
		}
		return errors.New("opening the saved chat; press Enter again when it is ready")
	}
	if p == nil {
		p = &chatProcess{}
		a.chats[id] = p
	}
	if p.loading || p.working {
		a.mu.Unlock()
		return errors.New("this chat is busy; your draft is still here")
	}
	// Acquire the session writer before acknowledging any input, even on a
	// brand new tab. Deliver open/replay events from the background as usual.
	client := p.client
	var startup []engine.Event
	if client == nil {
		emit := a.chatEmitter(id)
		opening := true
		client, err = a.openWithEmitter(w, &c, func(ev engine.Event) {
			if opening {
				startup = append(startup, ev)
				return
			}
			emit(ev)
		})
		opening = false
		if err != nil {
			delete(a.chats, id)
			a.mu.Unlock()
			return err
		}
		p.client = client
	}
	prompt, err := client.AcceptInput(text, engineImages(pics))
	if err != nil {
		a.mu.Unlock()
		return err
	}
	turnCtx, cancel := context.WithCancel(a.ctx)
	queue := &engine.SteeringQueue{}
	p.working, p.cancel, p.steering = true, cancel, queue
	a.wg.Add(1)
	a.mu.Unlock()
	go func() {
		emit := a.chatEmitter(id)
		for _, ev := range startup {
			emit(ev)
		}
		a.runPrompts(w, c, p, client, turnCtx, cancel, queue, prompt)
	}()
	return nil
}

func (a *app) runPrompts(w catalog.Workspace, c catalog.Chat, p *chatProcess, client *engine.Client, turnCtx context.Context, cancel context.CancelFunc, queue *engine.SteeringQueue, prompt engine.Followup) {
	defer a.wg.Done()
	id := c.ID
	for {
		var turnErr error
		if client == nil {
			client, turnErr = a.open(w, &c)
			a.mu.Lock()
			p.client = client
			a.mu.Unlock()
		}
		if turnErr == nil {
			turnErr = turnCtx.Err()
		}
		if turnErr == nil {
			turnErr = client.RunInput(turnCtx, prompt, queue)
		}
		pending := queue.CloseAndDrain()
		stopped := turnCtx.Err() != nil
		cancel()
		if !prompt.IsReport() && turnErr == nil && c.Title == "New chat" {
			title := chatTitle(prompt.Text, len(prompt.Images))
			if manual, ok := client.ManualTitle(); ok {
				title = manual
			}
			if err := a.store.Name(id, title); err != nil {
				a.emit(ui.Event{ChatID: id, Kind: "notice", Text: "Could not save chat title: " + err.Error()})
			} else {
				c.Title = title
				a.emit(ui.Event{ChatID: id, Kind: "title", Text: title})
			}
		}
		// Settle interrupted tool calls before starting the next prompt. Keep
		// the client and its earlier background jobs when recovery succeeds.
		if turnErr != nil && client != nil {
			recovering := stopped && a.ctx.Err() == nil && c.Session != ""
			if recovering && client.RecoverCancelled(a.ctx) == nil {
				a.emit(ui.Event{ChatID: id, Kind: "ready"})
			} else {
				client.Close()
				client = nil
				if recovering {
					client = a.reopenCancelled(w, &c)
				}
			}
		}
		status := ""
		if turnErr != nil {
			if stopped {
				status = "cancelled"
				if a.ctx.Err() == nil {
					if err := engine.ForgetInput(c.Session, prompt.ID); err != nil {
						a.emit(ui.Event{ChatID: id, Kind: "notice", Text: err.Error()})
					}
				}
				a.emit(ui.Event{ChatID: id, Kind: "notice", Text: "Turn cancelled."})
			} else {
				status = "failed"
				a.emit(ui.Event{ChatID: id, Kind: "error", Text: turnErr.Error()})
			}
		}
		a.mu.Lock()
		pending = append(pending, p.late...)
		p.late = nil
		if len(pending) > 0 && client != nil && (turnErr == nil || stopped) && a.ctx.Err() == nil {
			// Publish the successor and its entire FIFO together. A concurrent
			// Enter now goes behind the messages admitted by the previous turn.
			prompt = pending[0]
			pending[0] = engine.Followup{}
			queue = engine.NewSteeringQueue(pending[1:])
			turnCtx, cancel = context.WithCancel(a.ctx)
			p.client, p.cancel, p.steering = client, cancel, queue
			a.mu.Unlock()
			a.emit(ui.Event{ChatID: id, Kind: "steer-started", Text: prompt.Text})
			continue
		}
		p.client, p.working, p.cancel, p.steering = client, false, nil, nil
		p.publishing = true
		if client == nil {
			delete(a.chats, id)
		}
		a.mu.Unlock()
		for _, update := range pending {
			a.emit(ui.Event{ChatID: id, Kind: "steer-returned", Text: update.Text, SessionID: c.Session, Prompt: composerInput(update)})
		}
		a.emit(ui.Event{ChatID: id, Kind: "done", Status: status, SessionID: c.Session, RequestID: prompt.ID})
		a.mu.Lock()
		p.publishing = false
		a.mu.Unlock()
		if turnErr == nil || stopped {
			a.wakeForReports(id, false)
		}
		if errors.Is(turnErr, engine.ErrSessionInUse) && c.Session != "" {
			a.emit(ui.Event{ChatID: id, Kind: "reset"})
			if e := engine.ViewSnapshot(c.Session, w.Path, c.Provider, a.chatEmitter(id)); e == nil {
				a.emit(ui.Event{ChatID: id, Kind: "viewing"})
			} else {
				a.emit(ui.Event{ChatID: id, Kind: "open-error", Text: e.Error()})
			}
		}
		return
	}
}

func (a *app) reopenCancelled(w catalog.Workspace, chat *catalog.Chat) *engine.Client {
	a.emit(ui.Event{ChatID: chat.ID, Kind: "reset"})
	client, err := a.open(w, chat)
	switch {
	case err == nil:
		a.emit(ui.Event{ChatID: chat.ID, Kind: "ready"})
	case errors.Is(err, engine.ErrSessionInUse):
		if err = engine.ViewSnapshot(chat.Session, w.Path, chat.Provider, a.chatEmitter(chat.ID)); err == nil {
			a.emit(ui.Event{ChatID: chat.ID, Kind: "viewing"})
		}
	}
	if err != nil {
		a.emit(ui.Event{ChatID: chat.ID, Kind: "open-error", Text: err.Error()})
	}
	return client
}

func engineImages(pics []images.Image) []engine.Image {
	attachments := make([]engine.Image, 0, len(pics))
	for _, pic := range pics {
		attachments = append(attachments, engine.Image{Data: pic.Data, MIME: pic.MIME, Name: pic.Name})
	}
	return attachments
}

func (a *app) steer(id, text string, pics []images.Image) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.ctx.Err(); err != nil {
		return err
	}
	p := a.chats[id]
	if p == nil || p.steering == nil {
		return errors.New("no active turn to update; your draft is still here")
	}
	f, err := p.client.AcceptInput(text, engineImages(pics))
	if err != nil {
		return err
	}
	if err := p.steering.EnqueueInput(f); !errors.Is(err, engine.ErrSteeringClosed) {
		return err
	}
	p.late = append(p.late, f)
	return nil
}

func chatTitle(text string, count int) string {
	s := []rune(strings.Join(strings.Fields(text), " "))
	if len(s) == 0 {
		if count == 1 {
			return "1 image"
		}
		return fmt.Sprintf("%d images", count)
	}
	if len(s) > 40 {
		return string(s[:39]) + "…"
	}
	return string(s)
}

func (a *app) cancelTurn(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p := a.chats[id]; p != nil && p.cancel != nil {
		p.cancel()
		return nil
	}
	return errors.New("no turn to cancel")
}

func (a *app) cancelRequest(id, request string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p := a.chats[id]; p != nil && p.client != nil {
		return p.client.CancelRequest(request, p.cancel)
	}
	return errors.New("request is no longer active")
}

func (a *app) answer(id, request, option string) error {
	a.mu.Lock()
	p := a.chats[id]
	var client *engine.Client
	if p != nil {
		client = p.client
	}
	a.mu.Unlock()
	if client == nil {
		return errors.New("this permission request is no longer active")
	}
	return client.Answer(request, option)
}

func (a *app) closeTab(workspace, id string) (ui.State, error) {
	a.mu.Lock()
	st, err := a.store.Read()
	if err != nil {
		a.mu.Unlock()
		return ui.State{}, err
	}
	var affected []string
	for _, w := range st.Workspaces {
		if w.ID != workspace {
			continue
		}
		for _, c := range w.Chats {
			if id != "" && c.ID != id {
				continue
			}
			if p := a.chats[c.ID]; p != nil && (p.working || p.loading) {
				a.mu.Unlock()
				return ui.State{}, errors.New("wait for the active turn or cancel it before closing this tab")
			}
			affected = append(affected, c.ID)
		}
	}
	st, err = a.store.Close(workspace, id)
	if err != nil {
		a.mu.Unlock()
		return ui.State{}, err
	}
	var clients []*engine.Client
	for _, id := range affected {
		if p := a.chats[id]; p != nil && p.client != nil {
			clients = append(clients, p.client)
		}
		delete(a.chats, id)
	}
	a.mu.Unlock()
	for _, c := range clients {
		c.Close()
	}
	return a.screenState(st), nil
}

func (a *app) close() {
	a.mu.Lock()
	a.stop()
	a.mu.Unlock()
	a.wg.Wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.chats {
		if p.client != nil {
			p.client.Close()
		}
	}
}
