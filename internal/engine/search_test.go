package engine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGrepLargeTrackedIgnoredAndBinary(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git: %v: %s", err, out)
		}
	}
	git("init", "--quiet")
	for name, content := range map[string]string{
		".gitignore":               "ignored/\nnode_modules/\n",
		"large.txt":                strings.Repeat("x", 2<<20) + "\nunique-needle\n",
		"node_modules/tracked.txt": "unique-needle",
		"ignored/ignored.txt":      "unique-needle",
		"binary.txt":               "unique-needle\n" + strings.Repeat("a", 68<<10) + "\x00",
		"invalid.txt":              "unique-needle\n" + strings.Repeat("a", 70<<10) + "\xe2",
		"boundary.txt":             strings.Repeat("x", (64<<10)-2) + "🌱UNIQUE-NEEDLE",
	} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "-f", "--", "large.txt", "node_modules/tracked.txt")
	check := func(t *testing.T) {
		t.Helper()
		out, err := callBuiltin(t, dir, "grep_files", map[string]any{"pattern": "unique-needle", "mode": "files_with_matches"})
		if err != nil || out != "[grep] 2 matching files\nlarge.txt\nnode_modules/tracked.txt\n" {
			t.Fatalf("%s, %v", out, err)
		}
		out, err = callBuiltin(t, dir, "grep_files", map[string]any{"pattern": "x🌱unique-needle", "case_insensitive": true, "mode": "count"})
		if err != nil || out != "[grep] count 1 matching lines in 1 files" {
			t.Fatalf("%s, %v", out, err)
		}
	}
	t.Run("with Git", check)
	for _, v := range []string{"2", "3", "4"} {
		if v == "3" {
			// Git writes version 2 unless an entry actually needs extended flags.
			git("update-index", "--skip-worktree", "large.txt")
		}
		git("update-index", "--index-version", v)
		t.Run("without Git index v"+v, func(t *testing.T) {
			index, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
			if err != nil || len(index) < 12 || index[7] != v[0]-'0' {
				t.Fatalf("fixture did not create an index of version %s: %v", v, err)
			}
			t.Setenv("PATH", t.TempDir())
			check(t)
		})
	}
}

func TestGrepPlainDirectoryUsesNestedIgnoreRules(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "notes"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{".gitignore": "\ufeff*.log\r\n", "notes/.gitignore": "\ufeff!kept.log\n/hidden\n", "notes/kept.log": "find-me", "notes/lost.log": "find-me", "notes/hidden": "find-me"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, base := range []string{".", "notes"} {
		out, err := callBuiltin(t, dir, "grep_files", map[string]any{"path": base, "pattern": "find-me", "mode": "files_with_matches"})
		if err != nil || out != "[grep] 1 matching files\nnotes/kept.log\n" {
			t.Fatalf("%s, %v", out, err)
		}
	}
}

func TestGitlessSearchInLinkedSHA256Worktree(t *testing.T) {
	dir := t.TempDir()
	worktree := filepath.Join(t.TempDir(), "linked")
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("requires Git to build the worktree fixture")
	}
	git := func(cwd string, args ...string) {
		t.Helper()
		if out, err := exec.Command(gitPath, append([]string{"-C", cwd}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s (%v)", args, out, err)
		}
	}
	git(dir, "init", "--quiet", "--object-format=sha256")
	git(dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "--quiet", "-m", "fixture")
	git(dir, "worktree", "add", "--quiet", "--detach", worktree)
	if err := os.WriteFile(filepath.Join(worktree, ".gitignore"), []byte("*.log\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tracked.log", "ignored.log"} {
		if err := os.WriteFile(filepath.Join(worktree, name), []byte("marker"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git(worktree, "add", "-f", "tracked.log")
	t.Setenv("PATH", t.TempDir())
	out, err := callBuiltin(t, worktree, "grep_files", map[string]any{"pattern": "marker", "mode": "files_with_matches"})
	if err != nil || out != "[grep] 1 matching files\ntracked.log\n" {
		t.Fatal(out, err)
	}
}

func TestGrepTrailingNewlineEndsFileWithoutPhantomContext(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "one.txt"), []byte("match\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := callBuiltin(t, dir, "grep_files", map[string]any{"pattern": "match", "context_lines": 1})
	if err != nil || out != "[grep] 1 matches\none.txt:1: match\n" {
		t.Fatal(out, err)
	}
}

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
