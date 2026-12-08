package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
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
	init, applied, err := claudeControlQuery(parent, "", model, "get_settings")
	// Older CLIs can supply model choices but no applied-settings report.
	if err != nil && (init == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return Selection{}, err
	}
	var list struct{ Models []claudeModel }
	if err := json.Unmarshal(init, &list); err != nil {
		return Selection{}, err
	}
	var settings struct{ Applied appliedSettings }
	if applied != nil {
		if err := json.Unmarshal(applied, &settings); err != nil {
			return Selection{}, err
		}
	}
	return selectClaude(list.Models, model, settings.Applied)
}

// The probe sends only SDK control frames. It neither creates a persisted
// Claude session nor issues a prompt. The initialize reply also has the catalog.
func claudeControlQuery(parent context.Context, workspace, model, method string) (json.RawMessage, json.RawMessage, error) {
	if err := parent.Err(); err != nil {
		return nil, nil, err
	}
	if err := checkClaudeConnection(); err != nil {
		return nil, nil, err
	}
	cli, err := executable("claude")
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	if workspace == "" {
		workspace, err = os.MkdirTemp("", "dfx-claude-control-")
		if err != nil {
			return nil, nil, err
		}
		defer os.RemoveAll(workspace)
	}
	args := []string{"-p", "--safe-mode", "--no-session-persistence", "--strict-mcp-config", "--disallowedTools", "mcp__*", "--tools", "", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}
	if model != "" {
		args = append(args, "--model", model)
	}
	cmd := exec.Command(cli, args...)
	cmd.Dir = workspace
	cmd.Env = claudeEnvironment(cmd)
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	defer out.Close()
	stop, err := startChild(ctx, cmd)
	if err != nil {
		return nil, nil, err
	}
	defer func() { in.Close(); stop(); cmd.Wait() }()
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 16<<10), maxEventSize)
	call := func(method string) ([]byte, error) {
		request := object{"subtype": method}
		if method == "get_usage" {
			// Only account meters are needed; a behavior report scans local chats.
			request["skip_behaviors"] = true
		}
		if err := json.NewEncoder(in).Encode(object{"type": "control_request", "request_id": method, "request": request}); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		for scan.Scan() {
			var ev struct {
				Type     string
				Response struct {
					RequestID string `json:"request_id"`
					Subtype   string
					Error     string
					Response  json.RawMessage
				}
			}
			if json.Unmarshal(scan.Bytes(), &ev) != nil || ev.Type != "control_response" || ev.Response.RequestID != method {
				continue
			}
			if ev.Response.Subtype != "success" {
				if strings.HasPrefix(strings.ToLower(ev.Response.Error), "unsupported control request") {
					return nil, errors.New("update Claude Code for " + method + " support")
				}
				return nil, errors.New("Claude Code could not complete " + method)
			}
			return ev.Response.Response, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := scan.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("Claude Code closed the control connection")
	}
	init, err := call("initialize")
	if err != nil {
		return nil, nil, err
	}
	result, err := call(method)
	return init, result, err
}
