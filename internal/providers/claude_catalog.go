package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"
)

type claudeModel struct {
	ContextWindow                                  int
	Value, ResolvedModel, DisplayName, Description string
	SupportedEffortLevels                          []string
}
type appliedSettings struct{ Model, Effort string }

func selectClaude(models []claudeModel, selected string, applied appliedSettings) (Selection, error) {
	s := Selection{Model: applied.Model, Effort: applied.Effort}
	for _, m := range models {
		if m.Value == "" {
			continue
		}
		c := ModelChoice{Value: m.Value, ID: m.ResolvedModel, Name: m.DisplayName, Description: m.Description, Efforts: m.SupportedEffortLevels}
		if c.Name == "" {
			c.Name = c.Value
		}
		if m.Value == "default" {
			c.Name = "CLI default"
			c.Description = "Follow the active Claude Code settings"
			if selected == "" && applied.Model != "" {
				c.ID = applied.Model
			} else {
				c.ID = ""
			}
		}
		s.Models = append(s.Models, c)
		// Prefer a matching CLI choice, then the actual ID from get_settings.
		if m.Value == selected || (selected == "" && s.Efforts == nil && (m.ResolvedModel == applied.Model || (applied.Model == "" && m.Value == "default"))) {
			s.ContextWindow = m.ContextWindow
			s.Efforts = m.SupportedEffortLevels
			if s.Model == "" && selected != "" {
				s.Model = m.ResolvedModel
			}
		}
	}
	if len(s.Models) == 0 {
		return s, errors.New("Claude Code returned an empty model list")
	}
	return s, nil
}

func claudeEnvironment(cmd *exec.Cmd) []string {
	return append(cmd.Environ(), "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1", "CLAUDE_CODE_ENABLE_TELEMETRY=0", "CLAUDE_CODE_DISABLE_FILE_MENTIONS=1")
}

// The SDK control channel serves catalog and effective settings locally without
// sending a user message. The recommended catalog default can differ from the
// model actually selected in the user's Claude Code settings.
func claudeSelection(parent context.Context, model string) (Selection, error) {
	var empty Selection
	if err := checkClaudeConnection(); err != nil {
		return empty, err
	}
	cli, err := executable("claude")
	if err != nil {
		return empty, err
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "dfx-models-")
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(dir)
	args := []string{"-p", "--safe-mode", "--no-session-persistence", "--strict-mcp-config", "--disallowedTools", "mcp__*", "--tools", "", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}
	if model != "" {
		args = append(args, "--model", model)
	}
	cmd := exec.Command(cli, args...)
	cmd.Dir = dir
	cmd.Env = claudeEnvironment(cmd)
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return empty, err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return empty, err
	}
	defer out.Close()
	stop, err := startChild(ctx, cmd)
	if err != nil {
		return empty, err
	}
	defer func() { in.Close(); stop(); cmd.Wait() }()
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 16<<10), maxEventSize)
	call := func(method string) ([]byte, error) {
		if err := json.NewEncoder(in).Encode(object{"type": "control_request", "request_id": method, "request": object{"subtype": method}}); err != nil {
			return nil, err
		}
		for scan.Scan() {
			var ev struct {
				Type     string
				Response struct {
					RequestID string `json:"request_id"`
					Subtype   string
					Response  json.RawMessage
				}
			}
			if json.Unmarshal(scan.Bytes(), &ev) != nil || ev.Type != "control_response" || ev.Response.RequestID != method {
				continue
			}
			if ev.Response.Subtype != "success" {
				return nil, errors.New("Claude Code does not support " + method)
			}
			return ev.Response.Response, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := scan.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("Claude Code closed the settings connection")
	}
	b, err := call("initialize")
	if err != nil {
		return empty, err
	}
	var list struct{ Models []claudeModel }
	if err = json.Unmarshal(b, &list); err != nil {
		return empty, err
	}
	var settings struct{ Applied appliedSettings }
	// Older CLIs can supply model choices but no applied-settings report.
	if b, err = call("get_settings"); err == nil {
		if err = json.Unmarshal(b, &settings); err != nil {
			return empty, err
		}
	} else if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	return selectClaude(list.Models, model, settings.Applied)
}
