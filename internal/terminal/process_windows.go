// Package terminal owns the child processes and pseudoconsoles for one chat.
package terminal

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unsafe"

	"deltafx/internal/winproc"
	"golang.org/x/sys/windows"
)

type process struct {
	input io.WriteCloser
	stop  func()
	wait  func() error
}

func startPiped(exe, dir string, args []string, out io.Writer) (process, error) {
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = time.Second
	release, err := winproc.StartTree(cmd)
	if err != nil {
		return process{}, err
	}
	stop := sync.OnceFunc(release)
	return process{stop: stop, wait: func() error { defer stop(); return cmd.Wait() }}, nil
}

func startConsole(exe, dir string, args []string, out io.Writer) (process, error) {
	app, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return process{}, err
	}
	cwd, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return process{}, err
	}
	cmd, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe}) + " " + strings.Join(args, " "))
	if err != nil {
		return process{}, err
	}
	childIn, input, err := os.Pipe()
	if err != nil {
		return process{}, err
	}
	reader, childOut, err := os.Pipe()
	if err != nil {
		childIn.Close()
		input.Close()
		return process{}, err
	}
	var hp windows.Handle
	err = windows.CreatePseudoConsole(windows.Coord{X: 120, Y: 30}, windows.Handle(childIn.Fd()), windows.Handle(childOut.Fd()), 0, &hp)
	childIn.Close()
	childOut.Close()
	if err != nil {
		input.Close()
		reader.Close()
		return process{}, err
	}
	drained := make(chan struct{})
	go func() { _, _ = io.Copy(out, reader); reader.Close(); close(drained) }()
	closeConsole := func() { windows.ClosePseudoConsole(hp); input.Close(); <-drained }
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		closeConsole()
		return process{}, err
	}
	defer attrs.Delete()
	// Win32 expects the opaque HPCON itself as the attribute value.
	value := *(*unsafe.Pointer)(unsafe.Pointer(&hp))
	if err = attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, value, unsafe.Sizeof(hp)); err != nil {
		closeConsole()
		return process{}, err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	job, err := winproc.NewJob()
	if err != nil {
		closeConsole()
		return process{}, err
	}
	stop := sync.OnceFunc(func() { windows.CloseHandle(job) })
	var pi windows.ProcessInformation
	err = windows.CreateProcess(app, cmd, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_SUSPENDED, nil, cwd, &si.StartupInfo, &pi)
	if err != nil {
		stop()
		closeConsole()
		return process{}, err
	}
	defer windows.CloseHandle(pi.Thread)
	if err = windows.AssignProcessToJobObject(job, pi.Process); err == nil {
		_, err = windows.ResumeThread(pi.Thread)
	}
	if err != nil {
		windows.TerminateProcess(pi.Process, 1)
		stop()
		windows.CloseHandle(pi.Process)
		closeConsole()
		return process{}, err
	}
	wait := func() error {
		_, err := windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		var status uint32
		if err == nil {
			err = windows.GetExitCodeProcess(pi.Process, &status)
		}
		windows.CloseHandle(pi.Process)
		stop()
		closeConsole()
		if err == nil && status != 0 {
			return fmt.Errorf("exit status %d", status)
		}
		return err
	}
	return process{input: input, stop: stop, wait: wait}, nil
}
