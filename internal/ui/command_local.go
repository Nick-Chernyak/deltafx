package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"deltafx/internal/engine"
)

func mutatesChat(name string) bool {
	switch name {
	case "fork", "reset", "delete", "rename", "clear", "compact", "undo":
		return true
	}
	return false
}

func (m *Model) localCommand(c *Chat, t *thread, name, arg string) tea.Cmd {
	switch name {
	case "theme":
		return m.selectTheme(c.ID, arg)
	case "undo":
		return m.startUndo(c.ID, t, arg)
	case "clear":
		t.entries = nil
		t.feedback = turnFeedback{}
		t.scroll = 0
		t.status = "View cleared. The saved conversation and model context are intact."
	case "reset":
		m.chooseSetting(c.ID, ConfigOption{ID: "confirm-reset", Name: "Start a fresh context?", Options: []engine.ConfigValue{
			{Value: "keep", Name: "Keep this chat"},
			{Value: "new", Name: "Open a fresh chat", Description: "This saved chat stays in its own tab."},
		}})
	case "links":
		return m.documentLinkPicker(c.ID, t, arg)
	case "copy":
		return m.copyPicker(c.ID)
	case "delete":
		return m.confirmDelete(c.ID)
	case "settings":
		if arg != "" {
			t.status = "Use /settings to choose a chat setting."
			return nil
		}
		m.chooseSetting(c.ID, ConfigOption{ID: "settings", Name: "Chat settings", Options: []engine.ConfigValue{
			{Value: "model", Name: "Model"}, {Value: "effort", Name: "Reasoning effort"}, {Value: "mode", Name: "Permission mode"},
		}})
	case "chats":
		choices := ConfigOption{ID: "tabs", Name: "Open chats", CurrentValue: c.ID}
		for _, w := range m.state.Workspaces {
			for _, chat := range w.Chats {
				title := chat.Title
				if other := m.threads[chat.ID]; other != nil && other.busy {
					title += " · working"
				}
				if m.state.WorkspaceSwitcher {
					title = w.displayName() + " / " + title
				}
				choices.Options = append(choices.Options, engine.ConfigValue{Value: chat.ID, Name: title, Description: chat.Provider})
			}
		}
		m.chooseSetting(c.ID, choices)
	case "rename":
		return m.beginRename(tabRef{m.workspace().ID, c.ID}, arg)
	case "fork":
		if m.act.ForkPoints == nil || m.act.ForkBefore == nil {
			t.status = "Fork unavailable."
			return nil
		}
		m.begin("fork-reading")
		serial, id := m.dialog.serial, c.ID
		return func() tea.Msg {
			options, err := m.act.ForkPoints(id)
			return forkOptions{serial, id, options, err}
		}
	case "mods", "hooks", "allowlist", "agents", "session", "status", "stats", "doctor", "version", "shell", "compact":
		if m.act.Direct == nil {
			t.status = "Harness unavailable."
			return nil
		}
		return m.runLocal(c.ID, "/"+name, func() (string, error) { return m.act.Direct(c.ID, name, arg) })
	}
	return nil
}

func (m *Model) workspaceSlash(arg string) tea.Cmd {
	action, rest, _ := strings.Cut(strings.TrimSpace(arg), " ")
	switch action {
	case "":
		choices := ConfigOption{ID: "workspaces", Name: "Switch workspace", CurrentValue: m.state.ActiveWorkspace}
		for _, w := range m.state.Workspaces {
			choices.Options = append(choices.Options, engine.ConfigValue{Value: w.ID, Name: w.displayName(), Description: w.Path})
		}
		m.chooseSetting("", choices)
	case "list":
		lines := make([]string, 0, len(m.state.Workspaces))
		for _, w := range m.state.Workspaces {
			prefix := "  "
			if w.ID == m.state.ActiveWorkspace {
				prefix = uiLabel("› ")
			}
			location := line(w.Path)
			if w.Title != "" {
				location = w.displayName() + " · " + location
			}
			lines = append(lines, fmt.Sprintf("%s%s · %d chats", prefix, location, len(w.Chats)))
		}
		lines = append(lines, "", "Ctrl+O opens a folder. Each chat uses its own workspace root.")
		m.showOutput("Workspaces", strings.Join(lines, "\n"))
	case "rename":
		if w := m.workspace(); w != nil {
			return m.beginRename(tabRef{workspace: w.ID}, rest)
		}
	case "add", "open":
		p := strings.Trim(strings.TrimSpace(rest), "\"")
		if p == "" {
			m.begin("workspace")
		} else if m.act.AddWorkspace != nil {
			m.dialog = dialog{kind: "working"}
			return func() tea.Msg { state, err := m.act.AddWorkspace(p); return changed{state, err} }
		}
	default:
		m.status = "Use /workspace list, /workspace rename or /workspace add <folder>. Ctrl+K closes a workspace."
	}
	return nil
}

