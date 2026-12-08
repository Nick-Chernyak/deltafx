package ui

import (
	"fmt"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"deltafx/internal/engine"
	"deltafx/internal/help"
)

type ConfigOption = engine.ConfigOption

// Names shared with the original FX terminal keep their familiar spellings.
type commandSpec struct{ name, summary string }

var commands = []commandSpec{
	{"help", "Search commands or read /help topics"},
	{"shell", "Run PowerShell or manage a live terminal"},
	{"skills", "Browse, use or manage skills"},
	{"mcp", "Manage MCP servers and permissions"},
	{"history", "Browse saved conversations"},
	{"new", "Open a fresh chat tab"},
	{"image", "Attach pictures by path"},
	{"paste", "Paste pictures or text from the clipboard"},
	{"details", "Inspect tool calls, their arguments and output"},
	{"images", "List attachments, or clear them"},
	{"model", "Choose a model for this chat"},
	{"effort", "Choose the reasoning effort"},
	{"allowlist", "Review, add or revoke exact tool approvals"},
	{"permissions", "Choose auto review, ask me, read only or always allow"},
	{"login", "Sign in to Claude Code or Codex"},
	{"provider", "Start a chat with a different provider"},
	{"workspace", "Switch or open a workspace"},
	{"close", "Close a tab and keep its saved history"},
	{"quit", "Exit the terminal"},
	{"stop", "Cancel the active turn"},
	{"keys", "Show keyboard shortcuts"},
	{"doctor", "Check the current folder and installed providers"},
	{"session", "Inspect this session"},
	{"agents", "Inspect or stop this chat's workers"},
	{"mods", "Manage FX mod bundles"},
	{"theme", "Choose a terminal theme or a color for your prompts"},
	{"hooks", "List, review, test or toggle local lifecycle hooks"},
	{"chats", "Switch to another open chat"},
	{"clear", "Clear the transcript on screen"},
	{"compact", "Summarize older turns, optionally with a focus"},
	{"undo", "Review and undo this chat's latest file change"},
	{"copy", "Copy a message or the whole conversation"},
	{"links", "Open a Markdown link from an assistant response"},
	{"delete", "Delete this chat"},
	{"fork", "Fork the current saved conversation"},
	{"dx", "Create and open a child chat"},
	{"rename", "Rename this conversation"},
	{"reset", "Start a fresh context in a new tab"},
	{"resume", "Resume a saved conversation"},
	{"settings", "Inspect and change chat settings"},
	{"stats", "Inspect session statistics"},
	{"usage", "View Claude plan limits and this chat's token usage"},
	{"status", "Show session and runtime information"},
	{"version", "Show the harness version"},
}

var unavailableCommands = map[string]string{
	"credits":    "This build has no gateway credit-balance integration.",
	"feedback":   "There is no feedback form in this build.",
	"launch":     "Use /new to open a chat.",
	"logout":     "Sign-out is handled by the provider CLI.",
	"sound":      "Notification sounds are not available in this build.",
	"statusline": "The terminal status line has no configurable segments yet.",
	"trace":      "Native terminal trace export has not been ported.",
	"fast":       "This provider control is not available in this build.",
	"ultrafast":  "This provider control is not available in this build.",
}

var aliases = map[string]string{
	"hook": "hooks", "img": "image", "balance": "credits", "setup": "provider", "exit": "quit", "sessions": "history", "mode": "permissions", "project": "workspace",
}

func (m *Model) lookupCommand(name string) (commandSpec, bool) {
	if key, ok := aliases[name]; ok {
		name = key
	}
	for _, s := range commands {
		if s.name == name && (s.name != "workspace" || m.state.WorkspaceSwitcher) {
			return s, true
		}
	}
	return commandSpec{}, false
}

func (m *Model) filterCommands(query string, descriptions bool) []commandSpec {
	query = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(query, "/")))
	if q, ok := aliases[query]; ok {
		query = q
	}
	var result []commandSpec
	for _, s := range commands {
		if s.name == "workspace" && !m.state.WorkspaceSwitcher {
			continue
		}
		if strings.HasPrefix(s.name, query) || (descriptions && strings.Contains(strings.ToLower(s.summary), query)) {
			result = append(result, s)
		}
	}
	return result
}

func splitCommand(raw string) (name, args string) {
	body := strings.TrimPrefix(raw, "/")
	if i := strings.IndexFunc(body, unicode.IsSpace); i >= 0 {
		return strings.ToLower(body[:i]), strings.TrimSpace(body[i:])
	}
	return strings.ToLower(body), ""
}

func setDraft(t *thread, text string) {
	t.draft = editor{}
	t.draft.insert(text)
	t.commandIndex = 0
}

// These commands open a control and leave any change to an explicit selection.
// Other palette entries are inserted so arguments can be edited before execution.
func opensPicker(name string) bool {
	switch name {
	case "model", "effort", "permissions", "settings", "history", "resume", "chats", "workspace",
		"details", "keys", "new", "provider", "login", "theme", "copy", "links", "image", "rename", "usage":
		return true
	}
	return false
}

