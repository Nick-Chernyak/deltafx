package terminal

import (
	"charm.land/cvt"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

const outputLimit = 64 << 10

type Set struct {
	mu       sync.Mutex
	sessions map[string]*session
}
type session struct {
	inputMu sync.Mutex
	mu      sync.Mutex
	label   string
	cwd     string
	screen  *cvt.Emulator
	changed bool
	pending []byte
	dropped bool
	proc    process
	done    chan struct{}
	err     error
}

func (s *session) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.screen != nil {
		s.changed = true
		return s.screen.Write(p)
	}
	n := len(p)
	if n >= outputLimit {
		s.pending = append(s.pending[:0], p[n-outputLimit:]...)
		s.dropped = true
		return n, nil
	}
	overflow := len(s.pending) + n - outputLimit
	if overflow > 0 {
		copy(s.pending, s.pending[overflow:])
		s.pending = s.pending[:len(s.pending)-overflow]
		s.dropped = true
	}
	s.pending = append(s.pending, p...)
	return n, nil
}

type Result struct {
	ID, Output string
	Done       bool
	Yielded    bool
	Err        error
}

// PipedPowerShellArgs builds an invocation for a one-shot command. A user
// profile may redefine Git or Select-Object, so it gets the original script.
func PipedPowerShellArgs(command string, profile bool) []string {
	args := []string{"-NoLogo"}
	if !profile {
		args = append(args, "-NoProfile")
		command = gitShellCommand(command)
	}
	return append(args, "-NonInteractive", "-Command", command)
}

func (s *Set) Run(ctx context.Context, dir, command string, tty, profile bool, yield, limit time.Duration, earlyYield <-chan struct{}) (Result, error) {
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if strings.TrimSpace(command) == "" && !tty {
		return Result{}, errors.New("enter a command")
	}
	exe := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	var args []string
	label := command
	if label == "" {
		label = "PowerShell"
	}
	entry := &session{label: label, cwd: dir, done: make(chan struct{})}
	s.mu.Lock()
	if s.sessions == nil {
		s.sessions = make(map[string]*session)
	}
	if len(s.sessions) >= 8 {
		s.mu.Unlock()
		return Result{}, errors.New("this chat has eight shell sessions; read completed output or stop a session first")
	}
	start := startPiped
	if tty {
		start = startConsole
		entry.screen = cvt.NewEmulator(120, 30)
		entry.screen.SetScrollbackSize(0)
		// VT may emit device replies while parsing app output. Read them
		// independently of the output pump and forward them once attached.
		go func() {
			var buf [1024]byte
			for {
				n, err := entry.screen.Read(buf[:])
				if err != nil {
					return
				}
				entry.inputMu.Lock()
				input := entry.proc.input
				entry.inputMu.Unlock()
				if input != nil {
					_, _ = input.Write(buf[:n])
				}
			}
		}()
		// When the TUI itself was launched with redirected handles Windows can
		// pass those handles even to a pseudoconsole client. Bind the shell to
		// its own console devices. Only fixed switches and base64 enter cmd.
		flags := "-NoLogo"
		if !profile {
			flags += " -NoProfile"
		}
		if command == "" && !profile {
			// A program drives this console, including its line editing and
			// history. PSReadLine would add a second interactive editor.
			flags += " -NoExit"
			command = "Remove-Module PSReadLine -ErrorAction SilentlyContinue; function global:prompt { 'PS> ' }"
		}
		if command != "" {
			wide := utf16.Encode([]rune(command))
			raw := make([]byte, len(wide)*2)
			for i, v := range wide {
				binary.LittleEndian.PutUint16(raw[i*2:], v)
			}
			flags += " -EncodedCommand " + base64.StdEncoding.EncodeToString(raw)
		}
		args = []string{"/d", "/s", "/c", `""` + exe + `" ` + flags + ` <CONIN$ >CONOUT$ 2>&1"`}
		exe = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	} else {
		args = PipedPowerShellArgs(command, profile)
	}
	proc, err := start(exe, dir, args, entry)
	if err != nil {
		s.mu.Unlock()
		if entry.screen != nil {
			entry.screen.Close()
		}
		return Result{}, err
	}
	entry.inputMu.Lock()
	entry.proc = proc
	entry.inputMu.Unlock()
	var nonce [8]byte
	rand.Read(nonce[:])
	id := hex.EncodeToString(nonce[:])
	s.sessions[id] = entry
	s.mu.Unlock()
	go func() {
		var timer *time.Timer
		if limit > 0 {
			timer = time.AfterFunc(limit, proc.stop)
		}
		err := proc.wait()
		if entry.screen != nil {
			entry.screen.Close()
		}
		if timer != nil {
			timer.Stop()
		}
		entry.mu.Lock()
		entry.err = err
		entry.mu.Unlock()
		close(entry.done)
	}()
	result, err := s.read(ctx, id, entry, yield, earlyYield)
	if err != nil {
		// The caller never received an ID for this command.
		_, _ = s.Stop(context.Background(), id)
	}
	return result, err
}

