package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"deltafx/internal/images"
	"deltafx/internal/mcp"
)

type mcpPanel struct {
	workspace     string
	servers       []mcp.Server
	pick, field   int
	name, target  editor
	stdio, global bool
	note, details string
	confirm       []string
	login         *mcp.Login
}

type mcpResult struct {
	serial       int
	workspace    string
	req          mcp.Request
	browse       bool
	output, diag string
	err          error
	login        *mcp.Login
}
type mcpLoginTick struct{ result mcpResult }
type mcpInput struct {
	serial, field int
	text          string
	err           error
}

func (m *Model) runMCP(_ *Chat, rest string) tea.Cmd { return m.mcpCommand(rest) }

func (m *Model) mcpCommand(rest string) tea.Cmd {
	w := m.workspace()
	if w == nil {
		m.status = "Open a workspace first."
		return nil
	}
	m.begin("mcp-list")
	m.mcp = mcpPanel{workspace: w.ID}
	args, err := mcp.Split(rest)
	if err != nil {
		m.mcp.note = err.Error()
		return nil
	}
	if len(args) == 0 || len(args) == 1 && args[0] == "list" {
		return m.mcpList()
	}
	if len(args) == 1 && args[0] == "add" {
		m.dialog.kind = "mcp-add"
		return nil
	}
	return m.mcpRun(args, false)
}

func (m *Model) mcpList() tea.Cmd { return m.mcpRun([]string{"list", "--json"}, true) }

func (m *Model) mcpRun(args []string, browse bool) tea.Cmd {
	req, err := mcp.Plan(args)
	if err != nil {
		m.mcp.note = err.Error()
		return nil
	}
	m.dialog.kind = "mcp-working"
	m.dialog.scroll = 0
	result := mcpResult{serial: m.dialog.serial, workspace: m.mcp.workspace, req: req, browse: browse}
	action := m.act.MCPCommand
	return func() tea.Msg {
		if action == nil {
			result.err = fmt.Errorf("MCP management is unavailable")
			return result
		}
		cmd, err := action(result.workspace, req.Args)
		if err != nil {
			result.err = err
			return result
		}
		if req.Interactive {
			result.login, result.err = mcp.StartLogin(cmd)
		} else {
			result.output, result.diag, result.err = mcp.Capture(cmd)
		}
		return result
	}
}

func mcpTick(r mcpResult) tea.Cmd {
	return tea.Tick(150*time.Millisecond, func(time.Time) tea.Msg { return mcpLoginTick{r} })
}

func (m *Model) mcpUpdate(msg tea.Msg) (bool, tea.Cmd) {
	switch v := msg.(type) {
	case mcpInput:
		if m.dialog.serial == v.serial && strings.HasPrefix(m.dialog.kind, "mcp-") {
			if v.err != nil {
				m.mcp.note = v.err.Error()
			} else if v.field == m.mcp.field || m.dialog.kind == "mcp-login" {
				text := strings.TrimSpace(v.text)
				switch m.dialog.kind {
				case "mcp-add":
					if v.field == 0 {
						m.mcp.name.insert(line(text))
					} else if v.field == 3 {
						m.mcp.target.insert(line(text))
					}
				case "mcp-login":
					m.dialog.input.insert(line(text))
				}
			}
		}
		return true, nil
	case mcpLoginTick:
		r := v.result
		if m.dialog.serial != r.serial || m.dialog.kind != "mcp-login" {
			return true, nil
		}
		output, done, err := r.login.Snapshot()
		m.mcp.details = plain(output)
		if !done {
			return true, mcpTick(r)
		}
		r.login = nil
		r.output = output
		r.err = err
		m.mcp.login = nil
		return true, m.mcpFinish(r)
	case mcpResult:
		if v.login != nil {
			if m.dialog.serial != v.serial || m.dialog.kind != "mcp-working" {
				v.login.Cancel()
				return true, nil
			}
			m.dialog.kind = "mcp-login"
			m.dialog.input = editor{}
			m.mcp.details = ""
			m.mcp.login = v.login
			return true, mcpTick(v)
		}
		return true, m.mcpFinish(v)
	}
	return false, nil
}