func (m *Model) commandKey(k tea.KeyMsg, t *thread, c *Chat) (bool, tea.Cmd) {
	if t == nil || c == nil || len(t.pending) > 0 {
		return false, nil
	}
	text := string(t.draft.text)
	if !strings.HasPrefix(text, "/") {
		return false, nil
	}
	head, args := splitCommand(text)
	completing := !strings.ContainsFunc(text, unicode.IsSpace)
	key := k.String()
	if completing {
		found := m.filterCommands(head, false)
		switch key {
		case "esc":
			if len(found) == 0 {
				return false, nil
			}
			setDraft(t, "")
			return true, nil
		case "tab", "shift+tab", "up", "down":
			if len(found) == 0 {
				return true, nil
			}
			n := len(found)
			i := min(max(0, t.commandIndex), n-1)
			switch key {
			case "tab":
				setDraft(t, "/"+found[i].name+" ")
			case "up", "shift+tab":
				t.commandIndex = (i + n - 1) % n
			case "down":
				t.commandIndex = (i + 1) % n
			}
			return true, nil
		case "enter":
			// A partial search selects a spelling first; a second Enter runs it.
			if _, ok := m.lookupCommand(head); (!ok || t.commandIndex != 0) && len(found) > 0 {
				match := found[min(t.commandIndex, len(found)-1)].name
				if opensPicker(match) {
					head = match
				} else {
					setDraft(t, "/"+match+" ")
					return true, nil
				}
			}
		default:
			t.commandIndex = 0
		}
	}
	if key != "enter" {
		return false, nil
	}
	spec, ok := m.lookupCommand(head)
	if !ok {
		if alias, exists := aliases[head]; exists {
			head = alias
		}
		if reason, known := unavailableCommands[head]; known {
			t.status = reason
			return true, nil
		}
		t.status = "Unknown command. Type /help to search, or start a skill prompt with $name."
		return true, nil
	}
	// Slash commands never enter the prompt stream. Keep attachments queued while
	// configuring a chat, and preserve the original command if the action is busy.
	subcommand, _ := splitCommand(args)
	createsBranch := spec.name == "dx" && (args == "" || subcommand == "new")
	if (t.loading || t.busy) && (mutatesChat(spec.name) || configKey(spec.name) != "" || createsBranch) {
		t.status = "Wait for this turn to finish, or press Esc twice to stop it."
		return true, nil
	}
	setDraft(t, "")
	t.status = ""
	return true, m.runCommand(c, t, spec, args)
}

func configKey(name string) string {
	switch name {
	case "permissions":
		return "mode"
	case "model", "effort", "fast", "ultrafast":
		return name
	}
	return ""
}

func (m *Model) runCommand(c *Chat, t *thread, s commandSpec, args string) tea.Cmd {
	w := m.workspace()
	switch s.name {
	case "dx":
		return m.branchCommand(c.ID, args)
	case "help":
		if args != "" {
			if page, err := help.Read(args); err == nil {
				title, body, _ := strings.Cut(page, "\n")
				m.showOutput(strings.TrimPrefix(title, "# "), strings.TrimSpace(body))
				break
			}
		}
		m.begin("commands")
		m.dialog.input.insert(args)
	case "keys":
		m.begin("keys")
	case "details":
		m.openTools(t)
	case "usage":
		m.begin("usage")
		m.dialog.usage.chat = c.ID
		return m.loadUsage()
	case "skills":
		return m.skillsCommand(args)
	case "mcp":
		return m.runMCP(c, args)
	case "history", "resume":
		return m.historyCommand(args)
	case "stop":
		if t.busy {
			return m.cancel(c.ID, t)
		}
		t.status = "No active turn."
	case "new", "provider":
		return m.providerPicker()
	case "login":
		m.begin("login")
	case "workspace":
		return m.workspaceSlash(args)
	case "close":
		m.begin("close")
	case "quit":
		return m.key(tea.KeyMsg{Type: tea.KeyCtrlQ})
	case "image":
		if args == "" {
			m.begin("file")
			break
		}
		t.reading++
		return loadPaths(c.ID, w.Path, splitPaths(args))
	case "paste":
		t.reading++
		return pasteClipboard(c.ID)
	case "images":
		switch args {
		case "":
			names := make([]string, 0, len(t.pics))
			for _, p := range t.pics {
				names = append(names, p.Name)
			}
			t.status = fmt.Sprintf("%d attached", len(names))
			if len(names) > 0 {
				t.status += " · " + strings.Join(names, ", ")
			}
		case "clear":
			t.pics = nil
			t.status = "Attachments cleared."
		default:
			t.status = "Use /images or /images clear."
		}
	default:
		if key := configKey(s.name); key != "" {
			if key == "mode" && args == "reset" {
				t.status = "Choose an explicit mode with /permissions."
				return nil
			}
			if (key == "fast" || key == "ultrafast") && args == "status" {
				args = ""
			}
			return m.configure(c.ID, key, args)
		}
		return m.localCommand(c, t, s.name, args)
	}
	return nil
}

