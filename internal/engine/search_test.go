package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFXFileAndSearchContracts(t *testing.T) {
	dir := t.TempDir()
	run := func(name string, args map[string]any) string {
		t.Helper()
		out, err := callBuiltin(t, dir, name, args)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return out
	}
	for _, p := range []string{"docs/topic.md", "docs/deep/guide.md", "docs/ignore.txt", "outside.md"} {
		run("write_file", map[string]any{"path": p, "content": "ONE\r\nHello Iris\r\nsuffix\r\nHello again\r\n"})
	}
	run("edit_file", map[string]any{"path": "docs/topic.md", "old_string": "Hello Iris", "new_string": "Hello Moon"})
	check := func(result string, contains, excludes []string) {
		t.Helper()
		for _, s := range contains {
			if !strings.Contains(result, s) {
				t.Fatalf("missing %q: %s", s, result)
			}
		}
		for _, s := range excludes {
			if strings.Contains(result, s) {
				t.Fatalf("unexpected %q: %s", s, result)
			}
		}
	}
	check(run("glob_files", map[string]any{"pattern": "**/*.md", "path": "docs"}), []string{"docs/topic.md", "docs/deep/guide.md"}, []string{"outside", "ignore.txt"})
	check(run("glob_files", map[string]any{"pattern": "docs/*/*.md", "mode": "count"}), []string{"count 1 matches"}, nil)
	check(run("grep_files", map[string]any{"pattern": "HELLO", "path": "docs", "include": "*.md", "case_insensitive": true, "mode": "count"}), []string{"4 matching lines in 2 files"}, nil)
	check(run("grep_files", map[string]any{"pattern": "Hello", "path": "docs", "include": "*.md", "mode": "files_with_matches", "offset": 1}), []string{"docs/topic.md"}, []string{"deep", "Hello"})
	check(run("grep_files", map[string]any{"pattern": "Hello", "path": "docs/topic.md", "context_lines": 1, "head_limit": 1}), []string{"1: ONE", "2: Hello Moon", "3: suffix", "truncated"}, []string{"4: Hello again"})
	check(run("grep_files", map[string]any{"pattern": "Hello", "path": "docs", "include": "*.md", "head_limit": 2}), []string{"showing 1-2 of 4", "use offset 2"}, []string{"docs/topic.md"})
	check(run("grep_files", map[string]any{"pattern": "Hello", "path": "docs", "include": "*.md", "head_limit": 2, "offset": 2}), []string{"showing 3-4 of 4", "docs/topic.md"}, []string{"use offset", "docs/deep/guide.md"})
	check(run("grep_files", map[string]any{"pattern": "Hello", "path": "docs/topic.md", "offset": 2}), []string{"no results at offset 2 (2 total matches)"}, []string{"use offset"})
	check(run("grep_files", map[string]any{"pattern": "Hello", "path": "docs", "mode": "files_with_matches", "offset": 99}), []string{"offset 99 (3 total matching files)"}, nil)
	check(run("grep_files", map[string]any{"pattern": "absent", "offset": 9}), []string{"no matches"}, []string{"offset", "showing", "use offset"})
	check(run("read_file", map[string]any{"path": "docs/topic.md", "start_line": 2, "line_count": 2}), []string{"2: Hello Moon", "3: suffix"}, []string{"ONE", "Hello again"})
	run("edit_file", map[string]any{"path": "docs/topic.md", "old_string": "suffix", "new_string": ""})
	if !needsReview("shell") || needsReview("glob_files") {
		t.Fatal("FX aliases changed tool permission boundary")
	}
	for _, name := range []string{"glob_files", "grep_files"} {
		if _, err := callBuiltin(t, dir, name, map[string]any{"path": "../", "pattern": "*"}); err == nil {
			t.Fatalf("%s allowed external search path", name)
		}
	}
}

func TestGrepByteLimitStillYieldsNextOffset(t *testing.T) {
	dir := t.TempDir()
	var file strings.Builder
	for row := 0; row < 100; row++ {
		fmt.Fprintf(&file, "row-%03d hit\n", row)
		file.WriteString(strings.Repeat(strings.Repeat("x", 220)+"\n", 10))
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(file.String()), 0600); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"pattern": "hit", "context_lines": 5}
	first, err := callBuiltin(t, dir, "grep_files", args)
	if err != nil {
		t.Fatal(err)
	}
	_, tail, found := strings.Cut(first, "use offset ")
	var offset int
	if _, err := fmt.Sscanf(tail, "%d", &offset); !found || err != nil || offset < 1 || offset >= 100 {
		t.Fatal("expected a continuation before the row limit")
	}
	args["offset"] = offset
	next, err := callBuiltin(t, dir, "grep_files", args)
	if err != nil || !strings.Contains(next, fmt.Sprintf("row-%03d hit", offset)) || strings.Contains(next, fmt.Sprintf("row-%03d hit", offset-1)) {
		t.Fatalf("incorrect continuation after %d matches: %v", offset, err)
	}
}

func TestFXShellRunsInSelectedSubfolder(t *testing.T) {
	dir := t.TempDir()
	if _, err := callBuiltin(t, dir, "write_file", map[string]any{"path": "nested/marker.txt", "content": "marker"}); err != nil {
		t.Fatal(err)
	}
	out, err := callBuiltin(t, dir, "shell", map[string]any{"action": "run", "command": "Get-Content -LiteralPath marker.txt", "cwd": "nested", "timeout_ms": 10000})
	if err != nil || strings.TrimSpace(out) != "marker" {
		t.Fatalf("shell: %q, %v", out, err)
	}
	for _, args := range []map[string]any{{"action": "interact", "command": "Write-Output x"}, {"cwd": "..", "command": "Write-Output x"}, {"timeout_ms": -1, "command": "Write-Output x"}} {
		if _, err := callBuiltin(t, dir, "shell", args); err == nil {
			t.Fatalf("unexpected accepted parameters: %v", args)
		}
	}
}
