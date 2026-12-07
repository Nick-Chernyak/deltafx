package images

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"runtime"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32       = windows.NewLazySystemDLL("user32.dll")
	kernel32     = windows.NewLazySystemDLL("kernel32.dll")
	gdi32        = windows.NewLazySystemDLL("gdi32.dll")
	openClip     = user32.NewProc("OpenClipboard")
	closeClip    = user32.NewProc("CloseClipboard")
	hasFormat    = user32.NewProc("IsClipboardFormatAvailable")
	getData      = user32.NewProc("GetClipboardData")
	regFormat    = user32.NewProc("RegisterClipboardFormatW")
	getDC        = user32.NewProc("GetDC")
	releaseDC    = user32.NewProc("ReleaseDC")
	globalSize   = kernel32.NewProc("GlobalSize")
	globalLock   = kernel32.NewProc("GlobalLock")
	globalUnlock = kernel32.NewProc("GlobalUnlock")
	getObject    = gdi32.NewProc("GetObjectW")
	getDIBits    = gdi32.NewProc("GetDIBits")
	dragFile     = windows.NewLazySystemDLL("shell32.dll").NewProc("DragQueryFileW")
)

const (
	cfBitmap           = 2
	cfUnicodeText      = 13
	cfHDrop            = 15
	maxClipboardPixels = 24 * 1024 * 1024
)

// Keep OpenClipboard, GetClipboardData, and CloseClipboard on the same thread.
func withClipboard(read func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for i := 0; i < 12; i++ {
		if ok, _, _ := openClip.Call(0); ok != 0 {
			defer closeClip.Call()
			return read()
		}
		time.Sleep(15 * time.Millisecond)
	}
	return errors.New("clipboard is busy; try pasting again")
}

func available(format uintptr) bool {
	ok, _, _ := hasFormat.Call(format)
	return ok != 0
}

// Clipboard reads Explorer's multi-selection, the original PNG supplied by
// browsers/snipping tools, or a GDI bitmap (also synthesized from DIB/DIBV5).
// The clipboard is closed before reading files or encoding pixels.
func Clipboard() ([]Image, error) {
	var paths []string
	var raw []byte
	var pixels *image.NRGBA
	err := withClipboard(func() error {
		var err error
		if available(cfHDrop) {
			paths, err = clipboardFiles()
			return err
		}
		for _, name := range []string{"PNG", "image/png"} {
			wide, _ := windows.UTF16PtrFromString(name)
			format, _, _ := regFormat.Call(uintptr(unsafe.Pointer(wide)))
			if format != 0 && available(format) {
				raw, err = readMemory(format, 20<<20)
				if err == nil {
					return nil
				}
			}
		}
		// Some screenshot tools publish packed DIBs without a PNG or HBITMAP.
		for _, format := range []uintptr{17, 8} {
			if !available(format) {
				continue
			}
			var data []byte
			data, err = readMemory(format, 4*maxClipboardPixels+64<<10)
			if err == nil {
				pixels, err = decodeDIB(data)
				if err == nil {
					return nil
				}
			}
		}
		if available(cfBitmap) {
			pixels, err = clipboardBitmap()
			return err
		}
		if err != nil {
			return err
		}
		return ErrNoImage
	})
	if err != nil {
		return nil, err
	}
	if paths != nil {
		return ReadFiles(paths)
	}
	if raw != nil && len(raw) <= maxFile {
		img, err := FromBytes("screenshot.png", raw)
		if err != nil {
			return nil, err
		}
		return []Image{img}, nil
	}
	var screenshot image.Image
	if raw != nil {
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		if err := bitmapSize(cfg.Width, cfg.Height); err != nil {
			return nil, err
		}
		screenshot, err = png.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
	} else {
		screenshot = pixels
	}
	img, err := encodeScreenshot(screenshot)
	if err != nil {
		return nil, err
	}
	return []Image{img}, nil
}

func clipboardFiles() ([]string, error) {
	handle, _, err := getData.Call(cfHDrop)
	if handle == 0 {
		return nil, fmt.Errorf("read copied files: %w", err)
	}
	return dropPaths(handle)
}

