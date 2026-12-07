package ui

import (
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func draftFromInput(f *Input) savedDraft {
	d := savedDraft{pics: slices.Clone(f.Images)}
	d.editor.insert(f.Text)
	return d
}

func (d savedDraft) clone() savedDraft {
	d.editor.text = slices.Clone(d.editor.text)
	d.pics = slices.Clone(d.pics)
	return d
}

func (t *thread) rememberInput() {
	t.history = append(t.history, (savedDraft{t.draft, t.pics}).clone())
	t.historyBack, t.historyDraft = 0, savedDraft{}
}

func (m *Model) receivedDraft(t *thread, session, id string) {
	if m.act.DraftReceived != nil && session != "" && id != "" {
		if err := m.act.DraftReceived(session, id); err != nil {
			t.status = "Could not acknowledge recovered input: " + err.Error()
		}
	}
}

func (m *Model) browseInput(id string, t *thread, key tea.KeyMsg) tea.Cmd {
	up := key.Type == tea.KeyUp
	if t.reading != 0 {
		return nil
	}
	if up && strings.ContainsRune(string(t.draft.text[:t.draft.pos]), '\n') ||
		!up && strings.ContainsRune(string(t.draft.text[t.draft.pos:]), '\n') {
		t.draft.key(key)
		return nil
	}
	if t.historyBack == 0 && up && t.draft.pos > 0 {
		t.draft.pos = 0
		return nil
	}
	if t.historyBack == 0 && !up && t.draft.pos < len(t.draft.text) {
		t.draft.pos = len(t.draft.text)
		return nil
	}
	if up && t.historyBack == 0 && !t.hasDraft() && len(t.steering) > 0 && m.act.Withdraw != nil {
		f, err := m.act.Withdraw(id)
		if err != nil {
			t.status = err.Error()
			return nil
		}
		if f != nil {
			d := draftFromInput(f)
			t.draft, t.pics = d.editor, d.pics
			t.steering[len(t.steering)-1] = savedDraft{}
			t.steering = t.steering[:len(t.steering)-1]
			t.status = ""
			return nil
		}
	}
	if up {
		if t.historyBack == len(t.history) {
			return nil
		}
		if t.historyBack == 0 {
			t.historyDraft = (savedDraft{t.draft, t.pics}).clone()
		}
		t.historyBack++
	} else {
		if t.historyBack == 0 {
			return nil
		}
		t.historyBack--
	}
	d := t.historyDraft
	if t.historyBack != 0 {
		d = t.history[len(t.history)-t.historyBack].clone()
	}
	t.draft, t.pics = d.editor, d.pics
	t.draft.pos = len(t.draft.text)
	return nil
}
