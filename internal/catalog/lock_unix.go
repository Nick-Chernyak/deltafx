//go:build darwin || linux || freebsd || openbsd || netbsd

package catalog

import (
	"os"

	"golang.org/x/sys/unix"
)

func lockFile(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX) }
