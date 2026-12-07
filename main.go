// fx-nook is a keyboard-first workspace for the FX agent on Windows.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"fxnook/internal/catalog"
	"fxnook/internal/ui"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fx-nook:", err)
		os.Exit(1)
	}
}

func run() error {
	flags := flag.NewFlagSet("fx-nook", flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: fx-nook [--fx PATH] [project-directory]\n\nOpen an FX workspace, or resume your previous tabs. Press Ctrl+G for keys.")
		flags.PrintDefaults()
	}
	executable := flags.String("fx", os.Getenv("FX_NOOK_ENGINE"), "Path to the Windows FX fork executable")
	if err := flags.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() > 1 {
		return errors.New("pass a single project directory")
	}
	exe, err := enginePath(*executable)
	if err != nil {
		return err
	}
	dir := os.Getenv("FX_NOOK_HOME")
	if dir == "" {
		cfg, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(cfg, "fx-nook")
	}
	store, err := catalog.Open(dir)
	if err != nil {
		return err
	}
	state, err := store.Read()
	if err != nil {
		return err
	}
	if flags.NArg() == 1 || len(state.Workspaces) == 0 {
		path := flags.Arg(0)
		if path == "" {
			path = "."
		}
		state, err = store.Workspace(path, "claude")
		if err != nil {
			return err
		}
	}
	app := newApp(store, exe)
	defer app.close()
	m := ui.New(screenState(state), app.actions())
	_, err = tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
	return err
}

func enginePath(configured string) (string, error) {
	if configured != "" {
		p, err := filepath.Abs(configured)
		if err != nil {
			return "", err
		}
		if s, err := os.Stat(p); err != nil || s.IsDir() {
			return "", fmt.Errorf("could not find FX executable at %s", p)
		}
		return p, nil
	}
	if path, err := exec.LookPath("fx-win"); err == nil {
		return filepath.Abs(path)
	}
	home, err := os.UserHomeDir()
	if err == nil {
		p := filepath.Join(home, ".local", "bin", "fx-win.exe")
		if s, err := os.Stat(p); err == nil && !s.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("install the Windows FX fork first, or pass --fx with the path to fx-win.exe")
}
