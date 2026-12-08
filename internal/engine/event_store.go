// A newline commits one transaction. Tool proposals and results are data: replay
// rebuilds the saved conversation and never dispatches an action.
package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
)

const eventFormat = 2

// Partial readers can skip decoding tool output, messages and attachments.
// Only the full view can become the basis for a transcript snapshot.
type journalView uint8

const (
	fullJournal journalView = iota
	journalMetadata
	journalUsage
)

// State as it appears in a snapshot. Attachments and undo bytes stay in blobs.
type eventState struct {
	Meta       map[string]json.RawMessage `json:"meta"`
	Messages   []storedMessage            `json:"messages,omitempty"`
	Usage      []usageRecord              `json:"usage,omitempty"`
	Changes    []fileChange               `json:"changes,omitempty"`
	Checkpoint *checkpoint                `json:"checkpoint,omitempty"`
	Draft      string                     `json:"draft,omitempty"`
}
type journalCursor struct {
	ID           string     `json:"id"`
	Seq          int64      `json:"seq"`
	Offset       int64      `json:"offset"`
	Commit       string     `json:"commit"`
	Updated      time.Time  `json:"updated"`
	State        eventState `json:"state"`
	lastSnapshot int64
	headOnly     bool
	forkLastOps  *int // prefix inside the final frame when reading a fork point
}

// The common case is a single operation. Multiple changes made by one save
// (e.g. clear a draft and add the final reply) share one commit boundary.
type sessionEvent struct {
	Type       string                     `json:"type"`
	Set        map[string]json.RawMessage `json:"set,omitempty"`
	Message    *storedMessage             `json:"message,omitempty"`
	Index      int                        `json:"index,omitempty"`
	Usage      *usageRecord               `json:"usage,omitempty"`
	Checkpoint *checkpoint                `json:"checkpoint,omitempty"`
	Undo       *undoDelta                 `json:"undo,omitempty"`
	Text       string                     `json:"text,omitempty"`
}
type undoDelta struct {
	Drop   int          `json:"drop_front,omitempty"`
	Keep   int          `json:"keep"`
	Append []fileChange `json:"append,omitempty"`
}
type eventRecord struct {
	Version int            `json:"v"`
	Seq     int64          `json:"seq"`
	At      time.Time      `json:"at"`
	Events  []sessionEvent `json:"events"`
	Commit  string         `json:"commit"` // last field: snapshots anchor to this exact record
}

func (j *journal) markMessage(i int) {
	if j.cursor != nil && i < len(j.cursor.State.Messages) && !slices.Contains(j.changedMessages, i) {
		j.changedMessages = append(j.changedMessages, i)
	}
}

func journalMeta(j journal) (map[string]json.RawMessage, error) {
	j.Messages, j.Usage, j.Changes, j.Checkpoint = nil, nil, nil, nil
	j.Updated = time.Time{}
	b, err := json.Marshal(j)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(b, &fields); err != nil {
		return nil, err
	}
	// Messages is required in v1 JSON, so merely setting that slice to nil
	// still encodes "messages":null. These fields have their own events.
	for _, key := range []string{"updated", "messages", "usage", "changes", "checkpoint"} {
		delete(fields, key)
	}
	return fields, nil
}

func metaPatch(old, now map[string]json.RawMessage) map[string]json.RawMessage {
	patch := map[string]json.RawMessage{}
	for k, v := range now {
		if !bytes.Equal(v, old[k]) {
			patch[k] = v
		}
	}
	for k := range old {
		if _, ok := now[k]; !ok {
			patch[k] = nil
		}
	}
	return patch
}