func (m *Model) chooseSetting(id string, o ConfigOption) {
	m.begin("config-choice")
	m.configView = &optionView{id: id, option: o}
	for i, choice := range o.Options {
		if choice.Value == o.CurrentValue {
			m.dialog.pick = i
			break
		}
	}
}

func (m *Model) applyChoice(id, key, value string) tea.Cmd {
	if key == "fork-point" || strings.HasPrefix(key, "fork-workers/") {
		return m.chooseForkPoint(id, key, value)
	}
	switch key {
	case "theme":
		if value == "@user" {
			m.chooseUserTone(id)
			return nil
		}
		return m.selectTheme(id, value)
	case "user-tone":
		return m.selectTheme(id, "user "+value)
	case "confirm-undo":
		m.dialog = dialog{}
		if value == "keep" || m.act.Direct == nil {
			return nil
		}
		return m.runLocal(id, "/undo", func() (string, error) { return m.act.Direct(id, "undo", value) })
	case "document-link":
		m.dialog = dialog{}
		if c := activeChat(m.workspace()); c != nil && c.ID == id {
			path, anchor, _ := strings.Cut(value, "\x00")
			return m.openDocument(path, anchor, false)
		}
		return nil
	case "copy-choice":
		return m.copyChosen(id, value)
	case "confirm-delete":
		m.dialog = dialog{}
		if value != "delete" || m.act.DeleteChat == nil {
			return nil
		}
		m.dialog = dialog{kind: "working"}
		return func() tea.Msg { state, err := m.act.DeleteChat(id); return changed{state, err} }
	case "settings":
		return m.configure(id, value, "")
	case "workspaces":
		m.dialog = dialog{}
		for i, w := range m.state.Workspaces {
			if w.ID == value {
				return m.choose(i, -1)
			}
		}
		m.status = "This workspace is no longer open."
		return nil
	case "tabs":
		m.dialog = dialog{}
		for i, w := range m.state.Workspaces {
			for j, c := range w.Chats {
				if c.ID == value {
					return m.choose(i, j)
				}
			}
		}
		m.status = "This chat is no longer open."
		return nil
	case "confirm-reset":
		m.dialog = dialog{}
		if value != "new" {
			return nil
		}
		w := m.workspace()
		c := activeChat(w)
		if c == nil || c.ID != id || m.act.NewChat == nil {
			return nil
		}
		wid, p := w.ID, c.Provider
		m.dialog = dialog{kind: "working"}
		return func() tea.Msg { s, err := m.act.NewChat(wid, p); return changed{s, err} }
	default:
		return m.configure(id, key, value)
	}
}

type commandResult struct {
	id, title, body string
	serial          int
	err             error
}

func (m *Model) runLocal(id, title string, fn func() (string, error)) tea.Cmd {
	m.begin("cmd-wait")
	m.dialog.input.insert(title)
	serial := m.dialog.serial
	return func() tea.Msg {
		body, err := fn()
		return commandResult{id, title, body, serial, err}
	}
}

func (m *Model) commandReceived(v commandResult) tea.Cmd {
	body := v.body
	// A completed /shell command includes its exit status and captured output.
	if v.err != nil && (v.title != "/shell" || body == "") {
		body = v.err.Error()
	}
	if m.dialog.kind == "cmd-wait" && m.dialog.serial == v.serial {
		m.showOutput(v.title, body)
	} else if t := m.threads[v.id]; t != nil {
		t.entries = append(t.entries, entry{Message: Message{"notice", v.title + "\n" + plain(body)}})
	}
	return nil
}

func (m *Model) showOutput(title, body string) {
	m.begin("cmd-output")
	m.dialog.input.insert(line(title) + "\n" + plain(body))
}

func (m *Model) outputKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "enter", "q":
		m.dialog = dialog{}
	default:
		m.scrollOutput(k)
	}
	return nil
}

func (m *Model) scrollOutput(k tea.KeyMsg) {
	step := max(1, m.height-9)
	switch k.String() {
	case "up":
		m.dialog.scroll = max(0, m.dialog.scroll-1)
	case "down":
		m.dialog.scroll++
	case "pgup":
		m.dialog.scroll = max(0, m.dialog.scroll-step)
	case "pgdown":
		m.dialog.scroll += step
	case "home":
		m.dialog.scroll = 0
	case "end":
		m.dialog.scroll = 1 << 29
	}
}

func (m *Model) outputPanel() []string {
	title, body, _ := strings.Cut(string(m.dialog.input.text), "\n")
	return m.textPanel(title, body)
}

func (m *Model) textPanel(title, body string) []string {
	rows := strings.Split(ansi.Wrap(plain(body), max(1, m.width-4), ""), "\n")
	height := max(1, m.height-9)
	start := min(m.dialog.scroll, max(0, len(rows)-height))
	m.dialog.scroll = start
	result := []string{bold.Render(" " + line(title))}
	for _, s := range rows[start:min(len(rows), start+height)] {
		result = append(result, "  "+s)
	}
	return append(result, low.Render(uiLabel(" ↑↓ scroll   PgUp/PgDn page   Esc back")))
}
