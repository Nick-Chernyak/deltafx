package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"deltafx/internal/conversation"
	"deltafx/internal/terminal"
)

func shellTool() conversation.Tool {
	return tool("shell", "Run native Windows PowerShell. run accepts command, optional cwd, tty and timeout_ms. A command still running after yield_time_ms returns a chat-local session_id. Use interact to read new output or send chars to a tty, and stop to terminate the process tree. An empty tty command opens an interactive shell.", map[string]string{"action": "string", "command": "string", "cwd": "string", "session_id": "string", "chars": "string", "tty": "boolean", "profile": "string", "yield_time_ms": "integer", "timeout_ms": "integer"}, "action")
}

type shellRequest struct {
	Action, Command, Cwd, Profile, Chars string
	SessionID                            string `json:"session_id"`
	TTY                                  bool   `json:"tty"`
	Yield                                *int   `json:"yield_time_ms"`
	Timeout                              *int   `json:"timeout_ms"`
}

func (c *Client) runShell(ctx context.Context, args json.RawMessage, queue *SteeringQueue) (string, error) {
	var r shellRequest
	if err := json.Unmarshal(args, &r); err != nil {
		return "", err
	}
	return c.shellRequest(ctx, r, queue)
}
func (c *Client) shellRequest(ctx context.Context, r shellRequest, queue *SteeringQueue) (string, error) {
	if r.Action == "" {
		r.Action = "run"
	}
	if (c.workerAccess() == "read-only" || !c.allowsWorkerTool("shell")) && r.Action != "stop" {
		return "", errors.New("shell is disabled in read-only mode")
	}
	delay := 30000
	if r.Action == "interact" {
		delay = 5000
	}
	if r.Yield != nil {
		delay = *r.Yield
	}
	if delay < 0 || delay > 300000 {
		return "", errors.New("yield_time_ms must be from 0 to 300000")
	}
	yield := time.Duration(delay) * time.Millisecond
	var earlyYield <-chan struct{}
	if queue != nil && yield > 0 && (r.Action == "run" || r.Action == "interact") {
		wait, endWait := queue.interruptible(ctx)
		defer endWait()
		earlyYield = wait.Done()
	}
	var res terminal.Result
	var err error
	switch r.Action {
	case "run":
		dir := c.j.Workspace
		if r.Cwd != "" {
			path, outside, err := canonicalToolPath(dir, r.Cwd)
			if err != nil {
				return "", err
			}
			if outside && !c.ownsLocalFiles() {
				return "", errors.New("worker shell cwd must stay in its workspace")
			}
			sub, err := openChangeDir(dir, path, false)
			if err != nil {
				return "", err
			}
			defer sub.Close()
			info, err := sub.Stat()
			if err != nil {
				return "", err
			}
			if !info.IsDir() {
				return "", errors.New("shell cwd must be a directory")
			}
			p, err := handlePath(sub)
			if err != nil {
				return "", err
			}
			dir = volumePath(p)
		}
		if r.Profile != "" && r.Profile != "clean" && r.Profile != "user" {
			return "", errors.New("profile must be clean or user")
		}
		var timeout time.Duration
		if r.Timeout != nil {
			if *r.Timeout < 1 || *r.Timeout > 86400000 {
				return "", errors.New("timeout_ms must be from 1 to 86400000")
			}
			timeout = time.Duration(*r.Timeout) * time.Millisecond
		}
		res, err = c.terminals.Run(ctx, dir, r.Command, r.TTY, r.Profile == "user", yield, timeout, earlyYield)
	case "interact":
		res, err = c.terminals.Interact(ctx, r.SessionID, r.Chars, yield, earlyYield)
	case "stop":
		res, err = c.terminals.Stop(ctx, r.SessionID)
	default:
		return "", errors.New("choose shell action run, interact or stop")
	}
	if err != nil {
		return "", err
	}
	state := "running"
	if res.Done {
		state = "finished"
		if res.Err != nil && r.Action != "stop" {
			state = res.Err.Error()
		}
	}
	out := fmt.Sprintf("%s · %s", res.ID, state)
	if res.Yielded {
		if r.Action == "run" {
			queue.detachedShells = append(queue.detachedShells, res.ID)
		}
		out += "\nA user update arrived. The command is still running. Use interact with this session ID to read its output, or stop to end it."
	}
	if res.Output != "" {
		out += "\n" + res.Output
	}
	if r.Action == "stop" && res.Done {
		return out, nil
	}
	return out, res.Err
}

func (c *Client) Shell(ctx context.Context, arg string) (string, error) {
	ctx, finish, err := c.beginOperation(ctx)
	if err != nil {
		return "", err
	}
	defer finish()
	const usage = "/shell start · open an interactive PowerShell\n/shell send ID command · enter a line\n/shell read ID · read new output\n/shell run command · start a job\n/shell stop ID · end a session"
	action, rest, _ := strings.Cut(strings.TrimSpace(arg), " ")
	rest = strings.TrimSpace(rest)
	pause := 400
	r := shellRequest{Yield: &pause}
	switch action {
	case "", "list":
		rows := c.terminals.List()
		if len(rows) == 0 {
			return "No shell sessions in this chat.\n\n" + usage, nil
		}
		return strings.Join(rows, "\n") + "\n\n" + usage, nil
	case "run":
		r.Action = "run"
		r.Command = rest
	case "start":
		r.Action = "run"
		r.TTY = true
		if rest != "" {
			return "", errors.New(usage)
		}
	case "read":
		r.Action = "interact"
		r.SessionID = rest
		pause = 0
	case "send":
		r.Action = "interact"
		r.SessionID, rest, _ = strings.Cut(rest, " ")
		r.Chars = rest + "\n"
	case "stop":
		r.Action = "stop"
		r.SessionID = rest
	default:
		return "", errors.New(usage)
	}
	return c.shellRequest(ctx, r, nil)
}
