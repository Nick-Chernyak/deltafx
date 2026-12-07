package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deltafx/internal/conversation"
	"deltafx/internal/images"
	"deltafx/internal/mods"
	"deltafx/internal/providers"
)

func samplePNG(t *testing.T, width, targetBytes int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, width, 1))); err != nil {
		t.Fatal(err)
	}
	if targetBytes <= b.Len() {
		return b.Bytes()
	}
	// Insert a valid ancillary PNG chunk before IEND, keeping the pixels
	// and exact byte size independent of the installed compression library.
	part := make([]byte, targetBytes-b.Len())
	binary.BigEndian.PutUint32(part, uint32(len(part)-12))
	copy(part[4:], "paDd")
	binary.BigEndian.PutUint32(part[len(part)-4:], crc32.ChecksumIEEE(part[4:len(part)-4]))
	return append(append(bytes.Clone(b.Bytes()[:b.Len()-12]), part...), b.Bytes()[b.Len()-12:]...)
}

func TestFourMiBImageCaptureReopenAndHistoricalFork(t *testing.T) {
	dir := testWorkspace(t)
	raw := samplePNG(t, 32, 4<<20)
	path := filepath.Join(dir, "large.png")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	batch, err := images.ReadFiles([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	img := Image{Name: batch[0].Name, MIME: batch[0].MIME, Data: batch[0].Data}
	small := visionFixtures(t)[0]
	c := openTestChat(t, dir, "", nil)
	c.complete = func(ctx context.Context, req conversation.Request, _ func(string)) (conversation.Reply, error) {
		msg := req.Messages[len(req.Messages)-1]
		if len(msg.Images) != 1 || msg.Images[0] != small || !strings.Contains(msg.Text, "encoded size exceeds 5 MiB") {
			t.Fatalf("wire sizes %d; text %q", len(msg.Images), msg.Text)
		}
		savedDir, _ := sessionDir(c.ID)
		if !strings.Contains(msg.Text, filepath.Join(savedDir, "blobs", contentDigest(raw))) {
			t.Fatal(msg.Text)
		}
		return conversation.Reply{Text: "ok"}, nil
	}
	if err := c.Prompt(t.Context(), "look", []Image{img, small}); err != nil {
		t.Fatal(err)
	}
	if err := c.add(conversation.Message{Role: "user", Text: "next", Images: []Image{img}}); err != nil {
		t.Fatal(err)
	}
	id := c.ID
	c.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	c = openTestChat(t, dir, id, nil)
	if c.j.Messages[0].Images[0] != img {
		t.Fatal("source changed on reopen")
	}
	index := len(c.j.Messages) - 1
	f, _, err := ForkBefore(id, dir, "codex", index, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if err := DeleteSession(id, dir); err != nil {
		t.Fatal(err)
	}
	dest := openTestChat(t, dir, f.ID, nil)
	defer dest.Close()
	got, err := dest.RecoverInputs()
	if err != nil || len(got) != 1 || len(got[0].Images) != 1 || got[0].Images[0] != img {
		t.Fatal("fork draft lost image", err)
	}
	projected, err := dest.projectRequestImages(t.Context(), conversation.Request{Provider: "codex", Messages: dest.j.modelHistory()})
	folder, _ := sessionDir(f.ID)
	blob := filepath.Join(folder, "blobs", contentDigest(raw))
	if err != nil || !strings.Contains(projected.Messages[0].Text, blob) || dest.j.Messages[0].Images[0] != img {
		t.Fatal("fork projection did not preserve original", err)
	}
	body, err := os.ReadFile(blob)
	if err != nil || !bytes.Equal(body, raw) {
		t.Fatal("original missing", err)
	}
}

func TestSourceAndWireImageBoundaries(t *testing.T) {
	raw := samplePNG(t, 1, images.MaxSourceBytes)
	if _, err := images.FromBytes("limit.png", raw); err != nil {
		t.Fatal(err)
	}
	if _, err := images.FromBytes("over.png", append(raw, 0)); err == nil {
		t.Fatal("captured over 20 MiB")
	}
	wide := Image{MIME: "image/png", Data: base64.StdEncoding.EncodeToString(samplePNG(t, 2001, 0))}
	small := visionFixtures(t)[0]
	c := Client{}
	msg := conversation.Message{Role: "user", Images: []Image{wide}}
	for range 19 {
		msg.Images = append(msg.Images, small)
	}
	for _, count := range []int{20, 21} {
		if count == 21 {
			msg.Images = append(msg.Images, small)
		}
		projected, err := c.projectRequestImages(t.Context(), conversation.Request{Provider: "codex", Messages: []conversation.Message{msg}})
		got := projected.Messages[0]
		if err != nil || len(got.Images) != 20 || (got.Images[0] == wide) != (count == 20) || len(msg.Images) != count {
			t.Fatal(count, len(got.Images), err)
		}
	}
}

func TestTextModelUsesConfiguredVisionModel(t *testing.T) {
	dir := testWorkspace(t)
	t.Cleanup(mods.Close)
	pkg := t.TempDir()
	body := `{"name":"img","version":"1","providers":{"local":{"protocol":"openai-chat-completions","base_url":"http://127.0.0.1","auth":{"type":"none"},"vision_model":"vision","model_metadata":{"text":{"supports_vision":false},"vision":{"supports_vision":true}}}}}`
	if err := os.WriteFile(filepath.Join(pkg, "mod.json"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := mods.Run(t.Context(), dir, []string{"add", "--yes", pkg}, nil); err != nil {
		t.Fatal(err)
	}
	opts, err := providers.ModChoices()
	if err != nil || len(opts) != 1 {
		t.Fatal(opts, err)
	}
	c, err := Open(t.Context(), opts[0].ID, dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.j.Model = "text"
	img := visionFixtures(t)[0]
	if err := c.add(conversation.Message{Role: "user", Text: "inspect", Images: []Image{img}}); err != nil {
		t.Fatal(err)
	}
	req, err := c.projectRequestImages(t.Context(), conversation.Request{Provider: c.j.Provider, Model: "text", Messages: c.j.modelHistory()})
	if err != nil || len(req.Messages[0].Images) != 0 || !strings.Contains(req.Messages[0].Text, "vision tool") {
		t.Fatal("text route still received pixels", err)
	}
	c.complete = func(ctx context.Context, r conversation.Request, _ func(string)) (conversation.Reply, error) {
		if r.Model != "vision" || len(r.Messages[0].Images) != 1 || r.Messages[0].Images[0] != img {
			t.Fatal("wrong vision request", r.Model)
		}
		return conversation.Reply{Text: `{"images":[{"image_id":1,"status":"ok","summary":"red rectangle"}]}`}, nil
	}
	out, err := c.vision(t.Context(), json.RawMessage(`{"focus":"shape","image_ids":[1]}`))
	if err != nil || !strings.Contains(out, "red rectangle") {
		t.Fatal(out, err)
	}
}
