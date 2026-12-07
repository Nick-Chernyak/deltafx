package engine

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"deltafx/internal/profile"
)

// Each accepted input owns one file until committed or withdrawn. The journal
// stores its ID, so a crash after the commit cannot redeliver the prompt.
// A late UI receipt can remove only that file, even after the session reopens.
func validInputID(id string) bool {
	if len(id) != 40 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func inputDirectory(id string) (string, error) {
	dir, err := sessionDir(id)
	return filepath.Join(dir, "pending"), err
}

func (c *Client) AcceptInput(text string, pics []Image) (Followup, error) {
	if strings.TrimSpace(text) == "" && len(pics) == 0 {
		return Followup{}, errors.New("empty message")
	}
	c.inputMu.Lock()
	defer c.inputMu.Unlock()
	dir, err := inputDirectory(c.ID)
	if err != nil {
		return Followup{}, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return Followup{}, err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return Followup{}, err
	}
	var seq uint64
	for i := len(files) - 1; i >= 0; i-- {
		if name := files[i].Name(); validInputID(name) {
			seq, _ = strconv.ParseUint(name[:16], 16, 64)
			break
		}
	}
	input := Followup{ID: fmt.Sprintf("%016x%s", seq+1, makeID()), Text: text, Images: slices.Clone(pics)}
	f, err := os.CreateTemp(dir, ".staging-*")
	if err != nil {
		return Followup{}, err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(input)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = profile.Replace(f.Name(), filepath.Join(dir, input.ID))
	}
	return input, err
}

func ForgetInput(session, id string) error {
	if id == "" {
		return nil
	}
	if !validInputID(id) {
		return errors.New("invalid input ID")
	}
	dir, err := inputDirectory(session)
	if err != nil {
		return err
	}
	err = os.Remove(filepath.Join(dir, id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (c *Client) settleInput(id string) {
	if err := ForgetInput(c.ID, id); err != nil {
		c.emit(Event{Kind: "notice", Text: "Could not clear saved input: " + err.Error()})
	}
}

// Call only on a newly opened, idle writer. Restored drafts remain on disk
// until the UI acknowledges receipt.
func (c *Client) RecoverInputs() ([]Followup, error) {
	dir, err := inputDirectory(c.ID)
	if err != nil {
		return nil, err
	}
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	applied := make(map[string]bool)
	for _, m := range c.j.Messages {
		if m.InputID != "" {
			applied[m.InputID] = true
		}
	}
	var drafts []Followup
	for _, file := range files {
		id := file.Name()
		if !validInputID(id) {
			continue
		}
		if applied[id] {
			c.settleInput(id)
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, id))
		if err != nil {
			return nil, err
		}
		var f Followup
		if err := json.Unmarshal(body, &f); err != nil {
			return nil, err
		}
		if f.ID != id {
			return nil, errors.New("saved input ID differs from its file")
		}
		drafts = append(drafts, f)
	}
	return drafts, nil
}
