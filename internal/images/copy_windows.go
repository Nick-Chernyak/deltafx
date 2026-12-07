package images

import (
	"errors"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// CopyText uses a short-lived message-only window as clipboard owner.
// EmptyClipboard with a null owner can make a subsequent SetClipboardData fail.
func CopyText(text string) error {
	wide, err := windows.UTF16FromString(text)
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class, _ := windows.UTF16PtrFromString("STATIC")
	const messageOnly = ^uintptr(2)
	hwnd, _, creation := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, messageOnly, 0, 0, 0)
	if hwnd == 0 {
		return creation
	}
	defer user32.NewProc("DestroyWindow").Call(hwnd)
	for i := 0; ; i++ {
		if ok, _, _ := openClip.Call(hwnd); ok != 0 {
			break
		}
		if i == 11 {
			return errors.New("clipboard is busy; try copying again")
		}
		time.Sleep(15 * time.Millisecond)
	}
	defer closeClip.Call()
	size := uintptr(len(wide)) * 2
	mem, _, allocErr := kernel32.NewProc("GlobalAlloc").Call(0x0002, size)
	if mem == 0 {
		return allocErr
	}
	release := true
	defer func() {
		if release {
			kernel32.NewProc("GlobalFree").Call(mem)
		}
	}()
	ptr, _, lockErr := globalLock.Call(mem)
	if ptr == 0 {
		return lockErr
	}
	kernel32.NewProc("RtlMoveMemory").Call(ptr, uintptr(unsafe.Pointer(&wide[0])), size)
	globalUnlock.Call(mem)
	if ok, _, err := user32.NewProc("EmptyClipboard").Call(); ok == 0 {
		return err
	}
	if ok, _, err := user32.NewProc("SetClipboardData").Call(cfUnicodeText, mem); ok == 0 {
		return err
	}
	release = false // The system owns the allocation from here.
	return nil
}
