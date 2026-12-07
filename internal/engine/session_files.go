package engine

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func sessionDir(id string) (string, error) {
	dir, _, err := journalPaths(id)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, id), nil
}

func sessionTranscript(id string) string {
	dir, legacy, err := journalPaths(id)
	if err != nil {
		return ""
	}
	events := filepath.Join(dir, id, "events.jsonl")
	if _, err := os.Stat(events); errors.Is(err, os.ErrNotExist) {
		return legacy
	}
	return events
}

// A small, disposable index for pickers and worker permission checks. Its
// commit anchor is validated against events.jsonl before replaying the tail.
type sessionHead struct {
	Summary
	Mode, AgentName string
	Children        map[string]string
}

func saveSessionHead(j *journal) {
	dir, err := sessionDir(j.ID)
	if err != nil {
		return
	}
	head := *j.cursor
	head.State = eventState{Meta: head.State.Meta}
	_ = writeCursorFile(dir, "header.json", &head, false)
}

func loadSessionHead(id string) (sessionHead, error) {
	j, err := readEventHead(id)
	return sessionHead{Summary: j.Summary, Mode: j.Mode, AgentName: j.AgentName, Children: j.Children}, err
}

// SavedName resolves an explicit name from the journal even if the process
// stopped between saving it and updating its cached label in tabs.json.
func SavedName(id, workspace, provider string) (string, bool) {
	head, err := loadSessionHead(id)
	if err != nil || !head.Named || !strings.EqualFold(head.Workspace, workspace) || head.Provider != provider {
		return "", false
	}
	return head.Title, true
}

func sessionBytes(id string) (int64, error) {
	dir, legacy, err := journalPaths(id)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, path := range []string{legacy, legacy + ".v1-backup"} {
		entry, err := os.Stat(path)
		if err == nil {
			total += entry.Size()
		} else if !errors.Is(err, os.ErrNotExist) {
			return 0, err
		}
	}
	dir = filepath.Join(dir, id)
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err == nil {
			total += info.Size()
		}
		return err
	})
	if errors.Is(err, os.ErrNotExist) {
		return total, nil
	}
	return total, err
}

func removeSessionFiles(id string) error {
	dir, _, err := journalPaths(id) // validates the fixed-length, hexadecimal child name
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range []string{id + ".json", id + ".json.v1-backup"} {
		if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return root.RemoveAll(id)
}
