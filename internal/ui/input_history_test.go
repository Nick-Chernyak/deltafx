package ui

import (
	"deltafx/internal/images"
	tea "github.com/charmbracelet/bubbletea"
	"testing"
)

func TestUpWithdrawsQueuedInputAndBrowsesSentHistory(t *testing.T) {
	pic := images.Image{Name: "which.png", Data: "YQ=="}
	m := testUI(Actions{Send: func(string, string, []images.Image) error { return nil }, Steer: func(string, string, []images.Image) error { return nil }, Withdraw: func(string) (*Input, error) { return &Input{Text: "queued", Images: []images.Image{pic}}, nil }})
	th := m.threads["one"]
	press := func(k tea.KeyType) { m.Update(tea.KeyMsg{Type: k}) }
	th.draft.insert("asked before")
	press(tea.KeyEnter)
	th.draft.insert("queued")
	th.pics = []images.Image{pic}
	press(tea.KeyEnter)
	press(tea.KeyUp)
	if string(th.draft.text) != "queued" || len(th.steering) != 0 || len(th.pics) != 1 || th.pics[0] != pic {
		t.Fatal(th.draft, th.steering, th.pics)
	}
	th.draft.insert(" modified")
	press(tea.KeyUp)
	press(tea.KeyUp)
	press(tea.KeyUp)
	if string(th.draft.text) != "asked before" {
		t.Fatal(string(th.draft.text))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("!")})
	if string(th.draft.text) != "asked before!" {
		t.Fatal("recall cursor", string(th.draft.text))
	}
	press(tea.KeyDown)
	press(tea.KeyDown)
	if string(th.draft.text) != "queued modified" || len(th.pics) != 1 || th.pics[0] != pic {
		t.Fatal(th.draft, th.pics)
	}
}

func TestForkPickerOpensChosenPromptWithOptionalWorkers(t *testing.T) {
	var hasWorkers bool
	m := testUI(Actions{
		ForkPoints: func(id string) ([]ConfigValue, error) {
			if id != "one" {
				t.Fatal(id)
			}
			return []ConfigValue{{Value: "4", Name: "newest"}, {Value: "2", Name: "earlier"}}, nil
		},
		ForkBefore: func(id string, p int, include *bool) (State, bool, error) {
			if id != "one" || p != 2 {
				t.Fatal(id, p)
			}
			if include == nil {
				return State{}, true, nil
			}
			hasWorkers = *include
			return State{ActiveWorkspace: "A", Workspaces: []Workspace{{ID: "A", ActiveChat: "forked", Chats: []Chat{{ID: "forked"}}}}}, false, nil
		},
	})
	chat := activeChat(m.workspace())
	load := m.localCommand(chat, m.threads[chat.ID], "fork", "")
	m.update(load())
	if m.configView == nil || m.configView.option.ID != "fork-point" {
		t.Fatal("missing prompt picker")
	}
	m.key(tea.KeyMsg{Type: tea.KeyDown})
	choose := m.key(tea.KeyMsg{Type: tea.KeyEnter})
	m.update(choose())
	if m.configView == nil || m.configView.option.ID != "fork-workers/2" {
		t.Fatal("missing worker picker")
	}
	m.key(tea.KeyMsg{Type: tea.KeyDown})
	fork := m.key(tea.KeyMsg{Type: tea.KeyEnter})
	m.update(fork())
	if !hasWorkers || activeChat(m.workspace()).ID != "forked" {
		t.Fatal(hasWorkers, m.state)
	}
}
