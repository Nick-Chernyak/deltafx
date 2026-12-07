package engine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func readNumberedLines(ctx context.Context, f io.Reader, first, length *int) (string, error) {
	start, count := 1, 200
	if first != nil {
		start = *first
	}
	if length != nil {
		count = min(*length, 2000)
	}
	if start < 1 || count < 1 {
		return "", errors.New("start_line and line_count must be positive")
	}
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 64<<10), 4<<20)
	var out strings.Builder
	for n := 1; s.Scan(); n++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if n < start {
			continue
		}
		if n-start >= count || out.Len() > 32<<10 {
			fmt.Fprintf(&out, "[more at start_line %d]", n)
			break
		}
		if !utf8.Valid(s.Bytes()) || bytes.IndexByte(s.Bytes(), 0) >= 0 {
			return "", errors.New("file is not UTF-8 text")
		}
		fmt.Fprintf(&out, "%d: %s\n", n, clampText(s.Text(), 4096))
	}
	return out.String(), s.Err()
}

// Match each path component separately so ** consumes zero or more directories.
// As in FX, a pattern with no slash compares against the basename at any depth.
type fileGlob []string

func compileFileGlob(pattern string) (fileGlob, error) {
	if len(pattern) > 4096 {
		return nil, errors.New("glob exceeds 4096 bytes")
	}
	if pattern == "" {
		return nil, nil
	}
	parts := strings.Split(filepath.ToSlash(pattern), "/")
	for _, s := range parts {
		if _, err := path.Match(s, ""); err != nil {
			return nil, err
		}
	}
	return fileGlob(parts), nil
}
func (g fileGlob) matches(name string) bool {
	if len(g) == 0 {
		return true
	}
	if len(g) == 1 {
		ok, _ := path.Match(g[0], path.Base(name))
		return ok
	}
	current := make([]bool, len(g)+1)
	current[0] = true
	for j, part := range g {
		current[j+1] = current[j] && part == "**"
	}
	for piece := range strings.SplitSeq(name, "/") {
		left := current[0]
		current[0] = false
		for j, part := range g {
			previous := current[j+1]
			if part == "**" {
				current[j+1] = previous || current[j]
			} else {
				match, _ := path.Match(part, piece)
				current[j+1] = left && match
			}
			left = previous
		}
	}
	return current[len(g)]
}

type searchResult struct {
	out                                        bytes.Buffer
	seen, shown, files, skipped, offset, limit int
	count, grep                                bool
}

// next reports whether the next result belongs to this page.
func (r *searchResult) next() (bool, error) {
	r.seen++
	if r.count || r.seen <= r.offset {
		return false, nil
	}
	if r.shown >= r.limit || r.out.Len() >= 32<<10 {
		if r.grep {
			// Keep counting past the page without buffering the remaining rows.
			return false, nil
		}
		r.out.WriteString("[results truncated]")
		return false, fs.SkipAll
	}
	r.shown++
	return true, nil
}

func (r *searchResult) grepPage(filesOnly bool) string {
	unit := "matches"
	if filesOnly {
		unit = "matching files"
	}
	if r.seen == 0 {
		return "[grep] no matches"
	}
	if r.shown == 0 {
		return fmt.Sprintf("[grep] no results at offset %d (%d total %s)", r.offset, r.seen, unit)
	}
	end := r.offset + r.shown
	header := fmt.Sprintf("[grep] %d %s", r.seen, unit)
	if r.shown < r.seen {
		header += fmt.Sprintf(" (showing %d-%d of %d)", r.offset+1, end, r.seen)
	}
	if end < r.seen {
		header += fmt.Sprintf(" [page truncated; use offset %d to continue]", end)
	}
	return header + "\n" + r.out.String()
}

func searchFiles(ctx context.Context, root *os.Root, name string, a toolArgs) (string, error) {
	isGrep := name == "grep_files"
	filter, needle := a.Pattern, ""
	if isGrep {
		filter, needle = a.Include, a.Pattern
		// Old journals used query for the literal and pattern for its path glob.
		if a.Query != "" {
			needle = a.Query
			if filter == "" {
				filter = a.Pattern
			}
		}
		if needle == "" {
			return "", errors.New("grep_files requires a nonempty pattern")
		}
		if a.CaseInsensitive {
			folded := []byte(needle)
			lowerASCII(folded)
			needle = string(folded)
		}
	} else if name == "glob_files" && filter == "" {
		return "", errors.New("glob_files requires a pattern")
	}
	if a.Mode != "" && a.Mode != "matches" && a.Mode != "count" && !(isGrep && a.Mode == "files_with_matches") {
		return "", errors.New("unsupported search mode")
	}
	if offsetValue(a.Offset) < 0 || a.ContextLines < 0 || a.HeadLimit != nil && *a.HeadLimit < 1 {
		return "", errors.New("invalid search paging values")
	}
	glob, err := compileFileGlob(filter)
	if err != nil {
		return "", err
	}
	base := a.Path
	if base == "" {
		base = "."
	}
	if !filepath.IsLocal(base) || strings.Contains(base, ":") {
		return "", errors.New("search path must be workspace-relative")
	}
	base = filepath.ToSlash(filepath.Clean(base))
	results := searchResult{grep: isGrep, count: a.Mode == "count", offset: offsetValue(a.Offset), limit: 100}
	if a.HeadLimit != nil {
		results.limit = min(*a.HeadLimit, 100)
	}
	var reader *bufio.Reader
	err = walkSearchPaths(ctx, root, base, func(p string, d fs.DirEntry, err error) error {
		if stop := ctx.Err(); stop != nil {
			return stop
		}
		if err != nil {
			if p == base {
				return err
			}
			results.skipped++
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel := strings.TrimPrefix(p, base+"/")
		if p == base {
			rel = path.Base(p)
		}
		if !glob.matches(rel) {
			return nil
		}
		if !isGrep {
			show, err := results.next()
			if show {
				fmt.Fprintln(&results.out, p)
			}
			return err
		}
		f, err := root.Open(p)
		if err != nil {
			results.skipped++
			return nil
		}
		defer f.Close()
		if reader == nil {
			reader = bufio.NewReaderSize(f, 64<<10)
		} else {
			reader.Reset(f)
		}
		seen, shown, files, size := results.seen, results.shown, results.files, results.out.Len()
		text, err := streamGrep(ctx, reader, p, a, needle, &results)
		if err != nil || !text {
			results.seen, results.shown, results.files = seen, shown, files
			results.out.Truncate(size)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				results.skipped++
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if results.count {
		if isGrep {
			fmt.Fprintf(&results.out, "[grep] count %d matching lines in %d files", results.seen, results.files)
		} else {
			fmt.Fprintf(&results.out, "[glob] count %d matches", results.seen)
		}
	}
	output := results.out.String()
	if isGrep && !results.count {
		output = results.grepPage(a.Mode == "files_with_matches")
	} else if output == "" {
		output = "(no matches)"
	}
	if results.skipped > 0 {
		output += fmt.Sprintf("\n[%d inaccessible paths omitted]", results.skipped)
	}
	return output, nil
}
