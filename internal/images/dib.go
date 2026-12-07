package images

import (
	"encoding/binary"
	"errors"
	"image"
)

// A packed BI_RGB DIB starts with its header and optional colour table.
// Unusual pixel masks and palettes are converted by Windows via CF_BITMAP.
func decodeDIB(b []byte) (*image.NRGBA, error) {
	invalid := errors.New("unsupported clipboard bitmap layout")
	if len(b) < 40 {
		return nil, invalid
	}
	u32 := binary.LittleEndian.Uint32
	header := int(u32(b))
	if header != 40 && header != 52 && header != 56 && header != 108 && header != 124 {
		return nil, invalid
	}
	if header > len(b) || binary.LittleEndian.Uint16(b[12:]) != 1 || u32(b[16:]) != 0 {
		return nil, invalid
	}
	w, h := int(int32(u32(b[4:]))), int(int32(u32(b[8:])))
	topDown := h < 0
	if topDown {
		h = -h
	}
	if err := bitmapSize(w, h); err != nil {
		return nil, err
	}
	bits := int(binary.LittleEndian.Uint16(b[14:]))
	if bits != 24 && bits != 32 {
		return nil, invalid
	}
	if header == 124 && u32(b[116:]) != 0 {
		return nil, invalid
	}
	stride := (w*bits + 31) / 32 * 4
	offset := int64(header) + 4*int64(u32(b[32:]))
	if offset+int64(stride)*int64(h) > int64(len(b)) {
		return nil, invalid
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := y
		if !topDown {
			sy = h - 1 - y
		}
		src := b[int(offset)+sy*stride:]
		dst := img.Pix[y*img.Stride:]
		for x := 0; x < w; x++ {
			i := x * (bits / 8)
			j := x * 4
			dst[j], dst[j+1], dst[j+2], dst[j+3] = src[i+2], src[i+1], src[i], 255
		}
	}
	return img, nil
}
