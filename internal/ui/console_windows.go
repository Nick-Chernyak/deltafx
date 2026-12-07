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
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"golang.org/x/sys/windows"
)

// The terminal reader preserves modified Enter keys and bracketed paste,
// including the empty paste packet Windows Terminal sends for an image.
func Run(m *Model) error {
	defer m.stopMotion()
	options := []tea.ProgramOption{tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithReportFocus()}
	if !term.IsTerminal(os.Stdin.Fd()) {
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

// Request key records with their modifier bits. Some hosts otherwise reduce
// Ctrl+Return to the same carriage return as Enter. Bubble Tea may already
// have restored the shell's output mode by the time we send the reset.
func writeKeyboardMode(sequence string) error {
	if !term.IsTerminal(os.Stdout.Fd()) {
		return nil
	}
	output := windows.Handle(os.Stdout.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(output, &mode); err != nil {
		return err
	}
	if mode&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING == 0 {
		if err := windows.SetConsoleMode(output, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
			return err
		}
		defer windows.SetConsoleMode(output, mode)
	}
	_, err := os.Stdout.WriteString(sequence)
	return err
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
	if err := writeKeyboardMode(ansi.SetModeWin32Input); err != nil {
		_ = raw.Close()
		return fmt.Errorf("enable modified terminal keys: %w", err)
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
		if err := writeKeyboardMode(ansi.ResetModeWin32Input); err != nil {
			c.failed(err)
		}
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