func (m *Model) mcpFinish(r mcpResult) tea.Cmd {
	if r.err == nil && r.req.Changes && m.act.MCPChanged != nil {
		m.act.MCPChanged(r.workspace, r.req.Global)
	}
	if m.dialog.serial != r.serial || !strings.HasPrefix(m.dialog.kind, "mcp-") {
		return nil
	}
	output := strings.TrimSpace(strings.Join([]string{plain(r.output), plain(r.diag)}, "\n"))
	if r.err != nil {
		if output == "" {
			output = plain(r.err.Error())
		}
		m.mcp.details = output
		m.dialog.kind = "mcp-detail"
		return nil
	}
	if r.browse {
		servers, err := mcp.DecodeList(r.output)
		if err != nil {
			m.mcp.note = err.Error()
		} else {
			m.mcp.servers = servers
		}
		if r.diag != "" {
			m.mcp.note = line(r.diag)
		}
		m.mcp.pick = min(m.mcp.pick, max(0, len(m.mcp.servers)-1))
		m.dialog.kind = "mcp-list"
		return nil
	}
	if r.req.Changes && output == "" {
		output = "Saved."
	}
	if r.req.Changes && r.req.Args[0] != "login" && len(output) < 240 {
		m.mcp.note = output
		return m.mcpList()
	}
	m.mcp.details = output
	m.dialog.kind = "mcp-detail"
	return nil
}

func (m *Model) mcpAdd() tea.Cmd {
	p := &m.mcp
	name := strings.TrimSpace(string(p.name.text))
	if name == "" {
		p.field = 0
		p.note = "Enter a server name."
		return nil
	}
	scope := "--project"
	if p.global {
		scope = "--global"
	}
	args := []string{"add", scope}
	target := strings.TrimSpace(string(p.target.text))
	if target == "" {
		p.field = 3
		p.note = "Enter a URL or command."
		return nil
	}
	if p.stdio {
		cmd, err := mcp.Split(target)
		if err != nil {
			p.note = err.Error()
			return nil
		}
		args = append(args, name, "--")
		args = append(args, cmd...)
	} else {
		// Adding the server and signing in are separate choices in this form.
		args = append(args, "--no-login", name, target)
	}
	return m.mcpRun(args, false)
}

func (m *Model) mcpKey(k tea.KeyMsg) tea.Cmd {
	p := &m.mcp
	key := k.String()
	if key == "esc" {
		switch m.dialog.kind {
		case "mcp-login":
			if p.login != nil {
				p.login.Cancel()
				p.login = nil
			}
			m.dialog = dialog{}
		case "mcp-add", "mcp-detail", "mcp-confirm":
			return m.mcpList()
		default:
			m.dialog = dialog{}
		}
		return nil
	}
	if key == "ctrl+p" || key == "ctrl+v" {
		if m.dialog.kind == "mcp-login" || m.dialog.kind == "mcp-add" && (p.field == 0 || p.field == 3) {
			serial, field := m.dialog.serial, p.field
			return func() tea.Msg { s, err := images.ClipboardText(); return mcpInput{serial, field, s, err} }
		}
	}
	switch m.dialog.kind {
	case "mcp-working":
		return nil
	case "mcp-detail", "mcp-login":
		switch key {
		case "pgdown":
			m.dialog.scroll += max(1, m.height/2)
			return nil
		case "pgup":
			m.dialog.scroll = max(0, m.dialog.scroll-max(1, m.height/2))
			return nil
		}
		if m.dialog.kind == "mcp-login" {
			switch key {
			case "ctrl+o":
				for _, row := range strings.Split(p.details, "\n") {
					addr := strings.TrimSpace(row)
					if strings.HasPrefix(addr, "https://") || strings.HasPrefix(addr, "http://") {
						if err := mcp.OpenBrowser(addr); err != nil {
							p.note = err.Error()
						}
						break
					}
				}
			case "enter":
				if err := p.login.Callback(strings.TrimSpace(string(m.dialog.input.text))); err != nil {
					p.note = err.Error()
				} else {
					m.dialog.input = editor{}
					p.note = "Redirect received."
				}
			default:
				m.dialog.input.key(k)
			}
		}
	case "mcp-add":
		switch key {
		case "tab", "down":
			p.field = (p.field + 1) % 4
		case "shift+tab", "up":
			p.field = (p.field + 3) % 4
		case "ctrl+s":
			return m.mcpAdd()
		case "enter":
			if p.field == 3 {
				return m.mcpAdd()
			}
			p.field++
		default:
			if p.field == 0 {
				p.name.key(k)
			} else if p.field == 3 {
				p.target.key(k)
			} else if key == "left" || key == "right" || key == " " {
				if p.field == 1 {
					p.stdio = !p.stdio
				} else {
					p.global = !p.global
				}
			}
		}
	case "mcp-confirm":
		if key == "y" {
			return m.mcpRun(p.confirm, false)
		}
		if key == "n" {
			return m.mcpList()
		}
	case "mcp-list":
		switch key {
		case "a":
			p.field = 0
			p.name = editor{}
			p.target = editor{}
			p.stdio = false
			p.global = false
			p.note = ""
			m.dialog.kind = "mcp-add"
			return nil
		case "r":
			return m.mcpList()
		case "up":
			p.pick = max(0, p.pick-1)
		case "down":
			p.pick = min(max(0, len(p.servers)-1), p.pick+1)
		}
		if p.pick >= len(p.servers) {
			return nil
		}
		s := p.servers[p.pick]
		scope := "--global"
		if s.Source == "project" {
			scope = "--project"
		}
		switch key {
		case "enter":
			return m.mcpRun([]string{"show", scope, s.Name}, false)
		case "l":
			return m.mcpRun([]string{"login", scope, s.Name}, false)
		case "p", "x":
			if s.Source != "project" {
				p.note = "Only project servers have approval choices."
				return nil
			}
			verb := "approve"
			if key == "x" {
				verb = "reject"
			}
			p.confirm = []string{verb, s.Name, "--fingerprint", s.Digest}
			m.dialog.kind = "mcp-confirm"
		case "d":
			p.confirm = []string{"remove", scope, s.Name}
			m.dialog.kind = "mcp-confirm"
		}
	}
	return nil
}

