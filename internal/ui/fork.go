package ui

import (
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"deltafx/internal/engine"
)

type ConfigValue = engine.ConfigValue
type forkOptions struct {
	serial  int
	chat    string
	options []ConfigValue
	err     error
}
type forkCreated struct {
	chat  string
	index int
	state State
	ask   bool
	err   error
}

func (m *Model) chooseForkPoint(chat, key, value string) tea.Cmd {
	number := value
	var include *bool
	if tail, ok := strings.CutPrefix(key, "fork-workers/"); ok {
		number = tail
		yes := value == "yes"
		include = &yes
	}
	index, err := strconv.Atoi(number)
	if err != nil {
		m.status = err.Error()
		return nil
	}
	m.begin("working")
	return func() tea.Msg {
		state, ask, err := m.act.ForkBefore(chat, index, include)
		return forkCreated{chat, index, state, ask, err}
	}
}
