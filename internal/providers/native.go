package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"deltafx/internal/conversation"
)

// NativeOptions configures one Claude Code process. Claude owns the model
// transcript. The Go host receives observations and answers control requests.
type NativeOptions struct {
	Workspace, SessionID, Model, Effort, Append, MCPURL, MCPToken, PluginDir string
	Resume                                                                   bool
	AcceptEdits                                                              bool
	MaxTurns                                                                 uint64
	Tools, DisallowedTools                                                   []string
	Allow                                                                    func(context.Context, conversation.Call) (bool, string)
	Hook                                                                     func(context.Context, string, map[string]any) (map[string]any, error)
}

type NativeInput struct {
	Kind, ID, Text string
	Images         []conversation.Image
	Context        []string
}

type NativeEvent struct {
	Kind, SessionID, MessageID, Text, Model string
	Tools                                   []string // tool names reported by system/init; nil when omitted
	Call                                    conversation.Call
	Reply                                   conversation.Reply
	Raw                                     json.RawMessage
	IsError                                 bool
}

var nativeHooks = []string{"PreToolUse", "PostToolUse", "PostToolUseFailure", "Stop", "PostCompact"}

func nativeArgs(o NativeOptions) ([]string, error) {
	if o.Workspace == "" || o.SessionID == "" {
		return nil, errors.New("native Claude session requires a workspace and session ID")
	}
	mode := "manual"
	if o.AcceptEdits {
		mode = "acceptEdits"
	}
	args := []string{"--print", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--replay-user-messages", "--strict-mcp-config",
		"--permission-mode", mode, "--permission-prompt-tool", "stdio"}
	if o.Resume {
		args = append(args, "--resume", o.SessionID)
	} else {
		args = append(args, "--session-id", o.SessionID)
	}
	if o.Model != "" && o.Model != "default" {
		args = append(args, "--model", o.Model)
	}
	if o.MaxTurns > 0 {
		args = append(args, "--max-turns", strconv.FormatUint(o.MaxTurns, 10))
	}
	if o.Effort != "" && o.Effort != "default" {
		args = append(args, "--effort", o.Effort)
	}
	if o.PluginDir != "" {
		args = append(args, "--plugin-dir", o.PluginDir)
	}
	if o.Tools != nil {
		args = append(args, "--tools", strings.Join(o.Tools, ","))
	}
	if len(o.DisallowedTools) != 0 {
		args = append(args, "--disallowedTools", strings.Join(o.DisallowedTools, ","))
	}
	if o.MCPURL != "" {
		if o.MCPToken == "" {
			return nil, errors.New("missing credential for the dfx MCP server")
		}
		server := object{"type": "http", "url": o.MCPURL, "headers": object{"Authorization": "Bearer ${DFX_CLAUDE_MCP_TOKEN}"}}
		cfg, err := json.Marshal(object{"mcpServers": object{"dfx": server}})
		if err != nil {
			return nil, err
		}
		args = append(args, "--mcp-config", string(cfg), "--allowedTools", "mcp__dfx__*")
	}
	return args, nil
}

func nativeInputMessage(sid string, n NativeInput) (object, error) {
	if n.Kind == "interrupt" {
		return object{"type": "control_request", "request_id": "interrupt-" + n.ID, "request": object{"subtype": "interrupt"}}, nil
	}
	m := object{"type": "user", "session_id": sid, "parent_tool_use_id": nil}
	if n.ID != "" {
		m["uuid"] = n.ID
	}
	switch n.Kind {
	case "user", "steer":
		m["origin"] = object{"kind": "human"}
		m["client_composed"] = true
		if n.Kind == "steer" {
			m["priority"] = "now"
		}
	case "compact":
		n.Text = strings.TrimSpace("/compact " + n.Text)
	case "report":
		m["isSynthetic"] = true
		m["client_composed"] = true
	default:
		return nil, fmt.Errorf("unknown native Claude input %q", n.Kind)
	}
	var content any = n.Text
	if len(n.Images) > 0 || len(n.Context) > 0 {
		blocks := make([]object, 0, len(n.Context)+len(n.Images)+1)
		for _, note := range n.Context {
			blocks = append(blocks, object{"type": "text", "text": note})
		}
		if n.Text != "" {
			blocks = append(blocks, object{"type": "text", "text": n.Text})
		}
		for _, im := range n.Images {
			blocks = append(blocks, object{"type": "image", "source": object{"type": "base64", "media_type": im.MIME, "data": im.Data}})
		}
		content = blocks
	}
	m["message"] = object{"role": "user", "content": content}
	return m, nil
}

