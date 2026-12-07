package engine

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"deltafx/internal/conversation"
)

// View a committed journal prefix without hooks, recovery or a writer lock.
func snapshot(id, workspace, provider string) (journal, error) {
	j, err := readJournal(id)
	if err == nil && (!strings.EqualFold(filepath.Clean(workspace), j.Workspace) || provider != j.Provider) {
		return journal{}, errors.New("chat does not belong to this workspace and provider")
	}
	return j, err
}

// RenameSaved changes an idle chat's metadata without replaying it into a tab,
// running hooks, recovering tools, or retaining its writer lock.
func RenameSaved(id, workspace, provider, title string) error {
	lock, err := lockJournal(id)
	if err != nil {
		return err
	}
	defer lock.Close()
	j, err := readEventHead(id)
	if errors.Is(err, ErrSessionMissing) {
		j, err = readJournal(id) // migrate an old single-file journal on its first edit
	}
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(workspace), j.Workspace) || provider != j.Provider {
		return errors.New("chat does not belong to this workspace and provider")
	}
	return j.rename(title)
}

func ViewSnapshot(id, workspace, provider string, emit func(Event)) error {
	j, err := snapshot(id, workspace, provider)
	if err != nil {
		return err
	}
	view := Client{ID: j.ID, j: j}
	emit(Event{Kind: "mode", Text: view.workerAccess()})
	j.replay(emit)
	return nil
}

// Fork only the last snapshot on disk. A half-finished tool batch is never
// replayed or executed in the fork. The owner can still finish the original.
func ForkSnapshot(id, workspace, provider string) (Summary, error) {
	j, err := snapshot(id, workspace, provider)
	if err != nil {
		return Summary{}, err
	}
	pending := map[string]bool{}
	batchStart := -1
	for i, m := range j.Messages {
		if m.Role == "assistant" && len(m.Calls) > 0 && len(pending) == 0 {
			batchStart = i
		}
		for _, call := range m.Calls {
			pending[call.ID] = true
		}
		if m.Role == "tool" {
			delete(pending, m.CallID)
		}
	}
	if len(pending) > 0 && batchStart >= 0 {
		j.Messages = j.Messages[:batchStart]
	}
	return forkJournal(j)
}
func (j *journal) replay(emit func(Event)) {
	for i, m := range j.Messages {
		msgID := fmt.Sprint(i)
		switch m.Role {
		case "user":
			if m.Recovery {
				continue
			}
			text := m.Text
			if len(m.Images) > 0 {
				text += fmt.Sprintf("  [%d image(s)]", len(m.Images))
			}
			emit(Event{Kind: "user", Text: text, MessageID: msgID, Prompt: &Followup{ID: m.InputID, Text: m.Text, Images: m.Images}})
		case "assistant":
			if m.Text != "" {
				emit(Event{Kind: "text", Text: m.Text, MessageID: msgID})
			}
			for _, call := range m.Calls {
				emit(toolStarted(call))
			}
		case "tool":
			if m.Review != nil {
				emit(Event{Kind: "review", ToolID: m.CallID, ToolName: m.Name, Status: m.Review.Status, Text: m.Review.Text, Input: string(m.Review.Input)})
			}
			status := m.Outcome
			if status == "" {
				status = "finished"
			}
			emit(Event{Kind: "tool", Text: m.Text, ToolID: m.CallID, Status: status})
		}
	}
	if j.Draft != "" {
		emit(Event{Kind: "text", Text: j.Draft, MessageID: fmt.Sprint(len(j.Messages))})
	}
}

// Only visible text can survive an interrupted response as chat history.
// An incomplete model response cannot introduce executable tool proposals.
func (c *Client) preserveInterruptedReply() error {
	if c.j.Draft == "" {
		return nil
	}
	return c.add(conversation.Message{Role: "assistant", Text: c.j.Draft, Outcome: "interrupted"})
}
