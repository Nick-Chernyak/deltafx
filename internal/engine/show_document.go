package engine

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	"deltafx/internal/conversation"
	"deltafx/internal/document"
)

const documentPreviewGuidance = "Offer or show a preview for a new Markdown deliverable or a specific section (use its heading anchor). Include a clickable Markdown link. Use a relative path inside the working directory. For a file elsewhere, give the user a local file link to open manually."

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
