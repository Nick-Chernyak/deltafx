package ui

import (
	"net/url"
	"os"
	"regexp"
	"strings"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var inlineParser = parser.NewParser(
	parser.WithBlockParsers(util.Prioritized(parser.NewParagraphParser(), 1000)),
	parser.WithInlineParsers(parser.DefaultInlineParsers()...),
	parser.WithInlineParsers(util.Prioritized(extension.NewLinkifyParser(), 999)),
)

var terminalLinks = supportsLinks(term.IsTerminal(os.Stdout.Fd()), os.Getenv("TERM"), os.Getenv("WT_SESSION"), os.Getenv("TERM_PROGRAM"))

// These are the style and link sequences emitted by our inline renderer.
var inlineBoundary = regexp.MustCompile(`\x1b\[[0-9;:]*m|\x1b\]8;;[^\a]*\a|\n`)

func supportsLinks(tty bool, termName, wtSession, program string) bool {
	if !tty || strings.EqualFold(termName, "dumb") {
		return false
	}
	return wtSession != "" || strings.EqualFold(program, "WezTerm") || strings.EqualFold(program, "vscode")
}

func renderInline(s string) string { return (*documentLinks)(nil).renderInline(s) }

func (links *documentLinks) renderInline(s string) string {
	return links.renderInlineText(s, false)
}

// Keep emphasis and code delimiters visible in a monochrome document preview.
func (links *documentLinks) renderInlineText(s string, delimiters bool) string {
	if !strings.ContainsAny(s, "[<\\`*_&") && !strings.Contains(s, "://") && !strings.Contains(s, "www.") {
		return links.plainPaths(s)
	}
	content := strings.Trim(s, " ")
	if content == "" {
		return s
	}
	source := []byte(content)
	doc := inlineParser.Parse(text.NewReader(source))
	i := strings.Index(s, content)
	return s[:i] + links.inlineChildren(doc, source, delimiters) + s[i+len(content):]
}

func (links *documentLinks) inlineChildren(parent ast.Node, source []byte, delimiters bool) string {
	var out strings.Builder
	for node := parent.FirstChild(); node != nil; node = node.NextSibling() {
		switch n := node.(type) {
		case *ast.Text:
			value := n.Value(source)
			if n.IsRaw() {
				out.Write(value)
			} else {
				out.WriteString(links.plainPaths(line(markdownValue(value))))
			}
		case *ast.CodeSpan:
			var code strings.Builder
			for child := n.FirstChild(); child != nil; child = child.NextSibling() {
				code.Write(child.(*ast.Text).Value(source))
			}
			literal := code.String()
			label := inlineCode.Render(literal)
			if delimiters {
				label = "`" + literal + "`"
			}
			if links != nil && strings.IndexFunc(literal, unicode.IsSpace) < 0 {
				if target, ok := parseDocumentTarget(literal, false); ok {
					label = links.mark(label, target)
				}
			}
			out.WriteString(label)
		case *ast.Emphasis:
			style := lipgloss.NewStyle().Italic(true)
			if n.Level == 2 {
				style = bold
			}
			label := links.inlineChildren(n, source, delimiters)
			if delimiters {
				mark := strings.Repeat("*", n.Level)
				label = mark + label + mark
			}
			out.WriteString(style.Render(label))
		case *ast.Link:
			out.WriteString(links.link((*documentLinks)(nil).inlineChildren(n, source, delimiters), markdownValue(n.Destination)))
		case *ast.AutoLink:
			out.WriteString(renderLink(string(n.Label(source)), string(n.URL(source))))
		case *ast.Image:
			// A referenced image is a link to its source in a text terminal.
			out.WriteString(links.link((*documentLinks)(nil).inlineChildren(n, source, delimiters), markdownValue(n.Destination)))
		case *ast.RawHTML:
			out.Write(n.Segments.Value(source))
		default:
			out.WriteString(links.inlineChildren(node, source, delimiters))
		}
	}
	return out.String()
}

func markdownValue(b []byte) string {
	return string(util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(b))))
}

func renderLink(label, target string) string {
	// Markdown entity decoding can introduce control characters after the
	// transcript was sanitized. Only emit validated web URLs as terminal data.
	u, err := url.Parse(target)
	safe := err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" &&
		u.User == nil && !strings.Contains(target, "\\") && strings.IndexFunc(target, unicode.IsControl) < 0
	target = line(target)
	if label == "" {
		label = target
	}
	if terminalLinks && safe {
		return ansi.SetHyperlink(u.String()) + label + ansi.ResetHyperlink()
	}
	if target == "" || ansi.Strip(label) == target {
		return label
	}
	return label + " (" + target + ")"
}

// The sidebar and indentation are inserted between physical rows. Close any
// active styles before the break and restore them inside the next text row.
func wrapInline(s string, width int) string {
	rows := ansi.Wrap(s, width, "")
	if !strings.Contains(rows, "\x1b") || !strings.Contains(rows, "\n") {
		return rows
	}
	p := ansi.GetParser()
	defer ansi.PutParser(p)
	var style uv.Style
	var link string
	return inlineBoundary.ReplaceAllStringFunc(rows, func(seq string) string {
		switch {
		case seq == "\n":
			end, start := "", ""
			if !style.IsZero() {
				end, start = ansi.ResetStyle, style.String()
			}
			if link != "" {
				end += ansi.ResetHyperlink()
				start = link + start
			}
			return end + "\n" + start
		case ansi.HasCsiPrefix(seq):
			ansi.DecodeSequence(seq, 0, p)
			uv.ReadStyle(p.Params(), &style)
		case seq == ansi.ResetHyperlink():
			link = ""
		default:
			link = seq
		}
		return seq
	})
}
