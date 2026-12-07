package ui

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/term"
)

// Run keeps Windows Terminal's paste boundaries, including the empty packet
// it sends for an image. Bubble Tea v1's console reader drops these boundaries.
func Run(m *Model) error {
	options := []tea.ProgramOption{tea.WithAltScreen(), tea.WithMouseCellMotion()}
	if !term.IsTerminal(os.Stdin.Fd()) || (os.Getenv("WT_SESSION") == "" && os.Getenv("TERM_PROGRAM") != "vscode") {
		_, err := tea.NewProgram(m, options...).Run()
		return err
	}

	// Only the UV reader owns CONIN$. An EOF reader also lets Bubble Tea
	// release and restore its display around an interactive sign-in.
	program := tea.NewProgram(m, append(options, tea.WithInput(bytes.NewReader(nil)))...)
	ctx, shutdown := context.WithCancel(context.Background())
	defer shutdown()
	input := &consoleInput{program: program, lifetime: ctx, failure: make(chan error, 1)}
	m.console = input
	if err := input.start(); err != nil {
		return err
	}
	_, err := program.Run()
	shutdown()
	input.stop()
	if err != nil {
		return err
	}
	select {
	case err := <-input.failure:
		return err
	default:
		return nil
	}
}

type consoleInput struct {
	program  *tea.Program
	mu       sync.Mutex
	release  func()
	lifetime context.Context
	failure  chan error
}

func (c *consoleInput) start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lifetime.Err() != nil {
		return nil
	}
	raw, err := uv.NewCancelReader(os.Stdin)
	if err != nil {
		return fmt.Errorf("open terminal input: %w", err)
	}
	reader := uv.NewTerminalReader(raw, os.Getenv("TERM"))
	mouse := uv.MouseModeDrag
	reader.MouseMode = &mouse
	ctx, cancel := context.WithCancel(context.Background())
	events := make(chan uv.Event)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for event := range events {
			if msg := terminalInputMessage(event); msg != nil && ctx.Err() == nil {
				c.program.Send(msg)
			}
		}
	}()
	go func() {
		err := reader.StreamEvents(ctx, events)
		if ctx.Err() == nil && err != nil {
			c.failed(fmt.Errorf("read terminal input: %w", err))
			c.program.Send(tea.Quit())
		}
		close(events)
	}()
	c.release = func() {
		cancel()
		raw.Cancel()
		<-done
		_ = raw.Close() // restores the console mode before handing it to a child
	}
	return nil
}

func (c *consoleInput) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.release != nil {
		c.release()
		c.release = nil
	}
}

func (c *consoleInput) failed(err error) {
	select {
	case c.failure <- err:
	default:
	}
}

func (m *Model) loginCommand(cmd *exec.Cmd, provider string) tea.Cmd {
	resumed := func(err error) tea.Msg { return signedIn{provider, err} }
	if m.console == nil {
		return tea.ExecProcess(cmd, resumed)
	}
	if cmd.Stdin == nil {
		cmd.Stdin = os.Stdin
	}
	return tea.Sequence(func() tea.Msg { m.console.stop(); return nil }, tea.ExecProcess(cmd, func(err error) tea.Msg {
		if inputErr := m.console.start(); inputErr != nil {
			m.console.failed(inputErr)
			return tea.Quit()
		}
		return resumed(err)
	}))
}
