package core

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"io"
	"os"
	"strings"
)

// The reading order of a picture (a long scroll in 字帖 or 素描): where it
// starts and which way the page keys move along it. The dashboard on the
// Mac writes it into the file itself, so that it travels with the picture
// through renames, moves and syncs:
//
//   - JPEG: a comment segment (COM) "ReaderOS-Order: rtl" after the start marker;
//   - PNG: a tEXt chunk with the keyword "ReaderOS-Order" after the header.
//
// Decoders ignore both.
const (
	OrderLTR = "ltr" // left to right: starts at the left edge
	OrderRTL = "rtl" // right to left: starts at the right edge
	OrderTTB = "ttb" // top to bottom: starts at the top
	OrderBTT = "btt" // bottom to top: starts at the bottom
)

// PictureOrderKey is the name the order is stored under.
const PictureOrderKey = "ReaderOS-Order"

// ValidOrder reports whether s is one of the four reading orders.
func ValidOrder(s string) bool {
	switch s {
	case OrderLTR, OrderRTL, OrderTTB, OrderBTT:
		return true
	}
	return false
}

// pictureHead is how much of a file is read to find the order: both
// places come before the picture data.
const pictureHead = 256 << 10

// PictureOrder returns the reading order stored in a picture file, or ""
// when it has none (or the file cannot be read).
func PictureOrder(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	head := make([]byte, pictureHead)
	n, _ := io.ReadFull(f, head)
	return PictureOrderOf(head[:n])
}

// PictureOrderOf finds the reading order in the first bytes of a picture.
func PictureOrderOf(b []byte) string {
	var v string
	switch {
	case bytes.HasPrefix(b, []byte{0xFF, 0xD8}):
		v = jpegOrder(b)
	case bytes.HasPrefix(b, pngSignature):
		v = pngOrder(b)
	}
	if ValidOrder(v) {
		return v
	}
	return ""
}

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}

func jpegOrder(b []byte) string {
	prefix := PictureOrderKey + ":"
	i := 2
	for i+4 <= len(b) {
		if b[i] != 0xFF {
			return ""
		}
		m := b[i+1]
		if m == 0xFF { // fill byte
			i++
			continue
		}
		if m == 0xDA || m == 0xD9 { // start of scan, end of image
			return ""
		}
		if m >= 0xD0 && m <= 0xD7 || m == 0x01 { // markers without length
			i += 2
			continue
		}
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		if n < 2 || i+2+n > len(b) {
			return ""
		}
		if m == 0xFE {
			s := string(b[i+4 : i+2+n])
			if strings.HasPrefix(s, prefix) {
				return strings.TrimSpace(s[len(prefix):])
			}
		}
		i += 2 + n
	}
	return ""
}

func pngOrder(b []byte) string {
	i := len(pngSignature)
	for i+8 <= len(b) {
		n := int(binary.BigEndian.Uint32(b[i:]))
		typ := string(b[i+4 : i+8])
		if typ == "IDAT" || typ == "IEND" || n < 0 || i+12+n > len(b) {
			return ""
		}
		if typ == "tEXt" {
			data := b[i+8 : i+8+n]
			if k := bytes.IndexByte(data, 0); k >= 0 && string(data[:k]) == PictureOrderKey {
				return strings.TrimSpace(string(data[k+1:]))
			}
		}
		i += 12 + n
	}
	return ""
}

// WithPictureOrder returns the picture b with its reading order set to order
// ("" removes it). Only the stored order changes; the picture data is copied
// as it is. It returns b unchanged and false when b is not a JPEG or PNG.
func WithPictureOrder(b []byte, order string) ([]byte, bool) {
	if order != "" && !ValidOrder(order) {
		return b, false
	}
	switch {
	case bytes.HasPrefix(b, []byte{0xFF, 0xD8}):
		return jpegWithOrder(b, order)
	case bytes.HasPrefix(b, pngSignature):
		return pngWithOrder(b, order)
	}
	return b, false
}

func jpegWithOrder(b []byte, order string) ([]byte, bool) {
	prefix := PictureOrderKey + ":"
	out := append([]byte{}, b[:2]...)
	if order != "" {
		text := prefix + " " + order
		out = append(out, 0xFF, 0xFE, 0, 0)
		binary.BigEndian.PutUint16(out[len(out)-2:], uint16(2+len(text)))
		out = append(out, text...)
	}
	i := 2
	for i+4 <= len(b) {
		if b[i] != 0xFF {
			break
		}
		m := b[i+1]
		if m == 0xFF {
			out = append(out, b[i])
			i++
			continue
		}
		if m == 0xDA || m == 0xD9 {
			break
		}
		if m >= 0xD0 && m <= 0xD7 || m == 0x01 {
			out = append(out, b[i:i+2]...)
			i += 2
			continue
		}
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		if n < 2 || i+2+n > len(b) {
			return b, false
		}
		if !(m == 0xFE && strings.HasPrefix(string(b[i+4:i+2+n]), prefix)) {
			out = append(out, b[i:i+2+n]...)
		}
		i += 2 + n
	}
	return append(out, b[i:]...), true
}

func pngWithOrder(b []byte, order string) ([]byte, bool) {
	out := append([]byte{}, pngSignature...)
	i := len(pngSignature)
	added := order == ""
	for i+12 <= len(b) {
		n := int(binary.BigEndian.Uint32(b[i:]))
		if n < 0 || i+12+n > len(b) {
			return b, false
		}
		typ := string(b[i+4 : i+8])
		chunk := b[i : i+12+n]
		skip := false
		if typ == "tEXt" {
			data := b[i+8 : i+8+n]
			k := bytes.IndexByte(data, 0)
			skip = k >= 0 && string(data[:k]) == PictureOrderKey
		}
		if !skip {
			out = append(out, chunk...)
		}
		i += 12 + n
		if typ == "IHDR" && !added {
			data := append([]byte(PictureOrderKey+"\x00"), order...)
			c := make([]byte, 8, 12+len(data))
			binary.BigEndian.PutUint32(c, uint32(len(data)))
			copy(c[4:], "tEXt")
			c = append(c, data...)
			c = binary.BigEndian.AppendUint32(c, crc32.ChecksumIEEE(c[4:]))
			out = append(out, c...)
			added = true
		}
		if typ == "IEND" {
			break
		}
	}
	if !added {
		return b, false
	}
	return append(out, b[i:]...), true
}