func (m *Model) mcpPanel() []string {
	p := &m.mcp
	rows := []string{mint.Bold(true).Render(" MCP servers"), ""}
	hint := ""
	switch m.dialog.kind {
	case "mcp-working":
		rows = append(rows, low.Render(" Loading MCP servers…"))
		hint = "Esc back"
	case "mcp-list":
		if len(p.servers) == 0 {
			rows = append(rows, " No servers configured.")
		}
		limit := max(1, m.height-12)
		start := max(0, p.pick-limit+1)
		for i := start; i < min(len(p.servers), start+limit); i++ {
			s := p.servers[i]
			row := fmt.Sprintf("%s   %s · %s · %s", line(s.Name), line(s.Source), line(s.Transport), strings.ReplaceAll(line(s.Status), "_", " "))
			if i == p.pick {
				row = " " + focusMarker() + " " + mint.Bold(true).Render(row)
			} else {
				row = "   " + row
			}
			rows = append(rows, row)
		}
		hint = uiLabel("↑↓ select   A add   Enter inspect   P approve   X reject   L login   D remove   R refresh   Esc back")
	case "mcp-confirm":
		n := len(p.confirm)
		if n >= 2 && p.confirm[n-2] == "--fingerprint" {
			n -= 2
		}
		rows = append(rows, " "+line(strings.Join(p.confirm[:n], " "))+"?")
		if p.pick < len(p.servers) {
			rows = append(rows, strings.Split(ansi.Wrap(" "+line(p.servers[p.pick].Target), max(1, m.width-4), ""), "\n")...)
		}
		hint = "Y confirm   N back"
	case "mcp-add":
		rows[0] = mint.Bold(true).Render(" Add MCP server")
		transport, scope, target := "HTTP", "Project", "URL"
		if p.global {
			scope = "Profile"
		}
		if p.stdio {
			transport = "stdio"
			target = "Command"
		}
		fields := []string{"Name       " + line(string(p.name.text)), "Transport  " + transport, "Scope      " + scope, target + strings.Repeat(" ", 11-len(target)) + line(string(p.target.text))}
		for i, v := range fields {
			if p.field == i {
				if i == 0 || i == 3 {
					v += uiLabel("▏")
				}
				rows = append(rows, " "+focusMarker()+" "+mint.Render(v))
			} else {
				rows = append(rows, "   "+v)
			}
		}
		if !p.global {
			rows = append(rows, "", low.Render(" Project servers wait for your approval."))
		}
		hint = uiLabel("Tab next   ←→ change option   Ctrl+P paste   Ctrl+S add   Esc back")
	case "mcp-detail", "mcp-login":
		login := m.dialog.kind == "mcp-login"
		pages := strings.Split(ansi.Wrap(plain(p.details), max(1, m.width-4), ""), "\n")
		capacity := max(1, m.height-12)
		m.dialog.scroll = min(m.dialog.scroll, max(0, len(pages)-capacity))
		for _, s := range pages[m.dialog.scroll:min(len(pages), m.dialog.scroll+capacity)] {
			rows = append(rows, " "+s)
		}
		hint = "PgUp/PgDn scroll   Esc back"
		if login {
			rows[0] = mint.Bold(true).Render(" MCP sign-in")
			if p.details == "" {
				rows = append(rows, low.Render(" Waiting for the login address…"))
			}
			rows = append(rows, "", " Redirect "+strings.Repeat(uiLabel("•"), min(20, len(m.dialog.input.text))))
			hint = "Ctrl+O browser   Ctrl+P paste redirect   Enter submit   Esc cancel"
		}
	}
	if p.note != "" {
		rows = append(rows, "", low.Render(" "+line(p.note)))
	}
	return append(rows, "", low.Render(" "+hint))
}
