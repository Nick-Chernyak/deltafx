// Package images prepares clipboard and file attachments for FX's ACP input.
package images

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
)

type Image struct {
	Name, MIME, Data string
}

var ErrNoImage = errors.New("no image on clipboard")

// FX limits each encoded image to 5 MiB and a whole JSON-RPC frame to 8 MiB.
// Keep space for the non-image fields. The engine checks the complete frame.
const (
	maxEncoded = 5 << 20
	maxFile    = maxEncoded / 4 * 3
	maxBatch   = (8 << 20) - (512 << 10)
	maxSide    = 8000
	maxFiles   = 20
)

func ValidateBatch(batch []Image) error {
	if len(batch) > maxFiles {
		return fmt.Errorf("attach up to %d images per message", maxFiles)
	}
	size := 0
	for _, img := range batch {
		if len(img.Data) > maxEncoded {
			return fmt.Errorf("%s is too large for FX", img.Name)
		}
		size += len(img.Data)
	}
	if size > maxBatch {
		return errors.New("these images exceed FX's message size limit; use smaller images or send them in separate messages")
	}
	return nil
}

// ReadFiles is all-or-nothing, in the order the caller supplied.
func ReadFiles(paths []string) ([]Image, error) {
	if len(paths) == 0 {
		return nil, errors.New("choose at least one image")
	}
	if len(paths) > maxFiles {
		return nil, fmt.Errorf("attach up to %d images per message", maxFiles)
	}
	var result []Image
	for _, path := range paths {
		img, err := readFile(path)
		if err != nil {
			return nil, err
		}
		result = append(result, img)
		if err := ValidateBatch(result); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func readFile(path string) (Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return Image{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Image{}, err
	}
	name := filepath.Base(path)
	if !info.Mode().IsRegular() {
		return Image{}, fmt.Errorf("%s is not a regular file", name)
	}
	if info.Size() > maxFile {
		return Image{}, fmt.Errorf("%s exceeds FX's per-image limit of 3.75 MiB; use a smaller copy", name)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return Image{}, err
	}
	return encode(name, raw)
}

func encode(name string, raw []byte) (Image, error) {
	if len(raw) > maxFile {
		return Image{}, fmt.Errorf("%s exceeds FX's per-image limit of 3.75 MiB", name)
	}
	var width, height int
	var mime string
	if w, h, ok := webpDimensions(raw); ok {
		width, height, mime = w, h, "image/webp"
	} else {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			return Image{}, fmt.Errorf("%s: expected a PNG, JPEG, GIF, or WebP image", name)
		}
		width, height, mime = cfg.Width, cfg.Height, "image/"+format
	}
	if width <= 0 || height <= 0 || width > maxSide || height > maxSide {
		return Image{}, fmt.Errorf("%s: FX accepts images up to %d pixels per side", name, maxSide)
	}
	return Image{Name: name, MIME: mime, Data: base64.StdEncoding.EncodeToString(raw)}, nil
}

// Read only the WebP canvas header. The bytes are passed through to FX.
func webpDimensions(b []byte) (int, int, bool) {
	if len(b) < 25 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return 0, 0, false
	}
	end := uint64(binary.LittleEndian.Uint32(b[4:])) + 8
	payload := uint64(binary.LittleEndian.Uint32(b[16:]))
	if end > uint64(len(b)) || 20+payload > end {
		return 0, 0, false
	}
	switch string(b[12:16]) {
	case "VP8X":
		if payload == 10 {
			le24 := func(p []byte) int { return int(p[0]) | int(p[1])<<8 | int(p[2])<<16 }
			return 1 + le24(b[24:27]), 1 + le24(b[27:30]), true
		}
	case "VP8 ":
		if payload >= 10 && string(b[23:26]) == "\x9d\x01\x2a" {
			return int(binary.LittleEndian.Uint16(b[26:]) & 0x3fff), int(binary.LittleEndian.Uint16(b[28:]) & 0x3fff), true
		}
	case "VP8L":
		if payload >= 5 && b[20] == 0x2f {
			n := binary.LittleEndian.Uint32(b[21:])
			return 1 + int(n&0x3fff), 1 + int((n>>14)&0x3fff), true
		}
	}
	return 0, 0, false
}

// Encode ordinary screenshots losslessly. A photo-heavy desktop can exceed
// FX's per-image limit as PNG, in which case JPEG usually fits.
func encodeScreenshot(pixels image.Image) (Image, error) {
	var out bytes.Buffer
	if err := png.Encode(&out, pixels); err != nil {
		return Image{}, err
	}
	if out.Len() <= maxFile {
		return encode("screenshot.png", out.Bytes())
	}
	out.Reset()
	if err := jpeg.Encode(&out, pixels, &jpeg.Options{Quality: 80}); err != nil {
		return Image{}, err
	}
	return encode("screenshot.jpg", out.Bytes())
}
