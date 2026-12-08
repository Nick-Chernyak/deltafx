package ui

import (
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

type documentTarget struct{ path, anchor string }
type documentSpan struct {
	start, end int // Half-open display cell offsets in the complete transcript row.
	target     documentTarget
}

// documentSpans reads the layout last populated by rows(width). Like the rows
// themselves the returned slice is immutable and safe to retain in a snapshot.
func (e *entry) documentSpans(row int) []documentSpan {
	if row < 0 || row >= len(e.cacheDocumentSpans) {
		return nil
	}
	return e.cacheDocumentSpans[row]
}

// Use ephemeral OSC 8 IDs as zero-width layout annotations: wrapInline already
// carries these across physical lines. extract removes them before display.
// Real web hyperlinks remain ordinary terminal hyperlinks, not document spans.
type documentLinks []documentTarget

const documentMarker = "deltafx-doc:"

func parseDocumentTarget(s string, encoded bool) (documentTarget, bool) {
	p, a, _ := strings.Cut(s, "#")
	if encoded {
		var err error
		if p, err = url.PathUnescape(p); err != nil {
			return documentTarget{}, false
		}
		if a, err = url.PathUnescape(a); err != nil {
			return documentTarget{}, false
		}
	}
	normalized := strings.ReplaceAll(p, `\`, "/")
	if !strings.EqualFold(filepath.Ext(p), ".md") || strings.HasPrefix(normalized, "//") || strings.ContainsAny(normalized, "?<>|\"") || strings.Contains(strings.TrimPrefix(normalized, filepath.VolumeName(p)), ":") || strings.IndexFunc(p+a, unicode.IsControl) >= 0 {
		return documentTarget{}, false
	}
	if !filepath.IsAbs(p) && !filepath.IsLocal(filepath.FromSlash(normalized)) {
		return documentTarget{}, false
	}
	return documentTarget{p, a}, true
}

func (links *documentLinks) mark(label string, target documentTarget) string {
	id := len(*links)
	*links = append(*links, target)
	return ansi.SetHyperlink(documentMarker+strconv.Itoa(id)) + iris.Underline(true).Render(label) + ansi.ResetHyperlink()
}

func (links *documentLinks) link(label, s string) string {
	if links != nil {
		if target, ok := parseDocumentTarget(s, true); ok {
			if label == "" {
				label = s
			}
			return links.mark(label, target)
		}
	}
	return renderLink(label, s)
}

// Consider whole prose tokens, not suffixes (e.g. the path in an HTTPS URL).
// Paths containing spaces or literal delimiters can use a Markdown destination.
var documentToken = regexp.MustCompile(`[^\s\p{Z}()\[\]{}<>,;"'“”‘’]+`)

func (links *documentLinks) plainPaths(s string) string {
	if links == nil || !strings.Contains(strings.ToLower(s), ".md") {
		return s
	}
	return documentToken.ReplaceAllStringFunc(s, func(token string) string {
		candidate := strings.TrimRight(token, ".!?:，。！：")
		if strings.HasPrefix(strings.ToLower(candidate), "www.") {
			return token
		}
		if target, ok := parseDocumentTarget(candidate, false); ok {
			return links.mark(candidate, target) + token[len(candidate):]
		}
		return token
	})
}

func (links documentLinks) extract(row string) (string, []documentSpan) {
	const osc = "\x1b]8;;"
	if !strings.Contains(row, osc+documentMarker) {
		return row, nil
	}
	var out strings.Builder
	var spans []documentSpan
	x, start, id := 0, 0, -1
	for {
		i := strings.Index(row, osc)
		if i < 0 {
			break
		}
		j := strings.IndexByte(row[i:], '\a')
		if j < 0 {
			break
		}
		j += i
		chunk := row[:i]
		out.WriteString(chunk)
		x += ansi.StringWidth(chunk)
		uri := row[i+len(osc) : j]
		if strings.HasPrefix(uri, documentMarker) {
			id, _ = strconv.Atoi(strings.TrimPrefix(uri, documentMarker))
			start = x
		} else if uri == "" && id >= 0 {
			if start < x && id < len(links) {
				spans = append(spans, documentSpan{start, x, links[id]})
			}
			id = -1
		} else {
			out.WriteString(row[i : j+1])
		}
		row = row[j+1:]
	}
	out.WriteString(row)
	return out.String(), spans
}
