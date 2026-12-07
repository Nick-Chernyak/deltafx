package images

import (
	"encoding/binary"
	"image/color"
	"reflect"
	"testing"
	"unicode/utf16"
	"unsafe"
)

// Exercise the real Windows conversions on private GDI/global memory handles.
// The tests never read or replace the user's clipboard contents.
func TestBitmapPixelsGDI(t *testing.T) {
	red := [4]byte{0, 0, 255, 0}
	handle, _, err := gdi32.NewProc("CreateBitmap").Call(1, 1, 1, 32, uintptr(unsafe.Pointer(&red[0])))
	if handle == 0 {
		t.Fatal(err)
	}
	defer gdi32.NewProc("DeleteObject").Call(handle)
	pixels, err := bitmapPixels(handle)
	if err != nil {
		t.Fatal(err)
	}
	if got := pixels.NRGBAAt(0, 0); got != (color.NRGBA{255, 0, 0, 255}) {
		t.Fatalf("GDI pixel = %v", got)
	}
}

func TestBitmapRowsAndChannels(t *testing.T) {
	for _, topDown := range []bool{false, true} {
		var info [44]byte
		binary.LittleEndian.PutUint32(info[:], 40)
		binary.LittleEndian.PutUint32(info[4:], 1)
		height := int32(2)
		if topDown {
			height = -2
		}
		binary.LittleEndian.PutUint32(info[8:], uint32(height))
		binary.LittleEndian.PutUint16(info[12:], 1)
		binary.LittleEndian.PutUint16(info[14:], 24)
		var bits uintptr
		handle, _, err := gdi32.NewProc("CreateDIBSection").Call(0, uintptr(unsafe.Pointer(&info[0])), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
		if handle == 0 {
			t.Fatal(err)
		}
		// Red, blue in BGR order, with DWORD row padding.
		raw := [8]byte{0, 0, 255, 0, 255, 0, 0, 0}
		if !topDown {
			raw = [8]byte{255, 0, 0, 0, 0, 0, 255, 0}
		}
		kernel32.NewProc("RtlMoveMemory").Call(bits, uintptr(unsafe.Pointer(&raw[0])), uintptr(len(raw)))
		pixels, err := bitmapPixels(handle)
		gdi32.NewProc("DeleteObject").Call(handle)
		if err != nil {
			t.Fatal(err)
		}
		if pixels.NRGBAAt(0, 0) != (color.NRGBA{255, 0, 0, 255}) || pixels.NRGBAAt(0, 1) != (color.NRGBA{0, 0, 255, 255}) {
			t.Fatalf("incorrect row order, channels, or alpha for topDown=%t: %v", topDown, pixels.Pix)
		}
	}
}

func TestMultiFileDropWindows(t *testing.T) {
	names := []string{`C:\folder\one image.png`, `C:\два\вторая.jpg`}
	header := make([]byte, 20) // DROPFILES with a UTF-16 double-null-terminated file list
	binary.LittleEndian.PutUint32(header, 20)
	binary.LittleEndian.PutUint32(header[16:], 1)
	for _, path := range names {
		for _, unit := range utf16.Encode([]rune(path)) {
			header = binary.LittleEndian.AppendUint16(header, unit)
		}
		header = binary.LittleEndian.AppendUint16(header, 0)
	}
	header = binary.LittleEndian.AppendUint16(header, 0)
	handle, _, err := kernel32.NewProc("GlobalAlloc").Call(2, uintptr(len(header)))
	if handle == 0 {
		t.Fatal(err)
	}
	defer kernel32.NewProc("GlobalFree").Call(handle)
	ptr, _, err := globalLock.Call(handle)
	if ptr == 0 {
		t.Fatal(err)
	}
	kernel32.NewProc("RtlMoveMemory").Call(ptr, uintptr(unsafe.Pointer(&header[0])), uintptr(len(header)))
	globalUnlock.Call(handle)
	got, err := dropPaths(handle)
	if err != nil || !reflect.DeepEqual(got, names) {
		t.Fatalf("copied paths %q; error %v", got, err)
	}
}
