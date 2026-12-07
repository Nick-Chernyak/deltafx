// Package engine talks to a local FX harness over ACP's newline-delimited JSON-RPC.
package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const frameLimit = 8 << 20 // FX's native ACP transport limit.

type Image struct {
	Data string // Standard base64.
	MIME string
}

type Option struct {
	ID   string `json:"optionId"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type Event struct {
	Kind, Text, MessageID, ToolID, Status, RequestID string
	Options                                          []Option
}

type packet struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type Client struct {
	ID                 string
	emit               func(Event)
	stdin              io.WriteCloser
	release            func()
	releaseOnce        sync.Once
	closeOnce          sync.Once
	done               chan struct{}
	writeMu            sync.Mutex
	mu                 sync.Mutex
	next               uint64
	pending            map[string]chan packet
	permissions        map[string][]Option
	active, cancelling bool
	endErr             error
}

// Open starts one engine and loads or creates its session. ctx controls startup.
// The caller owns the returned client until Close. Events arrive in wire order.
func Open(ctx context.Context, exe, provider, workspace, resumeID string, emit func(Event)) (*Client, error) {
	args := []string{"acp", "--provider", "codex", "--ask"}
	switch provider {
	case "claude":
		// The launcher binds this configured provider to its connection.
		// A second --provider override drops that binding in native FX.
		args = []string{"claude", "acp", "--ask"}
	case "codex":
	default:
		return nil, fmt.Errorf("unknown provider %q", provider)
	}
	dir, err := filepath.Abs(workspace)
	if err != nil {
		return nil, err
	}
	path, err := exec.LookPath(exe)
	if err != nil {
		return nil, fmt.Errorf("find FX executable: %w", err)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	c, err := start(cmd, emit)
	if err != nil {
		return nil, err
	}
	ready := false
	defer func() {
		if !ready {
			c.Close()
		}
	}()
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var handshake struct{ ProtocolVersion int }
	if err := c.call(startup, "initialize", map[string]any{
		"protocolVersion": 1, "clientCapabilities": struct{}{},
		"clientInfo": map[string]string{"name": "fx-nook", "version": "0.1"},
	}, &handshake); err != nil {
		return nil, err
	}
	if handshake.ProtocolVersion != 1 {
		return nil, fmt.Errorf("unsupported FX ACP version %d", handshake.ProtocolVersion)
	}
	params := map[string]any{"cwd": dir, "mcpServers": []any{}}
	method := "session/new"
	if resumeID != "" {
		method = "session/load"
		params["sessionId"] = resumeID
	}
	var session struct{ SessionID string }
	if err := c.call(startup, method, params, &session); err != nil {
		return nil, err
	}
	c.ID = session.SessionID
	if c.ID == "" {
		c.ID = resumeID
	} // ACP loads may return an empty result.
	if c.ID == "" {
		return nil, errors.New("FX returned no session ID")
	}
	ready = true
	return c, nil
}

func start(cmd *exec.Cmd, emit func(Event)) (*Client, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	var stderr tail
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second
	release, err := startTree(cmd)
	if err != nil {
		stdin.Close()
		stdout.Close()
		return nil, err
	}
	if emit == nil {
		emit = func(Event) {}
	}
	c := &Client{stdin: stdin, release: release, done: make(chan struct{}), emit: emit,
		pending: make(map[string]chan packet), permissions: make(map[string][]Option)}
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 32<<10), frameLimit+2)
		var readErr error
		for scanner.Scan() {
			var msg packet
			if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
				readErr = fmt.Errorf("invalid FX ACP response: %w", err)
				break
			}
			c.dispatch(msg)
		}
		if readErr == nil {
			readErr = scanner.Err()
		}
		if readErr != nil {
			c.kill()
		}
		waitErr := cmd.Wait()
		c.kill() // Release the OS tree and any surviving helpers.
		failure := errors.New("FX disconnected")
		if readErr != nil {
			failure = readErr
		} else if waitErr != nil {
			failure = fmt.Errorf("FX stopped: %w", waitErr)
		}
		if detail := strings.TrimSpace(string(stderr.data)); detail != "" {
			failure = fmt.Errorf("%w: %s", failure, detail)
		}
		c.mu.Lock()
		c.endErr = failure
		clear(c.permissions)
		close(c.done)
		c.mu.Unlock()
	}()
	return c, nil
}

type tail struct{ data []byte }

func (t *tail) Write(data []byte) (int, error) {
	n := len(data)
	const max = 4096
	if n >= max {
		t.data = append(t.data[:0], data[n-max:]...)
	} else {
		if extra := len(t.data) + n - max; extra > 0 {
			t.data = t.data[extra:]
		}
		t.data = append(t.data, data...)
	}
	return n, nil
}

func (c *Client) kill() { c.releaseOnce.Do(c.release) }

func (c *Client) Close() {
	c.closeOnce.Do(func() {
		// EOF lets the ACP server flush its session and the Claude launcher stop its bridge.
		c.stdin.Close()
		select {
		case <-c.done:
		case <-time.After(2 * time.Second):
			c.kill()
			<-c.done
		}
	})
}

func (c *Client) write(message any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if len(data) > frameLimit {
		return errors.New("message exceeds FX's 8 MiB limit; shorten the text or remove an image")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.stdin.Write(append(data, '\n'))
	return err
}

func (c *Client) call(ctx context.Context, method string, params any, dest any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.endErr != nil {
		err := c.endErr
		c.mu.Unlock()
		return err
	}
	c.next++
	id := c.next
	key := strconv.FormatUint(id, 10)
	replies := make(chan packet, 1)
	c.pending[key] = replies
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, key); c.mu.Unlock() }()
	if err := c.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return err
	}
	var msg packet
	select {
	case msg = <-replies:
	case <-ctx.Done():
		if method == "session/prompt" {
			// Acknowledge any permission dialog and wait until the worker has
			// stopped before another turn may reuse the same session.
			if err := c.Cancel(); err == nil {
				select {
				case <-replies:
				case <-c.done:
				case <-time.After(5 * time.Second):
					c.Close()
				}
			} else {
				c.Close()
			}
		}
		return ctx.Err()
	case <-c.done:
		select {
		case msg = <-replies:
		default:
			return c.endErr
		}
	}
	if msg.Error != nil {
		return errors.New(msg.Error.Message)
	}
	if dest != nil {
		return json.Unmarshal(msg.Result, dest)
	}
	return nil
}

func (c *Client) Prompt(ctx context.Context, text string, images []Image) error {
	if strings.TrimSpace(text) == "" && len(images) == 0 {
		return errors.New("empty prompt")
	}
	blocks := make([]map[string]string, 0, len(images)+1)
	if text != "" {
		blocks = append(blocks, map[string]string{"type": "text", "text": text})
	}
	for _, image := range images {
		blocks = append(blocks, map[string]string{"type": "image", "mimeType": image.MIME, "data": image.Data})
	}
	c.mu.Lock()
	if c.active {
		c.mu.Unlock()
		return errors.New("a turn is already running in this chat")
	}
	c.active = true
	c.cancelling = false
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.active = false; clear(c.permissions); c.mu.Unlock() }()
	var result struct{ StopReason string }
	err := c.call(ctx, "session/prompt", map[string]any{"sessionId": c.ID, "prompt": blocks}, &result)
	if err != nil {
		return err
	}
	switch result.StopReason {
	case "end_turn":
		return nil
	case "cancelled":
		return context.Canceled
	default:
		return fmt.Errorf("FX stopped the turn (%s)", result.StopReason)
	}
}

func (c *Client) Cancel() error {
	c.mu.Lock()
	if !c.active {
		c.mu.Unlock()
		return nil
	}
	c.cancelling = true
	open := make([]string, 0, len(c.permissions))
	for id := range c.permissions {
		open = append(open, id)
	}
	c.mu.Unlock()
	for _, id := range open {
		_ = c.Answer(id, "")
	}
	return c.write(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]string{"sessionId": c.ID}})
}

func (c *Client) Answer(requestID, optionID string) error {
	c.mu.Lock()
	options, ok := c.permissions[requestID]
	if !ok {
		c.mu.Unlock()
		return errors.New("this permission request is no longer active")
	}
	valid := optionID == ""
	for _, option := range options {
		if option.ID == optionID {
			valid = true
			break
		}
	}
	if !valid {
		c.mu.Unlock()
		return errors.New("unknown permission option")
	}
	delete(c.permissions, requestID)
	c.mu.Unlock()
	outcome := map[string]string{"outcome": "cancelled"}
	if optionID != "" {
		outcome = map[string]string{"outcome": "selected", "optionId": optionID}
	}
	return c.write(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(requestID), "result": map[string]any{"outcome": outcome}})
}
