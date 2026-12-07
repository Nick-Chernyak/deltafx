package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportLegacyReadsOnlyCommittedVerifiedContent(t *testing.T) {
	old, project := t.TempDir(), t.TempDir()
	t.Setenv("FX_HOME", old)
	t.Setenv("DFX_HOME", t.TempDir())
	const id = "old-FX-id"
	dir := filepath.Join(old, "sessions", "v2", id)
	if err := os.MkdirAll(filepath.Join(dir, "blobs"), 0700); err != nil {
		t.Fatal(err)
	}
	blob := func(b []byte) string {
		t.Helper()
		hash := fmt.Sprintf("%x", sha256.Sum256(b))
		if err := os.WriteFile(filepath.Join(dir, "blobs", hash), b, 0600); err != nil {
			t.Fatal(err)
		}
		return hash
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	pic := blob(picture.Bytes())
	body := blob([]byte(`{"text":"a committed question","images":[{"blob":"` + pic + `"}]}`))
	var log strings.Builder
	line := func(fields map[string]any) {
		t.Helper()
		b, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		b = b[:len(b)-1]
		fmt.Fprintf(&log, "%s,\"crc\":\"%08x\"}\n", b, crc32.Checksum(b, crc32.MakeTable(crc32.Castagnoli)))
	}
	line(map[string]any{"kind": "session_created", "workspace": project, "id": id})
	line(map[string]any{"kind": "turn_started"})
	line(map[string]any{"kind": "item", "type": "user", "data": map[string]string{"$blob": body}, "blobs": []string{body, pic}})
	line(map[string]any{"kind": "item", "type": "assistant", "data": map[string]string{"text": "done"}})
	line(map[string]any{"kind": "turn_committed"})
	line(map[string]any{"kind": "turn_started"})
	line(map[string]any{"kind": "item", "type": "user", "data": map[string]string{"text": "incomplete"}})
	if err := os.WriteFile(filepath.Join(dir, "log.jsonl"), []byte(log.String()), 0600); err != nil {
		t.Fatal(err)
	}
	fresh, err := ImportLegacy(id, project, "claude", "Old chat")
	if err != nil {
		t.Fatal(err)
	}
	j, err := readJournal(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if len(j.Messages) != 2 || j.Messages[0].Text != "a committed question" || len(j.Messages[0].Images) != 1 || j.Messages[0].Images[0].MIME != "image/png" {
		t.Fatal("wrong transcript import")
	}
	if err := os.WriteFile(filepath.Join(dir, "blobs", body), []byte("altered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportLegacy(id, project, "claude", "changed"); err == nil {
		t.Fatal("accepted corrupt external content")
	}
}