func (s *eventState) operations(dir string, j *journal) ([]sessionEvent, error) {
	meta, err := journalMeta(*j)
	if err != nil {
		return nil, err
	}
	var ops []sessionEvent
	if patch := metaPatch(s.Meta, meta); len(patch) > 0 {
		kind := "session.set"
		if len(s.Meta) == 0 {
			kind = "session.create"
		}
		ops = append(ops, sessionEvent{Type: kind, Set: patch})
	}
	if len(j.Messages) < len(s.Messages) || len(j.Usage) < len(s.Usage) {
		return nil, errors.New("cannot discard committed session history")
	}
	hasDraft := s.Draft != "" && len(j.Messages) > len(s.Messages)
	consumeDraft := hasDraft && j.Messages[len(s.Messages)].Role == "assistant" && strings.HasPrefix(j.Messages[len(s.Messages)].Text, s.Draft)
	if hasDraft && !consumeDraft {
		ops = append(ops, sessionEvent{Type: "assistant.clear"})
	}
	for _, i := range j.changedMessages {
		if i < 0 || i >= len(s.Messages) {
			return nil, errors.New("invalid updated message index")
		}
		m, err := storeMessage(dir, j.Messages[i])
		if err != nil {
			return nil, err
		}
		ops = append(ops, sessionEvent{Type: "message.update", Index: i, Message: &m})
	}
	for i, msg := range j.Messages[len(s.Messages):] {
		kind := "message.append"
		if consumeDraft && i == 0 {
			kind = "assistant.commit"
			msg.Text = msg.Text[len(s.Draft):]
		}
		m, err := storeMessage(dir, msg)
		if err != nil {
			return nil, err
		}
		ops = append(ops, sessionEvent{Type: kind, Message: &m})
	}
	for i := len(s.Usage); i < len(j.Usage); i++ {
		ops = append(ops, sessionEvent{Type: "model_call", Usage: &j.Usage[i]})
	}
	if !reflect.DeepEqual(j.Checkpoint, s.Checkpoint) {
		ops = append(ops, sessionEvent{Type: "context.checkpoint", Checkpoint: j.Checkpoint})
	}
	if !slices.EqualFunc(s.Changes, j.Changes, sameFileChange) {
		items := make([]fileChange, 0, len(j.Changes))
		for _, c := range j.Changes {
			w, err := storeChange(dir, c)
			if err != nil {
				return nil, err
			}
			items = append(items, w)
		}
		d := undoDelta{}
		if len(items) > 0 {
			for i, c := range s.Changes {
				if c.ID == items[0].ID {
					d.Drop = i
					break
				}
			}
			for d.Drop+d.Keep < len(s.Changes) && d.Keep < len(items) && sameFileChange(s.Changes[d.Drop+d.Keep], items[d.Keep]) {
				d.Keep++
			}
		}
		d.Append = items[d.Keep:]
		kind := "undo.complete"
		if len(items) > 0 && items[len(items)-1].Phase != "" {
			kind = "undo.intent"
		}
		ops = append(ops, sessionEvent{Type: kind, Undo: &d})
	}
	return ops, nil
}

func sameFileChange(a, b fileChange) bool {
	return a.ID == b.ID && a.Phase == b.Phase && a.After == b.After && a.Path == b.Path && a.Existed == b.Existed && a.BeforeBlob == b.BeforeBlob && a.BeforeSize == b.BeforeSize && bytes.Equal(a.Before, b.Before)
}

func (s *eventState) apply(ops []sessionEvent, view journalView) error {
	clonedMessages := false
	for _, op := range ops {
		if (op.Type == "session.create") != (len(s.Meta) == 0) {
			return errors.New("invalid session creation event")
		}
		switch op.Type {
		case "session.create", "session.set":
			if len(op.Set) == 0 {
				return errors.New("empty session metadata event")
			}
			s.Meta = maps.Clone(s.Meta)
			if s.Meta == nil {
				s.Meta = map[string]json.RawMessage{}
			}
			for k, v := range op.Set {
				if len(v) == 0 || bytes.Equal(v, []byte("null")) {
					delete(s.Meta, k)
				} else {
					s.Meta[k] = v
				}
			}
		case "message.append", "message.update", "assistant.commit":
			if view != fullJournal {
				continue
			}
			if op.Message == nil {
				return errors.New("missing message payload")
			}
			if op.Type != "message.update" {
				m := *op.Message
				if op.Type == "assistant.commit" {
					if s.Draft == "" || m.Role != "assistant" {
						return errors.New("assistant commit without matching draft")
					}
					m.Text = s.Draft + m.Text
					s.Draft = ""
				}
				s.Messages = append(s.Messages, m)
				continue
			}
			if op.Index < 0 || op.Index >= len(s.Messages) {
				return errors.New("message update outside journal")
			}
			if !clonedMessages {
				s.Messages = slices.Clone(s.Messages)
				clonedMessages = true
			}
			s.Messages[op.Index] = *op.Message
		case "model_call":
			if view == journalMetadata {
				continue
			}
			if op.Usage == nil {
				return errors.New("missing model call payload")
			}
			s.Usage = append(s.Usage, *op.Usage)
		case "context.checkpoint":
			if view == fullJournal {
				s.Checkpoint = op.Checkpoint
			}
		case "undo.intent", "undo.complete":
			if view != fullJournal {
				continue
			}
			d := op.Undo
			if d == nil || d.Drop < 0 || d.Keep < 0 {
				return errors.New("invalid undo delta")
			}
			if d.Drop > len(s.Changes) || d.Keep > len(s.Changes)-d.Drop {
				return errors.New("undo delta outside journal")
			}
			kept := s.Changes[d.Drop : d.Drop+d.Keep]
			s.Changes = append(slices.Clone(kept), d.Append...)
		case "assistant.delta":
			if view == fullJournal {
				s.Draft += op.Text
			}
		case "assistant.clear":
			s.Draft = ""
		default:
			return fmt.Errorf("unknown session event %q", op.Type)
		}
	}
	return nil
}

func (c *journalCursor) materialize(dir string, view journalView) (journal, error) {
	var j journal
	meta, err := json.Marshal(c.State.Meta)
	if err != nil {
		return j, err
	}
	if err = json.Unmarshal(meta, &j); err != nil {
		return j, err
	}
	if err = validSession(&j, c.ID); err != nil {
		return j, err
	}
	j.Updated = c.Updated
	j.cursor = c
	if view != fullJournal {
		if view == journalUsage {
			j.Usage = c.State.Usage
		}
		c.headOnly = true
		c.State = eventState{Meta: c.State.Meta}
		return j, nil
	}
	j.Draft = c.State.Draft
	j.Changes = slices.Clone(c.State.Changes)
	j.Usage = slices.Clone(c.State.Usage)
	j.Checkpoint = c.State.Checkpoint
	for _, m := range c.State.Messages {
		value, err := loadMessage(dir, m)
		if err != nil {
			return journal{}, fmt.Errorf("read saved attachment: %w", err)
		}
		j.Messages = append(j.Messages, value)
	}
	return j, nil
}