type nativeWriter struct {
	sync.Mutex
	io.WriteCloser
}

func (w *nativeWriter) send(m object) error {
	w.Lock()
	defer w.Unlock()
	return json.NewEncoder(w.WriteCloser).Encode(m)
}

func nativeInitialize(hooks bool) object {
	req := object{"subtype": "initialize"}
	if hooks {
		matchers := object{}
		for _, name := range nativeHooks {
			matcher := object{"hookCallbackIds": []string{name}, "timeout": 600}
			if name == "PreToolUse" {
				matcher["onFailure"] = "block"
			}
			matchers[name] = []object{matcher}
		}
		req["hooks"] = matchers
	}
	return object{"type": "control_request", "request_id": "initialize", "request": req}
}

type nativeControl struct {
	Subtype    string
	ToolName   string `json:"tool_name"`
	ToolUseID  string `json:"tool_use_id"`
	CallbackID string `json:"callback_id"`
	Input      json.RawMessage
}

func nativeAnswer(ctx context.Context, o NativeOptions, req nativeControl) (any, error) {
	switch req.Subtype {
	case "can_use_tool":
		if o.Allow == nil {
			return object{"behavior": "deny", "message": "dfx has no permission handler for this tool"}, nil
		}
		ok, reason := o.Allow(ctx, conversation.Call{ID: req.ToolUseID, Name: req.ToolName, Arguments: req.Input})
		if ok {
			return object{"behavior": "allow", "updatedInput": req.Input}, nil
		}
		if reason == "" {
			reason = "dfx denied this tool call"
		}
		return object{"behavior": "deny", "message": reason}, nil
	case "hook_callback":
		if o.Hook != nil {
			for _, name := range nativeHooks {
				if name != req.CallbackID {
					continue
				}
				var fields map[string]any
				if err := json.Unmarshal(req.Input, &fields); err != nil {
					return nil, err
				}
				output, err := o.Hook(ctx, name, fields)
				if output == nil {
					output = map[string]any{}
				}
				return output, err
			}
		}
	}
	return nil, fmt.Errorf("unsupported Claude control request %q", req.Subtype)
}

// NativeRun keeps stdin open after each result. A new input uses the same
// native session. Closing the channel after a result flushes the transcript
// and exits; cancellation terminates the supervised process tree.
func NativeRun(parent context.Context, o NativeOptions, inputs <-chan NativeInput, handle func(NativeEvent) error) error {
	if err := checkClaudeConnection(); err != nil {
		return err
	}
	args, err := nativeArgs(o)
	if err != nil {
		return err
	}
	// A user's project instructions can exceed the Windows command-line
	// length limit. The file is scoped to the process and deleted on exit.
	if o.Append != "" {
		f, err := os.CreateTemp("", "dfx-claude-append-*.txt")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, writeErr := io.WriteString(f, o.Append)
		closeErr := f.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
		args = append(args, "--append-system-prompt-file", f.Name())
	}
	cli, err := executable("claude")
	if err != nil {
		return err
	}
	cmd := exec.Command(cli, args...)
	cmd.Dir = o.Workspace
	cmd.Env = cmd.Environ()
	if o.MCPURL != "" {
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING=1", "DFX_CLAUDE_MCP_TOKEN="+o.MCPToken)
	}
	if o.Hook != nil {
		closeHook, err := installCompactHook(parent, cmd, o)
		if err != nil {
			return err
		}
		defer closeHook()
	}
	return nativeExchange(parent, cmd, o, inputs, handle)
}

