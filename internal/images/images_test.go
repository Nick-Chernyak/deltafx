package images

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadFilesKeepsOrderAndRejectsPartialBatch(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for i, name := range []string{"левая картинка.png", "右.png"} {
		pixels := image.NewRGBA(image.Rect(0, 0, 2, 1))
		pixels.SetRGBA(0, 0, color.RGBA{R: uint8(i + 1), A: 255})
		var raw bytes.Buffer
		if err := png.Encode(&raw, pixels); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, raw.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	attached, err := ReadFiles(paths)
	if err != nil || len(attached) != 2 {
		t.Fatalf("read pair: %v, %v", attached, err)
	}
	for i, img := range attached {
		expected, err := os.ReadFile(paths[i])
		if err != nil {
			t.Fatal(err)
		}
		data, err := base64.StdEncoding.DecodeString(img.Data)
		if img.Name != filepath.Base(paths[i]) || img.MIME != "image/png" || err != nil || !bytes.Equal(data, expected) {
			t.Fatalf("attachment %d does not match the file", i)
		}
	}
	bad := filepath.Join(dir, "text.png")
	if err := os.WriteFile(bad, []byte("not an image"), 0600); err != nil {
		t.Fatal(err)
	}
	if batch, err := ReadFiles(append(paths, bad)); err == nil || batch != nil {
		t.Fatal("returned a partial batch with an invalid file")
	}
}

func TestCaptureLimitIsPerOriginal(t *testing.T) {
	data := strings.Repeat("A", base64.StdEncoding.EncodedLen(MaxSourceBytes))
	batch := make([]Image, 21)
	for i := range batch {
		batch[i].Data = data
	}
	if err := ValidateBatch(batch); err != nil {
		t.Fatal(err)
	}
	if err := ValidateBatch([]Image{{Data: data + "AAAA"}}); err == nil {
		t.Fatal("accepted oversized image")
	}
}
