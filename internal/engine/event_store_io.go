package engine

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"

	"deltafx/internal/profile"
)

var errStaleSession = errors.New("session has a newer commit; reopen it before saving")

func commitSuffix(token string) []byte { return []byte(`"commit":"` + token + "\"}\n") }

func matchesAnchor(f *os.File, offset int64, token string) bool {
	if len(token) != 24 {
		return false
	}
	suffix := commitSuffix(token)
	if offset < int64(len(suffix)) {
		return false
	}
	buf := make([]byte, len(suffix))
	_, err := f.ReadAt(buf, offset-int64(len(buf)))
	return err == nil && bytes.Equal(buf, suffix)
}

// Lock a byte outside the data region. Read-only UI snapshots can proceed
// while another handle appends; two writers can never both commit at seq+1.
func commitRecord(dir string, previous *journalCursor, line []byte, flush bool) (int64, error) {
	f, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	lock := windows.Overlapped{OffsetHigh: 0x7ffffff0}
	handle := windows.Handle(f.Fd())
	if err = windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &lock); err != nil {
		return 0, err
	}
	defer windows.UnlockFileEx(handle, 0, 1, 0, &lock)

	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if st.Size() < previous.Offset || (previous.Seq > 0 && !matchesAnchor(f, previous.Offset, previous.Commit)) {
		return 0, errStaleSession
	}
	if st.Size() > previous.Offset {
		// A complete extra line belongs to a newer writer. Only an unterminated
		// suffix may be discarded, including a failed first migration attempt.
		r := bufio.NewReader(io.NewSectionReader(f, previous.Offset, st.Size()-previous.Offset))
		for {
			_, e := r.ReadSlice('\n')
			switch e {
			case nil:
				return 0, errStaleSession
			case bufio.ErrBufferFull:
				continue
			case io.EOF:
			default:
				return 0, e
			}
			break
		}
		if err = f.Truncate(previous.Offset); err != nil {
			return 0, err
		}
	}
	_, err = f.WriteAt(line, previous.Offset)
	if err == nil && flush {
		err = f.Sync()
	}
	if err != nil {
		// Roll back even a full write whose durability barrier failed. Never
		// report success to a caller waiting to publish a filesystem change.
		rollback := f.Truncate(previous.Offset)
		if rollback == nil && flush {
			rollback = f.Sync()
		}
		return 0, errors.Join(err, rollback)
	}
	return previous.Offset + int64(len(line)), nil
}

type eventSnapshot struct {
	Version int             `json:"version"`
	SHA256  string          `json:"sha256"`
	Cursor  json.RawMessage `json:"cursor"`
}

func writeEventSnapshot(dir string, c *journalCursor) error {
	return writeCursorFile(dir, "snapshot.json", c, true)
}

