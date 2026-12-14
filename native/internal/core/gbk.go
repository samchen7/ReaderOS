package core

import (
	_ "embed"
	"strings"
	"unicode/utf8"
)

// GBK double-byte range covered by gbk.bin.
const (
	gbkLeadMin  = 0x81
	gbkLeadMax  = 0xFE
	gbkTrailMin = 0x40
	gbkTrailMax = 0xFE
	gbkTrails   = gbkTrailMax - gbkTrailMin + 1 // 191, the unused 0x7F slot included
)

// gbkTable maps GBK double-byte codes to Unicode: for lead 0x81..0xFE and
// trail 0x40..0xFE, in that order, one little-endian uint16 code point per
// pair, 0 when the pair is unmapped.
//
// Regenerate gbk.bin from this directory with:
//
//	python3 -c 'import struct
//	def cp(lead, trail):
//	    try:
//	        return ord(bytes([lead, trail]).decode("gbk"))
//	    except UnicodeDecodeError:
//	        return 0
//	open("gbk.bin", "wb").write(b"".join(struct.pack("<H", cp(l, t)) for l in range(0x81, 0xFF) for t in range(0x40, 0xFF)))'
//
//go:embed gbk.bin
var gbkTable []byte

// DecodeGBK converts GBK bytes to a UTF-8 string (invalid sequences become U+FFFD).
func DecodeGBK(b []byte) string {
	var sb strings.Builder
	sb.Grow(len(b) + len(b)/2) // two GBK bytes become three UTF-8 bytes
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c < 0x80 {
			sb.WriteByte(c)
			continue
		}
		r := utf8.RuneError
		if c >= gbkLeadMin && c <= gbkLeadMax && i+1 < len(b) {
			if t := b[i+1]; t >= gbkTrailMin && t <= gbkTrailMax {
				k := (int(c-gbkLeadMin)*gbkTrails + int(t-gbkTrailMin)) * 2
				if u := rune(gbkTable[k]) | rune(gbkTable[k+1])<<8; u != 0 {
					r = u
					i++
				} else if t >= 0x80 {
					// Unmapped pair: drop both bytes, but never swallow an ASCII byte.
					i++
				}
			}
		}
		sb.WriteRune(r)
	}
	return sb.String()
}
