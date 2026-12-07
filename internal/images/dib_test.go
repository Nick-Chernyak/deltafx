package images

import (
	"encoding/binary"
	"image/color"
	"testing"
)

func TestPackedDIB(t *testing.T) {
	data := make([]byte, 48)
	for _, p := range []struct {
		offset int
		value  uint32
	}{{0, 40}, {4, 1}, {8, 2}} {
		binary.LittleEndian.PutUint32(data[p.offset:], p.value)
	}
	binary.LittleEndian.PutUint16(data[12:], 1)
	binary.LittleEndian.PutUint16(data[14:], 24)
	copy(data[40:], []byte{255, 0, 0, 0, 0, 0, 255, 0})
	im, err := decodeDIB(data)
	if err != nil || im.NRGBAAt(0, 0) != (color.NRGBA{255, 0, 0, 255}) || im.NRGBAAt(0, 1) != (color.NRGBA{0, 0, 255, 255}) {
		t.Fatal(im, err)
	}
	if _, err := decodeDIB(data[:47]); err == nil {
		t.Fatal("truncated pixels")
	}
	binary.LittleEndian.PutUint32(data[8:], 0xfffffffe)
	top, err := decodeDIB(data)
	if err != nil || top.NRGBAAt(0, 0) != (color.NRGBA{0, 0, 255, 255}) {
		t.Fatal(top, err)
	}
}
