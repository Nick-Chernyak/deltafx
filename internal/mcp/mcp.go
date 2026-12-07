// Package mcp manages DeltaFX's MCP configuration, connections and tools.
package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"
	"unicode"
)

type Server struct {
	Name, Source, Transport, Status string
	Target, Digest                  string
	ToolsLeftOut                    *Omissions `json:"tools_left_out"`
}

type Request struct {
	Args                         []string
	Interactive, Changes, Global bool
}

// Plan leaves validation, config locks, approvals, and OAuth to the manager. Only
// inspect the flags before the stdio delimiter; a server can have --help too.
func Plan(args []string) (Request, error) {
	if len(args) == 0 {
		args = []string{"list"}
	}
	p := Request{Args: slices.Clone(args)}
	flags := args[1:]
	sep := slices.Index(flags, "--")
	if sep >= 0 {
		flags = flags[:sep]
	}
	if slices.Contains(flags, "--help") || slices.Contains(flags, "-h") {
		return p, nil
	}
	project := slices.Contains(flags, "--project")
	switch args[0] {
	case "list", "show", "--help", "-h":
	case "add":
		p.Changes = true
		p.Global = !project
	case "remove", "logout", "login":
		p.Changes = true
		p.Global = !project // Without a scope the name may resolve in the profile.
		p.Interactive = args[0] == "login"
	case "approve", "reject":
		p.Changes = true
	case "call":
		return Request{}, errors.New("ask the agent to use this MCP tool so you can review its arguments before it runs")
	default:
		return Request{}, errors.New("MCP commands: list, add, show, remove, approve, reject, login, logout")
	}
	return p, nil
}

// Split separates arguments without invoking a shell or interpreting paths,
// variables or redirection. Quotes group words; doubled quotes embed a quote.
func Split(text string) ([]string, error) {
	runes := []rune(text)
	var words []string
	var word strings.Builder
	var quote rune
	started := false
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		if c == 0 {
			return nil, errors.New("unexpected NUL in MCP command")
		}
		if quote != 0 {
			if c == quote {
				if i+1 < len(runes) && runes[i+1] == quote {
					word.WriteRune(c)
					i++
				} else {
					quote = 0
				}
			} else {
				word.WriteRune(c)
			}
		} else if c == '"' || c == '\'' {
			quote = c
			started = true
		} else if unicode.IsSpace(c) {
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
		} else {
			started = true
			word.WriteRune(c)
		}
	}
	if quote != 0 {
		return nil, errors.New("close the quote in the MCP command")
	}
	if started {
		words = append(words, word.String())
	}
	return words, nil
}

func DecodeList(output string) ([]Server, error) {
	var data struct {
		Servers []Server `json:"servers"`
	}
	if err := json.Unmarshal([]byte(output), &data); err != nil {
		return nil, fmt.Errorf("read MCP server list: %w", err)
	}
	if data.Servers == nil {
		return nil, errors.New("MCP server list has no servers field")
	}
	return data.Servers, nil
}

const outputLimit = 128 << 10

type cappedOutput struct {
	buffer  bytes.Buffer
	clipped bool
}

func (b *cappedOutput) Write(p []byte) (int, error) {
	n := len(p)
	left := outputLimit - b.buffer.Len()
	if n > left {
		b.clipped = true
		p = p[:left]
	}
	_, _ = b.buffer.Write(p)
	return n, nil
}

// Capture keeps diagnostics separate so successful JSON survives warnings on stderr.
func Capture(cmd *exec.Cmd) (output, diagnostics string, err error) {
	// A management catalog can contain many individually valid schemas.
	// Only the diagnostic stream uses the same bound as the login helper.
	var out bytes.Buffer
	var stderr cappedOutput
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	if stderr.clipped && err == nil {
		err = errors.New("MCP diagnostics exceeded 128 KiB")
	}
	return strings.TrimSpace(out.String()), strings.TrimSpace(stderr.buffer.String()), err
}
