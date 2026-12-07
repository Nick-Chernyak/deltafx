package ui

import (
	"time"

	"golang.org/x/sys/windows"
)

var getDoubleClickTime = windows.NewLazySystemDLL("user32.dll").NewProc("GetDoubleClickTime")

func doubleClickInterval() time.Duration {
	ms, _, _ := getDoubleClickTime.Call()
	if ms == 0 {
		return 500 * time.Millisecond
	}
	return time.Duration(ms) * time.Millisecond
}
