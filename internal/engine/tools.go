package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"deltafx/internal/conversation"
	"deltafx/internal/skills"
	"deltafx/internal/terminal"
	"deltafx/internal/winproc"
)

func tool(name, desc string, props map[string]string, required ...string) conversation.Tool {
	if required == nil {
		required = []string{}
	}
	properties := map[string]any{}
	for k, v := range props {
		properties[k] = map[string]string{"type": v}
	}
	schema, _ := json.Marshal(map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false})
	return conversation.Tool{Name: name, Description: desc, InputSchema: schema}
}
func builtins() []conversation.Tool {
	return []conversation.Tool{
		questionTool(),
		tool("dfx_help", "Show this chat's capabilities or read an offline dfx help topic. Pass topics for the index.", map[string]string{"topic": "string"}),
		tool("show_document", "Request a user-visible preview of a workspace Markdown (.md) file. Optionally pass a heading anchor. Use read_file to read content into the conversation instead.", map[string]string{"path": "string", "anchor": "string"}, "path"),
		tool("read_file", "Read a text file as numbered lines, or view an image file (PNG, JPEG, GIF, WebP). For part of a large file, pass start_line and line_count.", map[string]string{"path": "string", "start_line": "integer", "line_count": "integer", "offset": "integer"}, "path"),
		tool("glob_files", "Find files whose paths match a glob pattern. mode=count returns only the number of matches.", map[string]string{"pattern": "string", "path": "string", "mode": "string"}, "pattern"),
		tool("grep_files", "Search file contents for literal text. mode is matches (default), files_with_matches, or count. head_limit sets the page size (up to 100). offset skips matching lines or files. Use the returned offset for the next page.", map[string]string{"pattern": "string", "path": "string", "include": "string", "mode": "string", "case_insensitive": "boolean", "context_lines": "integer", "head_limit": "integer", "offset": "integer"}, "pattern"),
		tool("write_file", "Create a file, or overwrite one, with the complete content given. One reply has a limited number of output tokens: write a large file in parts, the first with write_file and the rest with edit_file in later replies.", map[string]string{"path": "string", "content": "string"}, "path", "content"),
		tool("edit_file", "Replace old_string with new_string in an existing file. old_string must match the file exactly, including whitespace, and appear exactly once. One reply has a limited number of output tokens: make at most a few edits in each reply, and split a large change across several replies.", map[string]string{"path": "string", "old_string": "string", "new_string": "string"}, "path", "old_string", "new_string"),
		shellTool(), toolboxTool(), monitorTool(), webFetchTool(), webSearchTool(),
		tool("skill_search", "Search available skills by name and description.", map[string]string{"query": "string"}),
		tool("skill", "Read a discovered skill or its text resource. Use next_offset for more.", map[string]string{"name": "string", "location": "string", "resource": "string", "offset": "integer"}, "name"),
	}
}

type toolArgs struct {
	Path, Pattern, Query, Text, Old, New, Command, Name, Location, Resource string
	Offset                                                                  *int
	Content                                                                 *string
	OldString                                                               *string `json:"old_string"`
	NewString                                                               *string `json:"new_string"`
	StartLine                                                               *int    `json:"start_line"`
	LineCount                                                               *int    `json:"line_count"`
	Mode, Include, Action, Cwd                                              string
	TimeoutMS                                                               *int `json:"timeout_ms"`
	CaseInsensitive                                                         bool `json:"case_insensitive"`
	ContextLines                                                            int  `json:"context_lines"`
	HeadLimit                                                               *int `json:"head_limit"`
}

