package ui

import (
	"net/url"
	"os"
	"regexp"
	"strings"
	"unicode"

	"github.com/charmbracelet/lipgloss"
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

// Model-supplied escape sequences are stripped before inline rendering. Only
// our own SetHyperlink/ResetHyperlink controls can be present at this point.
var linkBoundary = regexp.MustCompile(`\x1b\]8;;[^\a]*\a|\n`)

func supportsLinks(tty bool, termName, wtSession, program string) bool {
	if !tty || strings.EqualFold(termName, "dumb") {
		return false
	}
	return wtSession != "" || strings.EqualFold(program, "WezTerm") || strings.EqualFold(program, "vscode")
}

func renderInline(s string) string {
	if !strings.ContainsAny(s, "[<\\`*_&") && !strings.Contains(s, "://") && !strings.Contains(s, "www.") {
		return s
	}
	content := strings.Trim(s, " ")
	if content == "" {
		return s
	}
	source := []byte(content)
	doc := inlineParser.Parse(text.NewReader(source))
	i := strings.Index(s, content)
	return s[:i] + inlineChildren(doc, source) + s[i+len(content):]
}

func inlineChildren(parent ast.Node, source []byte) string {
	var out strings.Builder
	for node := parent.FirstChild(); node != nil; node = node.NextSibling() {
		switch n := node.(type) {
		case *ast.Text:
			value := n.Value(source)
			if n.IsRaw() {
				out.Write(value)
			} else {
				out.WriteString(line(markdownValue(value)))
			}
		case *ast.CodeSpan:
			var code strings.Builder
			for child := n.FirstChild(); child != nil; child = child.NextSibling() {
				code.Write(child.(*ast.Text).Value(source))
			}
			out.WriteString(inlineCode.Render(code.String()))
		case *ast.Emphasis:
			style := lipgloss.NewStyle().Italic(true)
			if n.Level == 2 {
				style = bold
			}
			out.WriteString(style.Render(inlineChildren(n, source)))
		case *ast.Link:
			out.WriteString(renderLink(inlineChildren(n, source), markdownValue(n.Destination)))
		case *ast.AutoLink:
			out.WriteString(renderLink(string(n.Label(source)), string(n.URL(source))))
		case *ast.Image:
			// A referenced image is a link to its source in a text terminal.
			out.WriteString(renderLink(inlineChildren(n, source), markdownValue(n.Destination)))
		case *ast.RawHTML:
			out.Write(n.Segments.Value(source))
		default:
			out.WriteString(inlineChildren(node, source))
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

// Each line can be clipped, selected or redrawn on its own. Restore OSC 8
// state at physical row boundaries so links never cover gutters or other cells.
func wrapInline(s string, width int) string {
	rows := ansi.Wrap(s, width, "")
	if !strings.Contains(rows, "\x1b]8;") || !strings.Contains(rows, "\n") {
		return rows
	}
	open := ""
	return linkBoundary.ReplaceAllStringFunc(rows, func(boundary string) string {
		switch boundary {
		case "\n":
			if open != "" {
				return ansi.ResetHyperlink() + "\n" + open
			}
		case ansi.ResetHyperlink():
			open = ""
		default:
			open = boundary
		}
		return boundary
	})
}