func nativeExchange(parent context.Context, cmd *exec.Cmd, o NativeOptions, inputs <-chan NativeInput, handle func(NativeEvent) error) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd.WaitDelay = 2 * time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer out.Close()
	var stderr boundedNativeError
	cmd.Stderr = &stderr
	stop, err := startChild(ctx, cmd)
	if err != nil {
		return err
	}
	defer stop()
	writer := &nativeWriter{WriteCloser: in}
	writeErr := make(chan error, 1)
	fail := func(err error) {
		select {
		case writeErr <- err:
		default:
		}
		cancel()
	}
	ready := make(chan struct{})
	inputClosed := make(chan struct{})
	var workers sync.WaitGroup
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := writer.send(nativeInitialize(o.Hook != nil)); err != nil {
			fail(err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ready:
		case <-time.After(45 * time.Second):
			fail(errors.New("Claude Code did not initialize its session protocol"))
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case n, ok := <-inputs:
				if !ok {
					close(inputClosed)
					_ = in.Close()
					return
				}
				m, err := nativeInputMessage(o.SessionID, n)
				if err == nil {
					err = writer.send(m)
				}
				if err != nil {
					fail(err)
					return
				}
			}
		}
	}()
	s := bufio.NewScanner(out)
	s.Buffer(make([]byte, 64<<10), maxEventSize)
	decoder := nativeDecoder{}
	pending := sync.Map{}
	for s.Scan() {
		raw := append(json.RawMessage(nil), s.Bytes()...)
		var wire nativeWire
		if err = json.Unmarshal(raw, &wire); err != nil {
			break
		}
		switch wire.Type {
		case "control_response":
			if wire.Response.Subtype == "error" {
				err = fmt.Errorf("Claude control %s: %s", wire.Response.RequestID, wire.Response.Error)
				break
			}
			if wire.Response.RequestID == "initialize" {
				info := wire.Response.Info
				var major, minor, patch int
				parsed, _ := fmt.Sscanf(info.Version, "%d.%d.%d", &major, &minor, &patch)
				if parsed != 3 || major < 2 || (major == 2 && (minor < 1 || (minor == 1 && patch < 287))) {
					err = fmt.Errorf("Claude Code 2.1.287 or later is required for native session input and steering (installed %q)", info.Version)
					break
				}
				if o.Hook != nil && !info.CanBlockHookFailure {
					err = errors.New("update Claude Code to a version supporting fail-closed SDK tool hooks (2.1.317 or later)")
					break
				}
				select {
				case <-ready:
				default:
					close(ready)
				}
			}
			continue
		case "control_request":
			reqCtx, reqCancel := context.WithCancel(ctx)
			pending.Store(wire.RequestID, reqCancel)
			workers.Add(1)
			go func(id string, req nativeControl) {
				defer workers.Done()
				defer pending.Delete(id)
				defer reqCancel()
				answer, err := nativeAnswer(reqCtx, o, req)
				if reqCtx.Err() != nil {
					return
				}
				response := object{"request_id": id, "subtype": "success", "response": answer}
				if err != nil {
					response = object{"request_id": id, "subtype": "error", "error": err.Error()}
				}
				if err = writer.send(object{"type": "control_response", "response": response}); err != nil {
					fail(err)
				}
			}(wire.RequestID, wire.Request)
			continue
		case "control_cancel_request":
			if c, ok := pending.Load(wire.RequestID); ok {
				c.(context.CancelFunc)()
			}
			continue
		default:
			if wire.Type == "system" && wire.Subtype == "init" {
				if wire.SessionID != o.SessionID {
					err = errors.New("Claude Code started a different session")
					break
				}
				if o.MCPURL != "" {
					connected := false
					for _, server := range wire.MCPServers {
						if server.Name == "dfx" && (server.Status == "connected" || server.Status == "pending") {
							connected = true
							break
						}
					}
					if !connected {
						err = errors.New("Claude Code could not connect to the dfx MCP tool server")
						break
					}
				}
			}
			for _, e := range decoder.events(wire) {
				e.Raw = raw
				if err = handle(e); err != nil {
					break
				}
			}
		}
		if err != nil {
			break
		}
	}
	if err == nil {
		err = s.Err()
	}
	if err != nil {
		cancel()
		stop()
	}
	exitErr := cmd.Wait()
	cancel()
	workers.Wait()
	if parent.Err() != nil {
		return parent.Err()
	}
	if err != nil {
		return err
	}
	select {
	case err := <-writeErr:
		return err
	default:
	}
	if exitErr != nil {
		return fmt.Errorf("Claude Code stopped: %w%s", exitErr, stderr.detail())
	}
	select {
	case <-inputClosed:
		return nil
	default:
		return errors.New("Claude Code closed the native session unexpectedly")
	}
}

// Bound startup diagnostics. Never dump a real prompt or option list.
type boundedNativeError struct{ p []byte }

func (b *boundedNativeError) Write(p []byte) (int, error) {
	n := len(p)
	if room := 2048 - len(b.p); room > 0 {
		b.p = append(b.p, p[:min(room, n)]...)
	}
	return n, nil
}
func (b *boundedNativeError) detail() string {
	if s := strings.TrimSpace(string(b.p)); s != "" {
		return ": " + s
	}
	return ""
}
