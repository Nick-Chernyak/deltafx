package providers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// NativeInputReceipts is used only after an interrupted Claude transport lost
// an acknowledgment for an input carrying a published report. Inspect UUIDs
// in this session's file without reading its message bodies into the harness.
// The predecessor must still be the tip to prove an input was never persisted.
func NativeInputReceipts(session string, before map[string]string) (map[string]bool, error) {
	if len(session) != 36 || strings.Trim(session, "0123456789abcdefABCDEF-") != "" {
		return nil, errors.New("invalid Claude session UUID")
	}
	cfg := os.Getenv("CLAUDE_CONFIG_DIR")
	if cfg == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		cfg = filepath.Join(home, ".claude")
	}
	base := filepath.Join(cfg, "projects")
	dirs, err := os.ReadDir(base)
	if err != nil {
		return nil, err
	}
	var transcript string
	for _, entry := range dirs {
		p := filepath.Join(base, entry.Name(), session+".jsonl")
		if !entry.IsDir() {
			continue
		}
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		if transcript != "" {
			return nil, errors.New("multiple transcripts match this Claude session")
		}
		transcript = p
	}
	if transcript == "" {
		return nil, errors.New("Claude session transcript is unavailable")
	}
	f, err := os.Open(transcript)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	seen := map[string]bool{}
	var tip string
	for {
		var row struct {
			Type, UUID, SessionID string
			IsSidechain           bool
		}
		err := d.Decode(&row)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if row.IsSidechain || row.SessionID != session || row.UUID == "" {
			continue
		}
		switch row.Type {
		case "user", "assistant", "system":
			tip = row.UUID
		}
		if _, wanted := before[row.UUID]; wanted && row.Type == "user" {
			seen[row.UUID] = true
		}
	}
	for id, predecessor := range before {
		if !seen[id] && (tip == "" || tip != predecessor) {
			return nil, fmt.Errorf("Claude transcript cannot establish receipt of input %s", id)
		}
		if !seen[id] {
			seen[id] = false
		}
	}
	return seen, nil
}