func writeCursorFile(dir, name string, c *journalCursor, durable bool) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	snap := eventSnapshot{Version: eventFormat, SHA256: hex.EncodeToString(sum[:]), Cursor: data}
	f, err := os.CreateTemp(dir, ".index-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(snap)
	if err == nil && durable {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return profile.Replace(f.Name(), filepath.Join(dir, name))
}

func loadCursorFile(id, dir, name string, log *os.File, size int64, view journalView) *journalCursor {
	empty := &journalCursor{ID: id}
	f, err := openJournalReader(filepath.Join(dir, name))
	if err != nil {
		return empty
	}
	defer f.Close()
	var snap eventSnapshot
	if err = json.NewDecoder(f).Decode(&snap); err != nil || snap.Version != eventFormat {
		return empty
	}
	sum := sha256.Sum256(snap.Cursor)
	if snap.SHA256 != hex.EncodeToString(sum[:]) {
		return empty
	}
	var c journalCursor
	if view != fullJournal {
		// Read an anchored snapshot without decoding its message text, image
		// references, or saved tool results. Only a full snapshot carries usage.
		head := struct {
			*journalCursor
			State struct {
				Meta  map[string]json.RawMessage `json:"meta"`
				Usage json.RawMessage            `json:"usage"`
			} `json:"state"`
		}{journalCursor: &c}
		err = json.Unmarshal(snap.Cursor, &head)
		c.State.Meta = head.State.Meta
		if err == nil && view == journalUsage && len(head.State.Usage) > 0 {
			err = json.Unmarshal(head.State.Usage, &c.State.Usage)
		}
	} else {
		err = json.Unmarshal(snap.Cursor, &c)
	}
	if err != nil || c.ID != id || c.Seq < 1 || c.Offset <= 0 || c.Offset > size || !matchesAnchor(log, c.Offset, c.Commit) {
		return empty
	}
	c.lastSnapshot = c.Seq
	return &c
}

func replayEventFile(f *os.File, dir, id string, view journalView) (*journalCursor, error) {
	// Pin the length: this reader never observes half of a later append or
	// chases a writer. Ignore only the last unterminated line.
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var c *journalCursor
	if view == journalMetadata {
		c = loadCursorFile(id, dir, "header.json", f, st.Size(), view)
	}
	if c == nil || c.Seq == 0 {
		c = loadCursorFile(id, dir, "snapshot.json", f, st.Size(), view)
	}
	return replayEventTail(f, st.Size(), c, view)
}

// Replay only commits beyond this validated boundary; a stale history-picker
// index uses the same checks as a complete chat restore.
func replayEventTail(f *os.File, size int64, c *journalCursor, view journalView) (*journalCursor, error) {
	return replayEventPrefix(f, size, c, view, nil)
}

// A historical fork can end before a message inside a bulk import record.
// Validate the full record, then fold exactly the events preceding that point.
func replayEventPrefix(f *os.File, size int64, c *journalCursor, view journalView, stop func(*journalCursor, eventRecord) (int, bool)) (*journalCursor, error) {
	reader := bufio.NewReader(io.NewSectionReader(f, c.Offset, size-c.Offset))
	for {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		var record eventRecord
		if err = decodeEventRecord(line, &record, view); err != nil {
			return nil, fmt.Errorf("read session %s at byte %d: %w", c.ID, c.Offset, err)
		}
		if record.Version != eventFormat || record.Seq != c.Seq+1 || len(record.Commit) != 24 || len(record.Events) == 0 || !bytes.HasSuffix(line, commitSuffix(record.Commit)) {
			return nil, fmt.Errorf("invalid session record at byte %d", c.Offset)
		}
		ops := record.Events
		finished := false
		if stop != nil {
			if n, ok := stop(c, record); ok {
				ops, finished = ops[:n], true
				c.forkLastOps = &n
			}
		}
		if err = c.State.apply(ops, view); err != nil {
			return nil, fmt.Errorf("session record %d: %w", record.Seq, err)
		}
		c.Updated = record.At
		c.Commit = record.Commit
		c.Seq = record.Seq
		c.Offset += int64(len(line))
		if finished {
			break
		}
	}
	if c.Seq == 0 {
		return nil, ErrSessionMissing
	}
	return c, nil
}

// Session permissions and tab titles are independent of potentially large
// tool payloads. Validate JSON syntax but skip allocating those fields.
func decodeEventRecord(line []byte, record *eventRecord, view journalView) error {
	if view == fullJournal {
		return json.Unmarshal(line, record)
	}
	type headerEvent struct {
		Type  string                     `json:"type"`
		Set   map[string]json.RawMessage `json:"set,omitempty"`
		Usage json.RawMessage            `json:"usage,omitempty"`
	}
	var row struct {
		Version int           `json:"v"`
		Seq     int64         `json:"seq"`
		At      time.Time     `json:"at"`
		Events  []headerEvent `json:"events"`
		Commit  string        `json:"commit"`
	}
	if err := json.Unmarshal(line, &row); err != nil {
		return err
	}
	record.Version, record.Seq, record.At, record.Commit = row.Version, row.Seq, row.At, row.Commit
	for _, ev := range row.Events {
		op := sessionEvent{Type: ev.Type, Set: ev.Set}
		if view == journalUsage && ev.Type == "model_call" && len(ev.Usage) > 0 {
			if err := json.Unmarshal(ev.Usage, &op.Usage); err != nil {
				return err
			}
		}
		record.Events = append(record.Events, op)
	}
	return nil
}