func offsetValue(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

func needsReview(name string) bool {
	switch name {
	case "dfx_help", "read_tool_result", "toolbox", "ask_user_question", "show_document", "read_file", "glob_files", "list_files", "grep_files", "skill", "skill_search", "subagent":
		return false
	}
	return true
}
func actionLabel(call conversation.Call) string {
	var a toolArgs
	_ = json.Unmarshal(call.Arguments, &a)
	label := map[string]string{"ask_user_question": "Ask user", "read_file": "Read", "show_document": "Show document", "glob_files": "Match", "list_files": "List", "grep_files": "Search", "write_file": "Write", "edit_file": "Edit", "shell": "Run", "run_command": "Run", "skill": "Read skill", "skill_search": "Find skill"}[call.Name]
	if label == "" {
		return call.Name
	}
	for _, s := range []string{a.Command, a.Pattern, a.Query, a.Path, a.Name} {
		if s != "" {
			return label + " · " + strings.Join(strings.Fields(s), " ")
		}
	}
	return label
}
func execute(ctx context.Context, workspace string, call conversation.Call, registered map[string]bool) (string, error) {
	if !registered[call.Name] {
		return "", errors.New("unknown tool")
	}
	var a toolArgs
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
		return "", err
	}
	switch call.Name {
	case "skill", "skill_search":
		catalog, err := skills.ForWorkspace(workspace)
		if err != nil {
			return "", err
		}
		var v any
		if call.Name == "skill" {
			v, err = catalog.Read(a.Name, a.Location, a.Resource, offsetValue(a.Offset))
		} else {
			v, err = catalog.Search(a.Query, 20)
		}
		if err != nil {
			return "", err
		}
		b, err := json.Marshal(v)
		return string(b), err
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if call.Name == "shell" || call.Name == "run_command" {
		if a.Action != "" && a.Action != "run" {
			return "", errors.New("only shell action run is supported")
		}
		if a.Cwd != "" {
			if !filepath.IsLocal(a.Cwd) || strings.Contains(a.Cwd, ":") {
				return "", errors.New("cwd must be workspace-relative")
			}
			dir, err := root.OpenRoot(a.Cwd)
			if err != nil {
				return "", err
			}
			defer dir.Close()
			workspace = dir.Name()
		}
		if a.TimeoutMS != nil {
			if *a.TimeoutMS <= 0 {
				return "", errors.New("timeout_ms must be positive")
			}
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, time.Duration(min(*a.TimeoutMS, 120000))*time.Millisecond)
			defer cancel()
		}
		return shell(ctx, workspace, a.Command)
	}
	switch call.Name {
	case "list_files", "glob_files", "grep_files":
		return searchFiles(ctx, root, call.Name, a)
	case "write_file", "edit_file":
		return applyWrite(ctx, workspace, call, nil)
	case "read_file":
		if !filepath.IsLocal(a.Path) || strings.Contains(a.Path, ":") {
			return "", errors.New("use a workspace-relative file path")
		}
	default:
		return "", errors.New("unknown tool")
	}
	p := filepath.Clean(a.Path)
	if a.Offset != nil && *a.Offset < 0 {
		return "", errors.New("offset must be nonnegative")
	}
	f, err := root.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if a.Offset == nil || a.StartLine != nil || a.LineCount != nil {
		if a.Offset != nil {
			return "", errors.New("choose line range or byte offset")
		}
		return readNumberedLines(ctx, f, a.StartLine, a.LineCount)
	}
	if _, err = f.Seek(int64(*a.Offset), io.SeekStart); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(f, 32<<10+1))
	if err != nil {
		return "", err
	}
	more := len(data) > 32<<10
	if more {
		data = data[:32<<10]
		start := len(data) - 1
		for start > 0 && !utf8.RuneStart(data[start]) && len(data)-start < utf8.UTFMax {
			start--
		}
		if !utf8.FullRune(data[start:]) {
			data = data[:start]
		}
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", errors.New("file or offset is not UTF-8 text")
	}
	if more {
		return fmt.Sprintf("%s\n[more at byte offset %d]", data, *a.Offset+len(data)), nil
	}
	return string(data), nil
}
func clampText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

type boundedOutput struct{ b bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	n := len(p)
	if left := (32 << 10) - b.b.Len(); left > 0 {
		b.b.Write(p[:min(n, left)])
	}
	return n, nil
}
func shell(ctx context.Context, workspace, command string) (string, error) {
	if strings.TrimSpace(command) == "" {
		return "", errors.New("empty command")
	}
	exe := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.Command(exe, terminal.PipedPowerShellArgs(command, false)...)
	cmd.Dir = workspace
	var output boundedOutput
	cmd.Stdout = &output
	cmd.Stderr = &output
	release, err := winproc.StartTree(cmd)
	if err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timeout, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	select {
	case err = <-done:
		release()
	case <-timeout.Done():
		release()
		<-done
		err = timeout.Err()
	}
	if err != nil {
		return output.b.String(), err
	}
	return output.b.String(), nil
}
