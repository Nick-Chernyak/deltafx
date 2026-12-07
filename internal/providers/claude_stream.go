package providers

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf16"
)

type claudeStreamEvent struct {
	Type         string
	Index        int
	ContentBlock struct{ Type, Name string } `json:"content_block"`
	Delta        struct {
		Type    string
		Partial string `json:"partial_json"`
	}
}

// Claude proposes tools using StructuredOutput. Its arguments can arrive
// one character at a time. Only the top-level "content" string is visible.
type claudePreview struct {
	depth                                      int
	keyNext, contentNext, quoted, key, content bool
	name, incomplete                           string
}

func (p *claudePreview) feed(fragment string) string {
	s := p.incomplete + fragment
	p.incomplete = ""
	var out strings.Builder
	for len(s) > 0 {
		if !p.quoted {
			switch s[0] {
			case '{', '[':
				p.depth++
				p.keyNext = p.depth == 1
				p.contentNext = false
			case '}', ']':
				p.depth--
			case ',':
				p.keyNext, p.contentNext = p.depth == 1, false
			case '"':
				p.quoted, p.key, p.content = true, p.keyNext && p.depth == 1, p.contentNext && p.depth == 1
				p.keyNext, p.contentNext, p.name = false, false, ""
			}
			s = s[1:]
			continue
		}
		if s[0] == '"' {
			p.contentNext = p.key && p.name == "content"
			p.quoted = false
			s = s[1:]
			continue
		}
		n := strings.IndexAny(s, "\\\"")
		if n < 0 {
			n = len(s)
		}
		t := s[:n]
		if n == 0 { // an escaped character, possibly split across events
			n = 2
			if len(s) >= 2 && s[1] == 'u' {
				n = 6
				if len(s) >= 6 {
					r, err := strconv.ParseUint(s[2:6], 16, 16)
					if err == nil && utf16.IsSurrogate(rune(r)) && r < 0xdc00 &&
						(len(s) == 6 || s[6] == '\\' && (len(s) == 7 || s[7] == 'u')) {
						n = 12
					}
				}
			}
			if len(s) < n {
				p.incomplete = s
				break
			}
			if p.key || p.content {
				if json.Unmarshal([]byte("\""+s[:n]+"\""), &t) != nil {
					t = ""
				}
			}
		}
		if p.content {
			out.WriteString(t)
		}
		if p.key && len(p.name) <= len("content") {
			p.name += t[:min(len(t), len("content")+1-len(p.name))]
		}
		s = s[n:]
	}
	return out.String()
}
