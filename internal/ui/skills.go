package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"deltafx/internal/images"
	"deltafx/internal/skills"
)

type skillPanel struct {
	catalog        skills.Catalog
	items          []skills.Skill
	filter         editor
	cursor         int
	action, notice string
	waiting        bool
}

type skillResult struct {
	serial int
	items  []skills.Skill
	notice string
	err    error
}

func (m *Model) skillsCommand(rest string) tea.Cmd {
	w := m.workspace()
	if w == nil {
		m.status = "Open a workspace first."
		return nil
	}
	catalog, err := skills.ForWorkspace(w.Path)
	if err != nil {
		m.status = err.Error()
		return nil
	}
	m.begin("skill-list")
	m.skills = skillPanel{catalog: catalog}
	action, args, _ := strings.Cut(strings.TrimSpace(rest), " ")
	args = strings.TrimSpace(args)
	switch action {
	case "", "list":
		return m.loadSkills()
	case "show":
		m.skills.filter.insert(args)
		return m.loadSkills()
	case "path":
		m.skills.notice = "Δf profile: " + catalog.Managed
		return m.loadSkills()
	case "create", "add", "install", "remove":
		if action == "add" {
			action = "install"
		}
		m.skills.action = action
		m.dialog.kind = "skill-edit"
		m.dialog.input.insert(args)
		if args == "" {
			return nil
		}
		if action == "remove" {
			m.dialog.kind = "skill-confirm"
			return nil
		}
		return m.changeSkills()
	default:
		m.skills.filter.insert(strings.TrimSpace(rest))
		return m.loadSkills()
	}
}

func (m *Model) loadSkills() tea.Cmd {
	m.skills.waiting = true
	cat, serial := m.skills.catalog, m.dialog.serial
	return func() tea.Msg {
		items, err := cat.List()
		return skillResult{serial: serial, items: items, err: err}
	}
}

func (m *Model) changeSkills() tea.Cmd {
	p := &m.skills
	arg := strings.TrimSpace(string(m.dialog.input.text))
	if arg == "" {
		p.notice = "Enter a skill name or source."
		return nil
	}
	action, cat, serial := p.action, p.catalog, m.dialog.serial
	p.waiting = true
	m.dialog.kind = "skill-list"
	m.dialog.input = editor{}
	return func() tea.Msg {
		var notice string
		var err error
		switch action {
		case "create":
			var path string
			path, err = cat.Create(arg)
			if err == nil {
				notice = "Created " + path
			}
		case "remove":
			err = cat.Remove(arg)
			if err == nil {
				notice = "Removed " + arg
			}
		case "install":
			source, filter := skills.ParseInstall(arg)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			var names []string
			names, err = cat.Install(ctx, source, filter)
			if len(names) > 0 {
				notice = "Installed " + strings.Join(names, ", ")
			}
		}
		items, listErr := cat.List()
		if err == nil {
			err = listErr
		}
		return skillResult{serial: serial, items: items, notice: notice, err: err}
	}
}

func (m *Model) skillsUpdate(msg tea.Msg) (bool, tea.Cmd) {
	v, ok := msg.(skillResult)
	if !ok {
		return false, nil
	}
	if !strings.HasPrefix(m.dialog.kind, "skill-") || m.dialog.serial != v.serial {
		return true, nil
	}
	p := &m.skills
	p.waiting = false
	p.items = v.items
	p.cursor = 0
	if v.notice != "" {
		p.notice = v.notice
	}
	if v.err != nil {
		p.notice = strings.TrimSpace(v.notice + " " + v.err.Error())
	}
	return true, nil
}

func (p *skillPanel) matches() []skills.Skill {
	query := strings.ToLower(strings.TrimSpace(string(p.filter.text)))
	var found []skills.Skill
	for _, s := range p.items {
		if strings.Contains(strings.ToLower(s.Name+" "+s.Description+" "+s.Source), query) {
			found = append(found, s)
		}
	}
	return found
}

