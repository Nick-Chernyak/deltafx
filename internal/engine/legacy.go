package engine

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"deltafx/internal/conversation"
	"deltafx/internal/images"
)

var oldSessionID = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")

func legacyBlob(root *os.Root, digest string, listed []string, limit int64) ([]byte, error) {
	hash, err := hex.DecodeString(digest)
	if err != nil || len(hash) != sha256.Size || !slices.Contains(listed, digest) {
		return nil, errors.New("invalid old FX blob reference")
	}
	f, err := root.Open(filepath.Join("blobs", digest))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	if int64(len(b)) > limit || !bytes.Equal(hash, sum[:]) {
		return nil, errors.New("old FX blob exceeds the limit or has the wrong checksum")
	}
	return b, nil
}

func legacyMessage(root *os.Root, role string, data json.RawMessage, listed []string) (conversation.Message, error) {
	m := conversation.Message{Role: role}
	var ref struct {
		Hash string `json:"$blob"`
	}
	if err := json.Unmarshal(data, &ref); err != nil {
		return m, err
	}
	if ref.Hash != "" {
		b, err := legacyBlob(root, ref.Hash, listed, 16<<20)
		if err != nil {
			return m, err
		}
		data = b
	}
	var content struct {
		Text   string
		Images []struct {
			Blob   string
			Inline string `json:"inline_data"`
		}
	}
	if err := json.Unmarshal(data, &content); err != nil {
		return m, err
	}
	m.Text = content.Text
	var missing int
	var batch []images.Image
	for _, pic := range content.Images {
		var raw []byte
		var err error
		switch {
		case pic.Blob != "":
			raw, err = legacyBlob(root, pic.Blob, listed, images.MaxSourceBytes)
		case pic.Inline != "":
			raw, err = base64.StdEncoding.DecodeString(pic.Inline)
		default:
			missing++
			continue
		}
		if err != nil {
			missing++
			continue
		}
		im, err := images.FromBytes("FX image", raw)
		if err != nil || images.ValidateBatch(append(batch, im)) != nil {
			missing++
			continue
		}
		batch = append(batch, im)
		m.Images = append(m.Images, conversation.Image{MIME: im.MIME, Data: im.Data})
	}
	if missing > 0 {
		m.Text += fmt.Sprintf(" [%d historical image attachment(s) available only in the original FX journal]", missing)
	}
	return m, nil
}

// ImportLegacy reads completed text turns from an FX v2 journal. The old
// journal stays intact. Only digest-verified blob files in that session are read.
func ImportLegacy(id, workspace, provider, title string) (string, error) {
	if !oldSessionID.MatchString(id) {
		return "", errors.New("invalid old FX session ID")
	}
	old := os.Getenv("FX_HOME")
	if old == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		old = filepath.Join(home, ".fx")
	}
	root, err := os.OpenRoot(filepath.Join(old, "sessions", "v2", id))
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.Open("log.jsonl")
	if err != nil {
		return "", fmt.Errorf("open previous FX transcript (use a new tab to start fresh): %w", err)
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 16<<10), 16<<20)
	j := journal{Version: 1, Summary: Summary{ID: makeID(), Workspace: workspace, Provider: provider, Title: title}, Mode: "ask"}
	var pending []conversation.Message
	header := false
	for s.Scan() {
		var row struct {
			Kind, ID, Type, Workspace, CRC string
			Data                           json.RawMessage
			Blobs                          []string
		}
		line := s.Bytes()
		if err = json.Unmarshal(line, &row); err != nil {
			return "", err
		}
		index := bytes.LastIndex(line, []byte(`,"crc":"`))
		if index < 0 || fmt.Sprintf("%08x", crc32.Checksum(line[:index], crc32.MakeTable(crc32.Castagnoli))) != row.CRC {
			return "", errors.New("previous FX transcript has an invalid checksum")
		}
		switch row.Kind {
		case "session_created":
			if row.ID != id || !strings.EqualFold(filepath.Clean(row.Workspace), filepath.Clean(workspace)) {
				return "", errors.New("previous session belongs to another workspace")
			}
			header = true
		case "turn_started":
			pending = nil
		case "item":
			if row.Type != "user" && row.Type != "assistant" {
				continue
			}
			m, err := legacyMessage(root, row.Type, row.Data, row.Blobs)
			if err != nil {
				return "", err
			}
			if m.Text != "" || len(m.Images) > 0 {
				pending = append(pending, m)
			}
		case "turn_committed":
			j.Messages = append(j.Messages, pending...)
			pending = nil
		}
	}
	if err = s.Err(); err != nil {
		return "", err
	}
	if !header {
		return "", errors.New("unrecognized old FX journal")
	}
	if err = saveJournal(&j); err != nil {
		return "", err
	}
	return j.ID, nil
}