func validSession(j *journal, id string) error {
	if j.Version != 1 || j.ID != id {
		return errors.New("unsupported session file")
	}
	switch j.Mode {
	case "":
		j.Mode = "ask"
	case "ask", "auto", "read-only", "always":
	default:
		return errors.New("unsupported saved permission mode")
	}
	return nil
}

func readJournal(id string) (journal, error) {
	j, err := readEventJournal(id, fullJournal)
	if err == nil {
		// If a process stopped after committing the migration but before
		// archiving v1, retry that housekeeping on the next writable save.
		_, old, _ := journalPaths(id)
		_, e := os.Stat(old)
		j.legacyFile = e == nil
		return j, nil
	}
	if !errors.Is(err, ErrSessionMissing) {
		return j, err
	}
	return readLegacyJournal(id)
}

func readLegacyJournal(id string) (journal, error) {
	var j journal
	_, p, err := journalPaths(id)
	if err != nil {
		return journal{}, err
	}
	f, err := openJournalReader(p)
	if errors.Is(err, os.ErrNotExist) {
		return journal{}, ErrSessionMissing
	}
	if err != nil {
		return journal{}, err
	}
	defer f.Close()
	decoder := json.NewDecoder(f)
	if err = decoder.Decode(&j); err != nil {
		return journal{}, err
	}
	if err = decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return journal{}, errors.New("unexpected data after old session file")
	}
	if err = validSession(&j, id); err != nil {
		return journal{}, err
	}
	j.legacyFile = true
	return j, nil
}

func readEventHead(id string) (journal, error) { return readEventJournal(id, journalMetadata) }

func saveJournal(j *journal) error { return persistEvents(j, nil) }
func appendJournalDraft(j *journal, delta string) error {
	if delta == "" {
		return nil
	}
	return persistEvents(j, []sessionEvent{{Type: "assistant.delta", Text: delta}})
}
func persistEvents(j *journal, extra []sessionEvent) error {
	dir, err := sessionDir(j.ID)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	current := j.cursor
	if current == nil || current.ID != j.ID {
		current = &journalCursor{ID: j.ID}
	}
	ops, err := current.State.operations(dir, j)
	if err != nil {
		return err
	}
	ops = append(ops, extra...)
	if len(ops) == 0 {
		return nil
	}
	if current.headOnly && (len(ops) != 1 || ops[0].Type != "session.set") {
		return errors.New("incomplete journal may only update session metadata")
	}
	next := *current
	next.Seq++
	next.Commit = makeID()
	next.Updated = time.Now().UTC()
	if err = next.State.apply(ops, fullJournal); err != nil {
		return err
	}

	frame := eventRecord{Version: eventFormat, Seq: next.Seq, At: next.Updated, Events: ops, Commit: next.Commit}
	data, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	flush := len(ops) != 1 || ops[0].Type != "assistant.delta"
	next.Offset, err = commitRecord(dir, current, append(data, '\n'), flush)
	if err != nil {
		return err
	}
	j.cursor = &next
	j.changedMessages = nil
	j.Updated = next.Updated
	j.Draft = next.State.Draft
	if len(next.State.Changes) > 0 || len(j.Changes) > 0 {
		j.Changes = slices.Clone(next.State.Changes)
	}
	if j.legacyFile {
		_, old, _ := journalPaths(j.ID)
		if _, e := os.Stat(old + ".v1-backup"); errors.Is(e, os.ErrNotExist) {
			e = os.Rename(old, old+".v1-backup")
			j.legacyFile = e != nil && !errors.Is(e, os.ErrNotExist)
		} else if e == nil {
			j.legacyFile = false
		}
	}
	headChanged := ops[0].Type == "session.set" || ops[0].Type == "session.create"
	// Geometric spacing keeps snapshot rewrites amortized as a chat grows.
	if !next.headOnly && (next.Seq-next.lastSnapshot >= max(int64(128), next.lastSnapshot/4) || (current.Seq == 0 && len(next.State.Messages) >= 128)) {
		if writeEventSnapshot(dir, &next) == nil {
			next.lastSnapshot = next.Seq
			headChanged = true
		}
	}
	if headChanged {
		saveSessionHead(j)
	}
	return nil
}

func readEventJournal(id string, view journalView) (journal, error) {
	dir, err := sessionDir(id)
	if err != nil {
		return journal{}, err
	}
	f, err := openJournalReader(filepath.Join(dir, "events.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return journal{}, ErrSessionMissing
	}
	if err != nil {
		return journal{}, err
	}
	defer f.Close()
	c, err := replayEventFile(f, dir, id, view)
	if err != nil {
		return journal{}, err
	}
	return c.materialize(dir, view)
}
