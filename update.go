package main

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

const updateRepo = "https://github.com/Nick-Chernyak/deltafx.git"

func updateCLI(args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Println("Usage: dfx update\nBuild and install the latest main revision using Git and Go.")
		return nil
	}
	if len(args) != 0 {
		return errors.New("usage: dfx update")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	self, err = filepath.EvalSymlinks(self)
	if err != nil {
		return err
	}
	stage := self + ".update"
	if err := os.MkdirAll(stage, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(stage, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := windows.LockFileEx(windows.Handle(lock.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{}); err != nil {
		return fmt.Errorf("cannot lock installation for update: %w", err)
	}

	src, err := os.MkdirTemp("", "deltafx-source-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(src)
	fmt.Println("Checking main for updates...")
	if err := runUpdateCommand(src, "git", "clone", "--quiet", "--depth=1", "--branch=main", updateRepo, "."); err != nil {
		return err
	}
	head := exec.Command("git", "rev-parse", "HEAD")
	head.Dir = src
	out, err := head.Output()
	if err != nil {
		return fmt.Errorf("read upstream revision: %w", err)
	}
	revision := strings.TrimSpace(string(out))
	info, err := buildinfo.ReadFile(self)
	if err != nil {
		return err
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" && setting.Value == revision {
			fmt.Printf("Already at main revision %.12s.\n", revision)
			return nil
		}
	}
	fmt.Printf("Building %.12s...\n", revision)
	next := filepath.Join(stage, "next.exe")
	defer os.Remove(next)
	if err := runUpdateCommand(src, "go", "build", "-buildvcs=true", "-trimpath", "-o", next, "."); err != nil {
		return err
	}
	// Older main revisions predate the updater. Keep the installed command usable.
	check := exec.Command(next, "--help")
	check.Dir = src
	help, err := check.CombinedOutput()
	if err != nil || !strings.Contains(string(help), "dfx update") {
		return errors.New("built executable does not advertise dfx update; keeping the installed version")
	}

	// Windows permits renaming a running image, but can keep it locked
	// against deletion until its last process exits.
	old := filepath.Join(stage, "previous.exe")
	if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("close older DFX processes and retry: %w", err)
	}
	if err := os.Rename(self, old); err != nil {
		return fmt.Errorf("move current executable: %w", err)
	}
	if err := os.Rename(next, self); err != nil {
		if restore := os.Rename(old, self); restore != nil {
			return fmt.Errorf("install failed (%v); restore %s to %s: %w", err, old, self, restore)
		}
		return fmt.Errorf("install failed, previous executable restored: %w", err)
	}
	fmt.Printf("Updated %s to %.12s.\n", self, revision)
	return nil
}

func runUpdateCommand(dir, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}