func (s *Set) get(id string) (*session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.sessions[id]
	if entry == nil {
		return nil, errors.New("unknown shell session in this chat")
	}
	return entry, nil
}
func (s *Set) read(ctx context.Context, id string, e *session, yield time.Duration, earlyYield <-chan struct{}) (Result, error) {
	timer := time.NewTimer(yield)
	defer timer.Stop()
	r := Result{ID: id}
	select {
	case <-ctx.Done():
	case <-earlyYield:
		r.Yielded = true
	case <-e.done:
	case <-timer.C:
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	select {
	case <-e.done:
		r.Done = true
		r.Yielded = false
	default:
	}
	e.mu.Lock()
	pending := e.pending
	e.pending = nil
	if !r.Done && len(pending) > 0 {
		// A yield can land between bytes of a Unicode character. Keep the
		// incomplete suffix for the next poll.
		i := len(pending) - 1
		for i > 0 && len(pending)-i < utf8.UTFMax && !utf8.RuneStart(pending[i]) {
			i--
		}
		if !utf8.FullRune(pending[i:]) {
			e.pending = append([]byte(nil), pending[i:]...)
			pending = pending[:i]
		}
	}
	text := strings.ToValidUTF8(string(pending), "�")
	if e.screen != nil && e.changed {
		text = strings.TrimRight(e.screen.String(), " \r\n")
		e.changed = false
	}
	text = ansi.Strip(strings.ReplaceAll(text, "\r\n", "\n"))
	r.Output = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) && c != '\n' && c != '\t' {
			return -1
		}
		return c
	}, text)
	if e.dropped {
		r.Output = "[earlier output truncated]\n" + r.Output
	}
	e.dropped = false
	if r.Done {
		r.Err = e.err
	}
	e.mu.Unlock()
	if r.Done {
		s.mu.Lock()
		delete(s.sessions, id)
		s.mu.Unlock()
	}
	return r, nil
}

// ReviewReceiver snapshots a live interactive terminal without consuming its output.
func (s *Set) ReviewReceiver(id string) (string, string, string, error) {
	e, err := s.get(id)
	if err != nil {
		return "", "", "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	select {
	case <-e.done:
		return "", "", "", errors.New("shell session already ended")
	default:
	}
	if e.screen == nil {
		return "", "", "", errors.New("input requires a tty session")
	}
	return e.label, e.cwd, strings.TrimSpace(ansi.Strip(e.screen.String())), nil
}

func (s *Set) Interact(ctx context.Context, id, chars string, yield time.Duration, earlyYield <-chan struct{}) (Result, error) {
	e, err := s.get(id)
	if err != nil {
		return Result{}, err
	}
	if chars != "" {
		if e.proc.input == nil {
			return Result{}, errors.New("input requires a tty session")
		}
		if len(chars) > 64<<10 {
			return Result{}, errors.New("input exceeds 64 KiB")
		}
		sent := make(chan error, 1)
		go func() {
			_, err := e.proc.input.Write([]byte(strings.ReplaceAll(strings.ReplaceAll(chars, "\r\n", "\n"), "\n", "\r")))
			sent <- err
		}()
		select {
		case <-ctx.Done():
			e.proc.stop()
			return Result{}, ctx.Err()
		case err = <-sent:
			if err != nil {
				return Result{}, err
			}
		}
	}
	return s.read(ctx, id, e, yield, earlyYield)
}
func (s *Set) Stop(ctx context.Context, id string) (Result, error) {
	e, err := s.get(id)
	if err != nil {
		return Result{}, err
	}
	e.proc.stop()
	return s.read(ctx, id, e, 5*time.Second, nil)
}
func (s *Set) List() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var rows []string
	for id, e := range s.sessions {
		state := "running"
		select {
		case <-e.done:
			state = "finished"
		default:
		}
		rows = append(rows, fmt.Sprintf("%s  %s  %s", id, state, e.label))
	}
	sort.Strings(rows)
	return rows
}
func (s *Set) Close() {
	s.mu.Lock()
	entries := s.sessions
	s.sessions = nil
	s.mu.Unlock()
	for _, e := range entries {
		e.proc.stop()
	}
	for _, e := range entries {
		<-e.done
	}
}
