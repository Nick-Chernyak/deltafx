package mcp

import (
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Login connects the MCP sign-in helper to the TUI. The helper prints a
// browser address and accepts an optional redirect on stdin.
type Login struct {
	cmd    *exec.Cmd
	input  io.WriteCloser
	mu     sync.Mutex
	output cappedOutput
	done   bool
	err    error
}

func StartLogin(cmd *exec.Cmd) (*Login, error) {
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	l := &Login{cmd: cmd, input: input}
	cmd.Stdout = l
	cmd.Stderr = l
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		_ = input.Close()
		return nil, err
	}
	go func() {
		err := cmd.Wait()
		l.mu.Lock()
		l.done, l.err = true, err
		l.mu.Unlock()
	}()
	return l, nil
}

func (l *Login) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.output.Write(p)
}

func (l *Login) Snapshot() (text string, done bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Clone(l.output.buffer.String()), l.done, l.err
}

func (l *Login) Callback(url string) error {
	if url == "" || strings.ContainsAny(url, "\r\n") || len(url) > 16384 {
		return errors.New("paste the single redirect address from your browser")
	}
	_, err := io.WriteString(l.input, url+"\n")
	return err
}

func (l *Login) Cancel() { _ = l.input.Close(); _ = l.cmd.Process.Kill() }
