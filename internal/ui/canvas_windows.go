package ui

import (
	"sync"
	"unsafe"

	"github.com/lucasb-eyer/go-colorful"
	"golang.org/x/sys/windows"
)

var getBufferInfoEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleScreenBufferInfoEx")

// Sample the output buffer before painting the first frame. Its attributes
// select a slot in the console's actual, potentially remapped COLORREF table.
var consoleBackground = sync.OnceValues(func() (dark, known bool) {
	var info struct {
		Bytes           uint32
		Size, Cursor    windows.Coord
		Attributes      uint16
		Window          windows.SmallRect
		MaxSize         windows.Coord
		PopupAttributes uint16
		Fullscreen      int32
		Colors          [16]uint32
	}
	output, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE)
	if err != nil {
		return false, false
	}
	info.Bytes = uint32(unsafe.Sizeof(info))
	ok, _, _ := getBufferInfoEx.Call(uintptr(output), uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return false, false
	}
	index := (info.Attributes >> 4) & 15
	const reverseVideo = 0x4000
	if info.Attributes&reverseVideo != 0 {
		index = info.Attributes & 15
	}
	rgb := info.Colors[index]
	c := colorful.Color{R: float64(byte(rgb)) / 255, G: float64(byte(rgb>>8)) / 255, B: float64(byte(rgb>>16)) / 255}
	_, luminance, _ := c.Xyz()
	return luminance < 0.179, true
})