func pickerRow(label, meta string, selected bool, width int) string {
	label, meta = line(label), line(meta)
	// Reserve the greater part of a narrow row for the option itself.
	if meta != "" {
		meta = crop(meta, max(width/3, width-ansi.StringWidth(label)-5))
	}
	left := crop(label, max(1, width-4-ansi.StringWidth(meta)))
	if selected {
		left = " " + focusMarker() + " " + bold.Render(left)
	} else {
		left = "   " + left
	}
	if meta == "" {
		return left
	}
	return padBetween(left, low.Render(meta+" "), width)
}

func pickerFilter(input editor, width int) string {
	if len(input.text) == 0 {
		return uiLabel("  ▏") + low.Render("Filter…")
	}
	before := line(string(input.text[:input.pos]))
	after := line(string(input.text[input.pos:]))
	w := max(1, width-2)
	if end := ansi.StringWidth(before); end >= w {
		before = ansi.Cut(before, end-w+1, end)
		// Cut includes a wide grapheme straddling its left boundary.
		if ansi.StringWidth(before) >= w {
			first, _ := ansi.FirstGraphemeCluster(before, ansi.GraphemeWidth)
			before = before[len(first):]
		}
	}
	return "  " + ansi.Cut(before+uiLabel("▏")+after, 0, w)
}

func commandRows(items []commandSpec, pick, height, width int) []string {
	if len(items) == 0 {
		return []string{low.Render("  No matching commands")}
	}
	height = max(1, height)
	pick = min(max(pick, 0), len(items)-1)
	start := max(0, pick-height+1)
	rows := make([]string, 0, height)
	for i := start; i < min(start+height, len(items)); i++ {
		item := items[i]
		rows = append(rows, pickerRow("/"+item.name, item.summary, i == pick, width))
	}
	return rows
}

func (m *Model) commandHints(t *thread, maxRows int) []string {
	if t == nil || len(t.pending) > 0 || maxRows < 1 {
		return nil
	}
	raw := string(t.draft.text)
	if !strings.HasPrefix(raw, "/") || strings.ContainsFunc(raw, unicode.IsSpace) {
		return nil
	}
	return commandRows(m.filterCommands(raw, false), t.commandIndex, maxRows, m.width)
}

func (m *Model) commandDialog(k tea.KeyMsg) tea.Cmd {
	if v := m.configView; m.dialog.kind == "config-choice" && v != nil && v.details != "" {
		m.pickerDetailKey(k, &v.details)
		return nil
	}
	if k.Type == tea.KeyEsc {
		m.dialog = dialog{}
		m.configView = nil
		return nil
	}
	if m.dialog.kind == "config-choice" {
		return m.optionKey(k)
	}
	if m.dialog.kind == "cmd-wait" {
		return nil
	}
	if m.dialog.kind == "cmd-output" {
		return m.outputKey(k)
	}
	d := &m.dialog
	items := m.filterCommands(string(d.input.text), true)
	switch k.String() {
	case "up", "shift+tab":
		if len(items) > 0 {
			d.pick = (d.pick + len(items) - 1) % len(items)
		}
	case "down", "tab":
		if len(items) > 0 {
			d.pick = (d.pick + 1) % len(items)
		}
	case "pgup":
		d.pick = max(0, d.pick-max(1, m.height-9))
	case "pgdown":
		d.pick = max(0, min(len(items)-1, d.pick+max(1, m.height-9)))
	case "enter":
		c := activeChat(m.workspace())
		if c == nil || len(items) == 0 {
			return nil
		}
		s := items[min(d.pick, len(items)-1)]
		m.dialog = dialog{}
		t := m.threads[c.ID]
		if opensPicker(s.name) {
			return m.runCommand(c, t, s, "")
		}
		if len(t.draft.text) > 0 {
			t.waiting = append(t.waiting, savedDraft{t.draft, t.pics})
			t.pics = nil
		}
		setDraft(t, "/"+s.name+" ")
	default:
		d.input.key(k)
		d.pick = 0
	}
	return nil
}

func (m *Model) pickerDetailKey(k tea.KeyMsg, details *string) {
	switch k.String() {
	case "esc", "f2", "enter", "q":
		*details = ""
		m.dialog.scroll = 0
	default:
		m.scrollOutput(k)
	}
}

func (m *Model) commandPanel() []string {
	if m.dialog.kind == "config-choice" {
		return m.optionPanel()
	}
	if m.dialog.kind == "cmd-wait" {
		if string(m.dialog.input.text) == "/compact" {
			return []string{low.Render("  Summarizing older turns…"), low.Render("  Esc back   /stop cancels")}
		}
		return []string{low.Render("  Running command…"), low.Render("  Esc back")}
	}
	if m.dialog.kind == "cmd-output" {
		return m.outputPanel()
	}
	d := &m.dialog
	result := []string{bold.Render(" Commands"), pickerFilter(d.input, m.width)}
	result = append(result, commandRows(m.filterCommands(string(d.input.text), true), d.pick, max(1, m.height-9), m.width)...)
	return append(result, low.Render(uiLabel(" ↑↓ navigate · Enter select · Esc back")))
}
