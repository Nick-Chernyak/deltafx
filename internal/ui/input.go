package ui

import (
	"errors"
	"path/filepath"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"deltafx/internal/images"
)

// Keep terminal control strings out of user-visible text, including tool output.
func plain(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(ansi.Strip(s), "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r == '\n' || !unicode.IsControl(r) {
			return r
		}
		return -1
	}, s)
}
func line(s string) string { return strings.ReplaceAll(plain(s), "\n", " ") }

type editor struct {
	text []rune
	pos  int
}

func (e *editor) insert(s string) {
	rs := []rune(s)
	e.text = append(e.text, make([]rune, len(rs))...)
	copy(e.text[e.pos+len(rs):], e.text[e.pos:len(e.text)-len(rs)])
	copy(e.text[e.pos:], rs)
	e.pos += len(rs)
}
func (e *editor) key(k tea.KeyMsg) {
	if k.Paste {
		text := strings.ReplaceAll(string(k.Runes), "\r\n", "\n")
		e.insert(plain(strings.ReplaceAll(text, "\r", "\n")))
		return
	}
	switch k.String() {
	case "alt+enter", "ctrl+j":
		e.insert("\n")
	case "backspace", "ctrl+h":
		if e.pos > 0 {
			e.text = append(e.text[:e.pos-1], e.text[e.pos:]...)
			e.pos--
		}
	case "delete":
		if e.pos < len(e.text) {
			e.text = append(e.text[:e.pos], e.text[e.pos+1:]...)
		}
	case "left":
		e.pos = max(0, e.pos-1)
	case "right":
		e.pos = min(len(e.text), e.pos+1)
	case "home", "ctrl+a":
		for e.pos > 0 && e.text[e.pos-1] != '\n' {
			e.pos--
		}
	case "end", "ctrl+e":
		for e.pos < len(e.text) && e.text[e.pos] != '\n' {
			e.pos++
		}
	case "up", "down":
		start := e.pos
		for start > 0 && e.text[start-1] != '\n' {
			start--
		}
		col := e.pos - start
		if k.Type == tea.KeyUp && start > 0 {
			prev := start - 1
			for prev > 0 && e.text[prev-1] != '\n' {
				prev--
			}
			e.pos = min(start-1, prev+col)
		} else if k.Type == tea.KeyDown {
			next := e.pos
			for next < len(e.text) && e.text[next] != '\n' {
				next++
			}
			if next == len(e.text) {
				return
			}
			e.pos = next + 1
			for col > 0 && e.pos < len(e.text) && e.text[e.pos] != '\n' {
				e.pos++
				col--
			}
		}
	case "ctrl+w", "alt+backspace":
		i := e.pos
		for i > 0 && unicode.IsSpace(e.text[i-1]) {
			i--
		}
		for i > 0 && !unicode.IsSpace(e.text[i-1]) {
			i--
		}
		e.text = append(e.text[:i], e.text[e.pos:]...)
		e.pos = i
	case " ":
		e.insert(" ")
	default:
		// Native Windows reports AltGr-produced printable characters as Alt.
		if k.Type == tea.KeyRunes {
			e.insert(plain(string(k.Runes)))
		}
	}
}

func pasteClipboard(id string) tea.Cmd {
	return func() tea.Msg {
		pics, err := images.Clipboard()
		if errors.Is(err, images.ErrNoImage) {
			s, err := images.ClipboardText()
			if err == nil {
				if files := droppedPaths(s); len(files) > 0 {
					pics, err := images.ReadFiles(files)
					return pasted{id: id, pics: pics, err: err}
				}
			}
			return pasted{id: id, text: s, err: err}
		}
		return pasted{id: id, pics: pics, err: err}
	}
}

// A single path may contain spaces. Explorer also emits groups of quoted paths.
func splitPaths(raw string) []string {
	var paths []string
	for _, s := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		s = strings.TrimSpace(s)
		for s != "" {
			if s[0] == '"' || s[0] == '\'' {
				if i := strings.IndexByte(s[1:], s[0]); i >= 0 {
					paths = append(paths, s[1:1+i])
					s = strings.TrimSpace(s[2+i:])
					continue
				}
			}
			paths = append(paths, s)
			break
		}
	}
	return paths
}

func droppedPaths(s string) []string {
	paths := splitPaths(s)
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			return nil
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		default:
			return nil
		}
	}
	return paths
}

func loadPaths(id, dir string, paths []string) tea.Cmd {
	return func() tea.Msg {
		for i, p := range paths {
			if !filepath.IsAbs(p) {
				paths[i] = filepath.Join(dir, p)
			}
		}
		pics, err := images.ReadFiles(paths)
		return pasted{id: id, pics: pics, err: err}
	}
}
