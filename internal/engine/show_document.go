package engine

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	"deltafx/internal/conversation"
	"deltafx/internal/document"
)

const documentPreviewGuidance = "Offer or show a preview when a new Markdown document is the primary deliverable, or when proposing a specific section (use its heading anchor). For an incidental reference, include a clickable link without opening a preview. Always include a workspace-relative Markdown link in your response, even if you previewed the document."

func (c *Client) canShowDocument() bool {
	return c.j.ParentID == "" && c.owner == nil && c.interactive && c.emit != nil
}

func (c *Client) showDocument(call conversation.Call) (string, error) {
	if !c.canShowDocument() {
		return "", errors.New("show_document requires an interactive parent chat; no preview was requested")
	}
	var args struct{ Path, Anchor string }
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return "", err
	}
	if strings.IndexFunc(args.Anchor, unicode.IsControl) >= 0 {
		return "", errors.New("document anchor must not contain control characters")
	}
	path, text, err := document.Read(c.j.Workspace, args.Path)
	if err != nil {
		return "", err
	}
	c.emit(Event{Kind: "show_document", Path: path, Text: text, Anchor: args.Anchor})
	return "Requested document preview: " + path, nil
}
