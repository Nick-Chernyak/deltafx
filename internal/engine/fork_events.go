package engine

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Keep event times and registration order in the new chat. A second fork
// inside inherited history must see only the workers and settings that
// existed there, even after the original chat is deleted.
func copyForkEvents(source journal, dest *journal, workers map[string]string) (*journalCursor, error) {
	srcDir, err := sessionDir(source.ID)
	if err != nil {
		return nil, err
	}
	dstDir, err := sessionDir(dest.ID)
	if err != nil {
		return nil, err
	}
	f, err := openJournalReader(filepath.Join(srcDir, "events.jsonl"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := os.MkdirAll(dstDir, 0700); err != nil {
		return nil, err
	}
	stage, err := os.CreateTemp(dstDir, ".fork-*")
	if err != nil {
		return nil, err
	}
	defer func() { stage.Close(); os.Remove(stage.Name()) }()
	cursor := &journalCursor{ID: dest.ID}
	reader := bufio.NewReader(io.NewSectionReader(f, 0, source.cursor.Offset))
	blobs := map[string]bool{}
	for {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) && len(line) == 0 {
			break
		}
		if err != nil {
			return nil, err
		}
		var record eventRecord
		if err := json.Unmarshal(line, &record); err != nil {
			return nil, err
		}
		events := record.Events
		if record.Seq == source.cursor.Seq && source.cursor.forkLastOps != nil {
			events = events[:*source.cursor.forkLastOps]
		}
		record.Events = nil
		for _, op := range events {
			switch op.Type {
			case "undo.intent", "undo.complete", "model_call":
				continue
			case "session.create", "session.set":
				delete(op.Set, "subsession")
				delete(op.Set, "inheritedReports")
				if op.Type == "session.create" {
					op.Set["id"], _ = json.Marshal(dest.ID)
					op.Set["parent"], _ = json.Marshal(dest.ParentID)
				}
				delete(op.Set, "agentCallId")
				delete(op.Set, "agentMail")
				if raw := op.Set["native"]; len(raw) > 0 && dest.Native != nil && string(raw) != "null" {
					var state nativeSessionState
					if err := json.Unmarshal(raw, &state); err != nil {
						return nil, err
					}
					// The CLI keeps inherited message UUIDs. A second fork
					// resolves them in this copy, even if the source is gone.
					state.SessionID = dest.Native.SessionID
					state.Started = dest.Native.Started
					state.PendingInputs = nil
					state.UsageBaseline = nil
					op.Set["native"], err = json.Marshal(state)
					if err != nil {
						return nil, err
					}
				}
				if raw, ok := op.Set["children"]; ok {
					var old map[string]string
					if len(raw) > 0 {
						if err := json.Unmarshal(raw, &old); err != nil {
							return nil, err
						}
					}
					copies := map[string]string{}
					for name, id := range old {
						if to := workers[id]; to != "" {
							copies[name] = to
						}
					}
					op.Set["children"], _ = json.Marshal(copies)
				}
				if len(op.Set) == 0 {
					continue
				}
			}
			if m := op.Message; m != nil {
				refs := make([]blobRef, 0, len(m.ImageBlobs)+1)
				for _, im := range m.ImageBlobs {
					refs = append(refs, im.blobRef)
				}
				if m.OutputBlob != nil {
					refs = append(refs, *m.OutputBlob)
				}
				for _, ref := range refs {
					if blobs[ref.SHA256] {
						continue
					}
					data, err := readBlob(srcDir, ref.SHA256, ref.Bytes)
					if err != nil {
						return nil, err
					}
					if _, err := writeBlob(dstDir, data); err != nil {
						return nil, err
					}
					blobs[ref.SHA256] = true
				}
				if m.Role == "tool" && (m.Name == "subagent" || m.Name == "toolbox") {
					for from, to := range workers {
						m.Text = strings.ReplaceAll(m.Text, `"session":"`+from+`"`, `"session":"`+to+`"`)
					}
				}
			}
			record.Events = append(record.Events, op)
		}
		if len(record.Events) == 0 {
			continue
		}
		record.Seq, record.Commit = cursor.Seq+1, makeID()
		if err := cursor.State.apply(record.Events, fullJournal); err != nil {
			return nil, err
		}
		data, err := json.Marshal(record)
		if err != nil {
			return nil, err
		}
		n, err := stage.Write(append(data, '\n'))
		if err != nil {
			return nil, err
		}
		cursor.Offset += int64(n)
		cursor.Seq, cursor.Commit, cursor.Updated = record.Seq, record.Commit, record.At
	}
	if err := stage.Sync(); err != nil {
		return nil, err
	}
	if err := stage.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(stage.Name(), filepath.Join(dstDir, "events.jsonl")); err != nil {
		return nil, err
	}
	return cursor, nil
}
