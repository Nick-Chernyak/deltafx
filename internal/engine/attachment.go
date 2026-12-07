package engine

import (
	"deltafx/internal/conversation"
	"deltafx/internal/images"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func imageFile(workspace string, args json.RawMessage) (*Image, error) {
	var a struct{ Path string }
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, err
	}
	switch strings.ToLower(filepath.Ext(a.Path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
	default:
		return nil, nil
	}
	if !filepath.IsLocal(a.Path) || strings.Contains(a.Path, ":") {
		return nil, errors.New("use a workspace-relative image path")
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(a.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, images.MaxSourceBytes+1))
	if err != nil {
		return nil, err
	}
	image, err := images.FromBytes(filepath.Base(a.Path), b)
	if err != nil {
		return nil, err
	}
	return &Image{Data: image.Data, MIME: image.MIME, Name: image.Name}, nil
}

type toolOutput struct {
	saveFull bool
	deferred bool
	review   *conversation.ToolReview
	stop     string
	text     string
	images   []Image
}

func textOutput(text string, err error) (toolOutput, error) { return toolOutput{text: text}, err }
func imageOutput(img *Image) toolOutput {
	return toolOutput{text: fmt.Sprintf("Read workspace image (%s).", img.MIME), images: []Image{*img}}
}
