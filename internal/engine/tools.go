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
	"deltafx/internal/mcp"
	"deltafx/internal/skills"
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
		tool("read_file", "Read UTF-8 text. Supply start_line (1-based) and/or line_count for numbered lines, or offset for a byte continuation.", map[string]string{"path": "string", "start_line": "integer", "line_count": "integer", "offset": "integer"}, "path"),
		tool("glob_files", "Find files by glob, e.g. **/*.py or docs/*.md, under an optional directory. Set mode to matches or count.", map[string]string{"pattern": "string", "path": "string", "mode": "string"}, "pattern"),
		tool("grep_files", "Find literal text in a file or directory, optionally filtered by include glob. Modes: matches, files_with_matches, count. Offset skips matches; head_limit caps displayed results.", map[string]string{"pattern": "string", "path": "string", "include": "string", "mode": "string", "case_insensitive": "boolean", "context_lines": "integer", "head_limit": "integer", "offset": "integer"}, "pattern"),
		tool("write_file", "Create or overwrite a workspace file with its complete UTF-8 content after approval.", map[string]string{"path": "string", "content": "string"}, "path", "content"),
		tool("edit_file", "Replace one unique exact occurrence of old_string with new_string in a workspace file after approval.", map[string]string{"path": "string", "old_string": "string", "new_string": "string"}, "path", "old_string", "new_string"),
		tool("shell", "Run a non-interactive Windows PowerShell command after approval. Action run waits for completion. cwd is workspace-relative. timeout_ms can shorten the two-minute limit.", map[string]string{"action": "string", "command": "string", "cwd": "string", "timeout_ms": "integer"}, "command"),
		tool("skill_search", "Search available skills by name and description.", map[string]string{"query": "string"}),
		tool("skill", "Read a discovered skill or its text resource. Use next_offset for more.", map[string]string{"name": "string", "location": "string", "resource": "string", "offset": "integer"}, "name"),
	}
}

type toolArgs struct {
	Path, Pattern, Query, Text, Old, New, Command, Name, Location, Resource string
	Offset                                                                  int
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

func needsReview(name string) bool {
	switch name {
	case "read_file", "glob_files", "list_files", "grep_files", "skill", "skill_search":
		return false
	}
	return true
}
func actionLabel(call conversation.Call) string {
	var a toolArgs
	_ = json.Unmarshal(call.Arguments, &a)
	label := map[string]string{"read_file": "Read", "glob_files": "Match", "list_files": "List", "grep_files": "Search", "write_file": "Write", "edit_file": "Edit", "shell": "Run", "run_command": "Run", "skill": "Read skill", "skill_search": "Find skill"}[call.Name]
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
	if strings.HasPrefix(call.Name, "mcp_") {
		return mcp.Call(ctx, workspace, call.Name, call.Arguments)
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
			v, err = catalog.Read(a.Name, a.Location, a.Resource, a.Offset)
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
	case "read_file", "write_file", "edit_file":
		if !filepath.IsLocal(a.Path) || strings.Contains(a.Path, ":") {
			return "", errors.New("use a workspace-relative file path")
		}
	default:
		return "", errors.New("unknown tool")
	}
	p := filepath.Clean(a.Path)
	if call.Name == "read_file" {
		if a.Offset < 0 {
			return "", errors.New("offset must be nonnegative")
		}
		f, err := root.Open(p)
		if err != nil {
			return "", err
		}
		defer f.Close()
		if a.StartLine != nil || a.LineCount != nil {
			if a.Offset != 0 {
				return "", errors.New("choose line range or byte offset")
			}
			return readNumberedLines(ctx, f, a.StartLine, a.LineCount)
		}
		if _, err = f.Seek(int64(a.Offset), io.SeekStart); err != nil {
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
			return fmt.Sprintf("%s\n[more at byte offset %d]", data, a.Offset+len(data)), nil
		}
		return string(data), nil
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(call.Arguments, &fields)
	content := a.Text
	if call.Name == "write_file" {
		if a.Content != nil {
			content = *a.Content
		} else if fields["text"] == nil || string(fields["text"]) == "null" {
			return "", errors.New("missing content")
		}
	} else {
		if a.OldString != nil {
			a.Old = *a.OldString
		}
		if a.NewString != nil {
			a.New = *a.NewString
		}
		if a.Old == "" || (a.NewString == nil && (fields["new"] == nil || string(fields["new"]) == "null")) {
			return "", errors.New("provide a nonempty old fragment and a replacement")
		}
		f, err := root.Open(p)
		if err != nil {
			return "", err
		}
		b, err := io.ReadAll(io.LimitReader(f, 4<<20+1))
		f.Close()
		if err != nil {
			return "", err
		}
		if len(b) > 4<<20 || !utf8.Valid(b) || bytes.Count(b, []byte(a.Old)) != 1 {
			return "", errors.New("expected one unique match in a UTF-8 file up to 4 MiB")
		}
		content = strings.Replace(string(b), a.Old, a.New, 1)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := root.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return "", err
	}
	tmp := filepath.Join(filepath.Dir(p), ".dfx-"+makeID()+".tmp")
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer root.Remove(tmp)
	_, err = io.WriteString(f, content)
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err != nil {
		return "", err
	}
	if ce != nil {
		return "", ce
	}
	if err = root.Rename(tmp, p); err != nil {
		return "", err
	}
	return fmt.Sprintf("Saved %s (%d bytes)", p, len(content)), nil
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
	cmd := exec.Command(exe, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", command)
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
