package engine

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// FX folds ASCII in a literal grep pattern. Unicode text stays byte-exact.
func lowerASCII(b []byte) {
	for i, ch := range b {
		if 'A' <= ch && ch <= 'Z' {
			b[i] = ch + ('a' - 'A')
		}
	}
}

// Keep only the display prefix, a match window across chunks, and context
// lines. Even a single line can be larger than the entire search page.
func streamGrep(ctx context.Context, reader *bufio.Reader, path string, a toolArgs, needle string, result *searchResult) (bool, error) {
	pattern := []byte(needle)
	var prefix, window, utfTail []byte
	var history []string
	radius := min(a.ContextLines, 5)
	matched, seenFile := false, false
	lastPrinted, printThrough := 0, 0
	for number := 1; ; {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		part, err := reader.ReadSlice('\n')
		if err == io.EOF && len(part) == 0 && len(prefix) == 0 && len(utfTail) == 0 {
			return true, nil
		}
		if err != nil && err != bufio.ErrBufferFull && err != io.EOF {
			return false, err
		}
		part = bytes.TrimSuffix(part, []byte{'\n'})
		if len(utfTail) != 0 {
			part = append(utfTail, part...)
			utfTail = nil
		}
		if err == bufio.ErrBufferFull && len(part) > 0 && part[len(part)-1] >= utf8.RuneSelf {
			i := len(part) - 1
			for i > 0 && !utf8.RuneStart(part[i]) && len(part)-i <= utf8.UTFMax {
				i--
			}
			if !utf8.FullRune(part[i:]) {
				utfTail = bytes.Clone(part[i:])
				part = part[:i]
			}
		}
		if !utf8.Valid(part) || bytes.IndexByte(part, 0) >= 0 {
			return false, nil
		}
		prefix = append(prefix, part[:min(len(part), 221-len(prefix))]...)
		if !matched {
			if a.CaseInsensitive {
				lowerASCII(part)
			}
			if len(window) > 0 {
				window = append(window, part...)
				part = window
			}
			matched = bytes.Contains(part, pattern)
			if err == bufio.ErrBufferFull && !matched {
				window = append(window[:0], part[max(0, len(part)-len(pattern)+1):]...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		show := false
		filesOnly := a.Mode == "files_with_matches"
		if matched && (!filesOnly || !seenFile) {
			if !seenFile {
				seenFile = true
				result.files++
			}
			show, _ = result.next() // grep keeps counting after a full page
		}
		if show && filesOnly {
			fmt.Fprintln(&result.out, path)
		}
		if !filesOnly && !result.count {
			if show {
				for i, line := range history {
					n := number - len(history) + i
					if n > lastPrinted {
						fmt.Fprintf(&result.out, "%s:%d: %s\n", path, n, line)
					}
				}
				printThrough = number + radius
			}
			if radius > 0 || number <= printThrough {
				line := clampText(strings.TrimSuffix(string(prefix), "\r"), 220)
				if number <= printThrough {
					fmt.Fprintf(&result.out, "%s:%d: %s\n", path, number, line)
					lastPrinted = number
				}
				if radius > 0 {
					if len(history) == radius {
						history = history[:copy(history, history[1:])]
					}
					history = append(history, line)
				}
			}
		}
		if err == io.EOF {
			return true, nil
		}
		prefix, window, matched = prefix[:0], window[:0], false
		number++
	}
}