func dropPaths(handle uintptr) ([]string, error) {
	count, _, _ := dragFile.Call(handle, 0xffffffff, 0, 0)
	if count == 0 || count > maxFiles {
		return nil, fmt.Errorf("copy between 1 and %d image files", maxFiles)
	}
	paths := make([]string, 0, count)
	for i := uintptr(0); i < count; i++ {
		length, _, _ := dragFile.Call(handle, i, 0, 0)
		if length == 0 || length > 32767 {
			return nil, errors.New("invalid file path on clipboard")
		}
		buffer := make([]uint16, length+1)
		n, _, _ := dragFile.Call(handle, i, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
		if n != length {
			return nil, errors.New("could not read copied file path")
		}
		paths = append(paths, windows.UTF16ToString(buffer))
	}
	return paths, nil
}

func readMemory(format, limit uintptr) ([]byte, error) {
	handle, _, err := getData.Call(format)
	if handle == 0 {
		return nil, fmt.Errorf("read clipboard data: %w", err)
	}
	size, _, _ := globalSize.Call(handle)
	if size == 0 || size > limit {
		return nil, errors.New("clipboard data is empty or too large")
	}
	pointer, _, err := globalLock.Call(handle)
	if pointer == 0 {
		return nil, fmt.Errorf("lock clipboard data: %w", err)
	}
	defer globalUnlock.Call(handle)
	data := make([]byte, size)
	err = windows.ReadProcessMemory(windows.CurrentProcess(), pointer, &data[0], size, nil)
	if err != nil {
		return nil, fmt.Errorf("copy clipboard data: %w", err)
	}
	return data, nil
}

func ClipboardText() (string, error) {
	var text string
	err := withClipboard(func() error {
		if !available(cfUnicodeText) {
			return errors.New("clipboard has no text or image")
		}
		data, err := readMemory(cfUnicodeText, 2<<20)
		if err != nil {
			return err
		}
		var units []uint16
		for len(data) >= 2 {
			unit := binary.LittleEndian.Uint16(data)
			if unit == 0 {
				break
			}
			units = append(units, unit)
			data = data[2:]
		}
		text = string(utf16.Decode(units))
		return nil
	})
	return text, err
}

func bitmapSize(w, h int) error {
	if w <= 0 || h <= 0 || w > maxSide || h > maxSide || w*h > maxClipboardPixels {
		return errors.New("clipboard image is too large; copy a smaller region")
	}
	return nil
}

func clipboardBitmap() (*image.NRGBA, error) {
	handle, _, err := getData.Call(cfBitmap)
	if handle == 0 {
		return nil, fmt.Errorf("read clipboard bitmap: %w", err)
	}
	return bitmapPixels(handle)
}

// GDI converts paletted, 16-, 24-, and 32-bit device bitmaps into the same
// top-down BGRX layout. The fourth byte of BI_RGB is reserved, not alpha.
func bitmapPixels(handle uintptr) (*image.NRGBA, error) {
	var bitmap struct {
		Kind, Width, Height, WidthBytes int32
		Planes, BitsPixel               uint16
		Bits                            uintptr
	}
	if n, _, err := getObject.Call(handle, unsafe.Sizeof(bitmap), uintptr(unsafe.Pointer(&bitmap))); n == 0 {
		return nil, fmt.Errorf("read bitmap dimensions: %w", err)
	}
	w, h := int(bitmap.Width), int(bitmap.Height)
	if err := bitmapSize(w, h); err != nil {
		return nil, err
	}
	dc, _, err := getDC.Call(0)
	if dc == 0 {
		return nil, fmt.Errorf("open display context: %w", err)
	}
	defer releaseDC.Call(0, dc)
	var info [44]byte // BITMAPINFOHEADER and first RGBQUAD
	binary.LittleEndian.PutUint32(info[:], 40)
	binary.LittleEndian.PutUint32(info[4:], uint32(w))
	binary.LittleEndian.PutUint32(info[8:], uint32(-h))
	binary.LittleEndian.PutUint16(info[12:], 1)
	binary.LittleEndian.PutUint16(info[14:], 32)
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	rows, _, err := getDIBits.Call(dc, handle, 0, uintptr(h), uintptr(unsafe.Pointer(&img.Pix[0])), uintptr(unsafe.Pointer(&info[0])), 0)
	if rows != uintptr(h) {
		return nil, fmt.Errorf("read bitmap pixels: %w", err)
	}
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+2] = img.Pix[i+2], img.Pix[i]
		img.Pix[i+3] = 255
	}
	return img, nil
}
