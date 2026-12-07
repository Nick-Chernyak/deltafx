package ui

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var systemParametersInfo = windows.NewLazySystemDLL("user32.dll").NewProc("SystemParametersInfoW")

// SPI_GETCLIENTAREAANIMATION reads the Windows accessibility preference
// without changing the console or the user's system settings.
func prefersReducedMotion() bool {
	switch os.Getenv("DFX_REDUCED_MOTION") {
	case "1":
		return true
	case "0":
		return false
	}
	const spiGetClientAreaAnimation = 0x1042
	var enabled int32
	ok, _, _ := systemParametersInfo.Call(spiGetClientAreaAnimation, 0, uintptr(unsafe.Pointer(&enabled)), 0)
	return ok != 0 && enabled == 0
}
