package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"deltafx/internal/providers"
)

type ForkPoint struct {
	Index int
	Text  string
}

// Points refer to stable user-turn message indices, including image-only turns.
func ForkPoints(id, workspace, provider string) ([]ForkPoint, error) {
	j, err := snapshot(id, workspace, provider)
	if err != nil {
		return nil, err
	}
	var result []ForkPoint
	for i, m := range j.Messages {
		if m.StartsTurn() {
			text := m.Text
			if len(m.Images) > 0 {
				text = strings.TrimSpace(fmt.Sprintf("%s [%d image(s)]", text, len(m.Images)))
			}
			result = append(result, ForkPoint{i, text})
		}
	}
	return result, nil
}

// Replay from the beginning. A current snapshot may contain edits to older
// tool results, changed settings or workers launched after the selected turn.
func forkPrefix(id string, before int, until time.Time) (journal, time.Time, error) {
	dir, err := sessionDir(id)
	if err != nil {
		return journal{}, time.Time{}, err
	}
	f, err := openJournalReader(filepath.Join(dir, "events.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		// v1 snapshots predate per-event timestamps and child registrations.
		j, err := readJournal(id)
		if err == nil && before >= 0 && before < len(j.Messages) {
			j.Messages = j.Messages[:before]
			j.Children = nil
			j.Checkpoint = nil
		} else if err == nil && !until.IsZero() && j.Updated.After(until) {
			return journal{}, time.Time{}, ErrSessionMissing
		}
		return j, j.Updated, err
	}
	if err != nil {
		return journal{}, time.Time{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return journal{}, time.Time{}, err
	}
	var cut time.Time
	c, err := replayEventPrefix(f, info.Size(), &journalCursor{ID: id}, fullJournal, func(c *journalCursor, r eventRecord) (int, bool) {
		if !until.IsZero() && !r.At.Before(until) {
			return 0, true
		}
		idx := len(c.State.Messages)
		for i, op := range r.Events {
			if op.Type != "message.append" && op.Type != "assistant.commit" {
				continue
			}
			if idx == before {
				cut = r.At
				return i, true
			}
			idx++
		}
		return 0, false
	})
	if err != nil {
		return journal{}, cut, err
	}
	if len(c.State.Meta) == 0 {
		return journal{}, cut, ErrSessionMissing
	}
	if before >= 0 && cut.IsZero() {
		return journal{}, cut, errors.New("fork point is no longer available")
	}
	j, err := c.materialize(dir, fullJournal)
	return j, cut, err
}

// ForkBefore anchors the transcript and the worker tree to the same instant.
// A nil include asks the caller to confirm when copyable workers are present.
func ForkBefore(id, workspace, provider string, index int, include *bool) (Summary, bool, error) {
	current, err := snapshot(id, workspace, provider)
	if err != nil {
		return Summary{}, false, err
	}
	if index < 0 || index >= len(current.Messages) || !current.Messages[index].StartsTurn() {
		return Summary{}, false, errors.New("choose a user request as the fork point")
	}
	point := current.Messages[index]
	j, cut, err := forkPrefix(id, index, time.Time{})
	if err != nil {
		return Summary{}, false, err
	}
	if j.Native != nil {
		// Metadata precedes message.append in one journal transaction. The
		// selected turn stores its predecessor explicitly so its own UUID
		// can never slip into a fork even when they committed together.
		j.Native.LastMessageID = point.NativeBefore
	}
	if include == nil {
		for name, id := range j.Children {
			_, ok, err := forkWorker(j, name, id, cut)
			if err != nil {
				return Summary{}, false, err
			}
			if ok {
				return Summary{}, true, nil
			}
		}
	}
	j.Title = current.Title
	var created []string
	fork, err := copyForkTree(j, "", cut, include != nil && *include, &created)
	if err == nil {
		dest := Client{ID: fork.ID}
		_, err = dest.AcceptInput(point.Text, point.Images)
	}
	if err != nil {
		for _, child := range created {
			err = errors.Join(err, removeSessionFiles(child))
		}
	}
	return fork, false, err
}

func forkWorker(owner journal, name, id string, cut time.Time) (journal, bool, error) {
	child, _, err := forkPrefix(id, -1, cut)
	if errors.Is(err, ErrSessionMissing) {
		return journal{}, false, nil
	}
	if err != nil {
		return journal{}, false, err
	}
	return child, child.ParentID == owner.ID && child.AgentName == name && child.AgentStatus != "closed" && child.AgentStatus != "lost", nil
}

func copyForkTree(j journal, parent string, cut time.Time, include bool, created *[]string) (Summary, error) {
	if parent != "" && j.Native != nil {
		if start := incompleteToolBatch(j.Messages); start >= 0 {
			var err error
			j, err = nativePrefixBeforeBatch(j, start)
			if err != nil {
				return Summary{}, err
			}
		}
	}
	source := j
	if err := j.forkNative(providers.NativeFork); err != nil {
		return Summary{}, err
	}
	children := j.Children
	j.ID, j.ParentID = makeID(), parent
	j.Branch, j.InheritedReports = nil, nil
	*created = append(*created, j.ID)
	j.Usage, j.Changes, j.Children = nil, nil, nil
	j.AgentMail, j.AgentCallID = nil, ""
	if j.Checkpoint != nil && j.Checkpoint.Through > len(j.Messages) {
		j.Checkpoint = nil
	}
	j.ReplayOmittedThrough = min(j.ReplayOmittedThrough, len(j.Messages))
	if parent == "" {
		j.Title = "Fork · " + strings.TrimPrefix(j.Title, "Fork · ")
		j.WorkerProfile, j.AgentInstructions = nil, ""
		j.AgentName, j.AgentStatus, j.AgentResult = "", "", ""
	} else if j.AgentStatus == "running" {
		j.AgentStatus, j.AgentResult = "stopped", "Interrupted at the fork point."
	}
	// A copied agent never resumes source work, even if it had a pending tool.
	j.Draft = ""
	ids := map[string]string{}
	if include {
		j.Children = map[string]string{}
		for name, id := range children {
			child, ok, err := forkWorker(source, name, id, cut)
			if err != nil {
				return Summary{}, err
			}
			if !ok {
				continue
			}
			next, err := copyForkTree(child, j.ID, cut, true, created)
			if err != nil {
				return Summary{}, err
			}
			j.Children[name] = next.ID
			ids[id] = next.ID
		}
	}
	if source.cursor != nil {
		cursor, err := copyForkEvents(source, &j, ids)
		if err != nil {
			return Summary{}, err
		}
		j.cursor = cursor
	}
	var extra []sessionEvent
	if j.cursor != nil && j.cursor.State.Draft != "" {
		extra = append(extra, sessionEvent{Type: "assistant.clear"})
	}
	if err := persistEvents(&j, extra); err != nil {
		return Summary{}, err
	}
	return j.Summary, nil
}

func (j *journal) forkNative(fork func(context.Context, string, string, string) (string, error)) error {
	src := j.Native
	if src == nil {
		return nil
	}
	if len(src.PendingInputs) != 0 {
		for _, m := range j.Messages {
			if slices.Contains(src.PendingInputs, m.NativeMessageID) {
				return errors.New("Claude has not acknowledged an input at this point; fork before that request or wait for delivery confirmation")
			}
		}
	}
	// A new local chat can have accepted input without a provider transcript.
	// Never omit an unknown cursor on a nonempty native prefix: doing that
	// tells the SDK to copy the full transcript, including future turns.
	if src.LastMessageID == "" {
		if len(j.Messages) > 0 {
			return errors.New("cannot fork this history: the Claude message cursor is unavailable")
		}
		j.Native = newNativeSession()
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	id, err := fork(ctx, j.Workspace, src.SessionID, src.LastMessageID)
	if err != nil {
		return fmt.Errorf("fork Claude session at the saved message: %w", err)
	}
	if id == "" || id == src.SessionID {
		return errors.New("Claude did not return an independent fork session")
	}
	j.Native = &nativeSessionState{
		SessionID: id, Started: true, LastMessageID: src.LastMessageID,
		CompactedThrough: min(src.CompactedThrough, len(j.Messages)),
	}
	return nil
}
