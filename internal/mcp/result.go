package mcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"deltafx/internal/conversation"
	"deltafx/internal/images"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Result contains the text and native image parts of one admitted call.
type Result struct {
	Text   string
	Images []conversation.Image
}

var ErrToolFailure = errors.New("MCP tool reported an error")

func projectResult(res *sdk.CallToolResult) (Result, error) {
	var out Result
	content := make([]any, 0, len(res.Content))
	var structured json.RawMessage
	if res.StructuredContent != nil {
		b, err := json.Marshal(res.StructuredContent)
		if err != nil {
			return Result{}, err
		}
		structured = b
	}
	plain := !res.IsError && structured == nil && len(res.Content) > 0
	var lines []string
	var imageBytes int
	for _, block := range res.Content {
		switch b := block.(type) {
		case *sdk.TextContent:
			lines = append(lines, b.Text)
			if b.Annotations != nil || len(b.Meta) != 0 {
				plain = false
			} else if !res.IsError && structured != nil && sameJSON(b.Text, structured) {
				continue
			}
			content = append(content, b)
		case *sdk.ImageContent:
			plain = false
			delivery, err := projectImage(&out, &imageBytes, b.MIMEType, b.Data)
			if err != nil {
				return Result{}, err
			}
			content = append(content, mediaPart{"image", b.MIMEType, delivery, b.Annotations, b.Meta})
		case *sdk.AudioContent:
			plain = false
			content = append(content, mediaPart{"audio", b.MIMEType, unsupportedMedia, b.Annotations, b.Meta})
		case *sdk.EmbeddedResource:
			plain = false
			if b.Resource == nil || b.Resource.Blob == nil {
				content = append(content, b)
				continue
			}
			resource := *b.Resource
			delivery, err := projectImage(&out, &imageBytes, resource.MIMEType, resource.Blob)
			if err != nil {
				return Result{}, err
			}
			resource.Blob = nil
			if delivery == unsupportedMedia {
				delivery = "binary resource content was not sent to the model"
			}
			type resourceFields sdk.ResourceContents
			type resourcePart struct {
				resourceFields
				Delivery string `json:"delivery"`
			}
			content = append(content, struct {
				Type        string           `json:"type"`
				Resource    resourcePart     `json:"resource"`
				Annotations *sdk.Annotations `json:"annotations,omitempty"`
				Meta        sdk.Meta         `json:"_meta,omitempty"`
			}{"resource", resourcePart{resourceFields(resource), delivery}, b.Annotations, b.Meta})
		default:
			plain = false
			content = append(content, block)
		}
	}
	text := strings.Join(lines, "\n")
	if plain {
		out.Text = text
	} else {
		b, err := json.Marshal(struct {
			Content    []any           `json:"content"`
			Structured json.RawMessage `json:"structuredContent,omitempty"`
			IsError    bool            `json:"isError,omitempty"`
		}{content, structured, res.IsError})
		if err != nil {
			return Result{}, err
		}
		out.Text = string(b)
	}
	if res.IsError {
		return out, fmt.Errorf("%w: %s", ErrToolFailure, out.Text)
	}
	return out, nil
}

func sameJSON(text string, structured []byte) bool {
	if !json.Valid([]byte(text)) {
		return false
	}
	var value any
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if dec.Decode(&value) != nil {
		return false
	}
	b, err := json.Marshal(value)
	return err == nil && bytes.Equal(b, structured)
}

const unsupportedMedia = "unsupported media; content was not sent to the model"

type mediaPart struct {
	Type        string           `json:"type"`
	MIME        string           `json:"mimeType"`
	Delivery    string           `json:"delivery"`
	Annotations *sdk.Annotations `json:"annotations,omitempty"`
	Meta        sdk.Meta         `json:"_meta,omitempty"`
}

func projectImage(out *Result, total *int, mime string, raw []byte) (string, error) {
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		return unsupportedMedia, nil
	}
	encoded := base64.StdEncoding.EncodedLen(len(raw))
	if encoded > 5<<20 {
		return "", errors.New("MCP image exceeds 5 MiB encoded")
	}
	if len(out.Images) >= 8 || *total+encoded > 8<<20 {
		return "", errors.New("MCP result exceeds 8 images or 8 MiB of encoded images")
	}
	img, err := images.FromBytes("MCP image", raw)
	if err != nil {
		return "", err
	}
	if img.MIME != mime {
		return "", fmt.Errorf("MCP image declares %s but contains %s", mime, img.MIME)
	}
	*total += len(img.Data)
	out.Images = append(out.Images, conversation.Image{MIME: img.MIME, Data: img.Data})
	return "image content", nil
}