func (m *Model) skillsKey(k tea.KeyMsg) tea.Cmd {
	p, d := &m.skills, &m.dialog
	if k.Type == tea.KeyEsc {
		if d.kind == "skill-list" {
			m.dialog = dialog{}
			m.skills = skillPanel{}
		} else {
			d.kind = "skill-list"
			d.input = editor{}
			return m.loadSkills()
		}
		return nil
	}
	if p.waiting {
		return nil
	}
	if d.kind == "skill-confirm" {
		if k.String() == "y" {
			return m.changeSkills()
		}
		if k.String() == "n" {
			d.kind = "skill-list"
			return m.loadSkills()
		}
		return nil
	}
	if d.kind == "skill-edit" {
		if k.String() == "ctrl+p" || k.String() == "ctrl+v" || k.String() == "f4" {
			return m.pasteSkillField()
		}
		if k.Type == tea.KeyEnter {
			if p.action == "remove" {
				d.kind = "skill-confirm"
				return nil
			}
			return m.changeSkills()
		}
		d.input.key(k)
		return nil
	}
	items := p.matches()
	switch k.String() {
	case "up":
		p.cursor = max(0, p.cursor-1)
	case "down":
		p.cursor = min(max(0, len(items)-1), p.cursor+1)
	case "pgup":
		p.cursor = max(0, p.cursor-max(1, m.height-13))
	case "pgdown":
		p.cursor = min(max(0, len(items)-1), p.cursor+max(1, m.height-13))
	case "ctrl+a", "ctrl+n", "ctrl+d":
		d.kind = "skill-edit"
		d.input = editor{}
		switch k.String() {
		case "ctrl+a":
			p.action = "install"
		case "ctrl+n":
			p.action = "create"
		case "ctrl+d":
			if len(items) == 0 || !items[p.cursor].Managed {
				d.kind = "skill-list"
				p.notice = "Only skills in the Δf profile can be removed here."
				return nil
			}
			p.action = "remove"
			d.input.insert(items[p.cursor].Name)
			d.kind = "skill-confirm"
		}
	case "enter":
		if len(items) == 0 {
			return nil
		}
		s := items[p.cursor]
		c := activeChat(m.workspace())
		if c == nil {
			p.notice = "Open a chat first."
			return nil
		}
		t := m.threads[c.ID]
		mention := "$" + s.Name + " "
		// A bare $name can refer to either installation. Use an explicit
		// location to keep the selected skill's identity in the draft.
		for _, other := range p.items {
			if other.Path != s.Path && strings.EqualFold(other.Name, s.Name) {
				mention = "$" + s.Name + "@<" + s.Path + "> "
				break
			}
		}
		if t.draft.pos > 0 && t.draft.text[t.draft.pos-1] != ' ' && t.draft.text[t.draft.pos-1] != '\n' {
			mention = " " + mention
		}
		t.draft.insert(mention)
		m.dialog = dialog{}
		m.skills = skillPanel{}
	default:
		p.filter.key(k)
		p.cursor = 0
	}
	return nil
}

func (m *Model) pasteSkillField() tea.Cmd {
	serial := m.dialog.serial
	return func() tea.Msg { s, e := images.ClipboardText(); return pathPaste{serial: serial, text: s, err: e} }
}

func (m *Model) skillsPanel() []string {
	p, d := &m.skills, &m.dialog
	rows := []string{mint.Bold(true).Render(" Skills")}
	if d.kind == "skill-confirm" {
		return append(rows, "", " Remove "+line(string(d.input.text))+" from the Δf profile?", "", low.Render(" Y remove   N keep   Esc back"))
	}
	if d.kind == "skill-edit" {
		label := "Skill name"
		if p.action == "install" {
			label = "Local folder or Git repository · optional --skill name"
		}
		rows = append(rows, " "+strings.ToUpper(p.action[:1])+p.action[1:], " "+label)
		for _, s := range editLines(d.input, m.width, 3) {
			rows = append(rows, " "+focusMarker()+" "+s)
		}
		return append(rows, low.Render(" Enter continue   Ctrl+P paste   Esc back"))
	}
	if p.waiting {
		return append(rows, " Loading…", low.Render(" Esc back"))
	}
	found := p.matches()
	rows = append(rows, fmt.Sprintf(uiLabel(" Find › %s   ·   %d"), line(string(p.filter.text)), len(found)))
	height := max(1, m.height-15)
	start := max(0, p.cursor-height+1)
	for i := start; i < min(len(found), start+height); i++ {
		s := found[i]
		label := " " + line(s.Name) + "  ·  " + line(s.Source)
		if i == p.cursor {
			label = " " + focusMarker() + chatOn.Render(label+" ")
		}
		rows = append(rows, label)
	}
	if len(found) > 0 {
		s := found[p.cursor]
		if s.Description != "" {
			rows = append(rows, low.Render(" "+line(s.Description)))
		}
		rows = append(rows, low.Render(" "+line(s.Path)))
	} else {
		rows = append(rows, " No matching skills.")
	}
	if p.notice != "" {
		rows = append(rows, " "+line(p.notice))
	}
	return append(rows, low.Render(" Enter use   Ctrl+A install   Ctrl+N create   Ctrl+D remove   Esc back"))
}
