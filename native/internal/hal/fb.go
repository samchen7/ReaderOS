package hal

import (
	"encoding/binary"
	"fmt"
	"image"
)

// FBFormat describes the memory layout of a Linux framebuffer.
type FBFormat struct {
	W, H   int // visible resolution
	Stride int // bytes per line (may include padding)
	BPP    int // 8 (gray), 16 (RGB565) or 32 (XRGB)
	Invert bool
}

// BlitToFB copies region r of a logical gray image into framebuffer memory,
// rotating by rot degrees. It returns the physical rectangle that changed.
func BlitToFB(dst []byte, f FBFormat, img *image.Gray, r image.Rectangle, rot int) (image.Rectangle, error) {
	return blitToFB(dst, f, img, r, rot, false)
}

// BlitMonoToFB is BlitToFB with every pixel turned into black or white. The
// fast e-ink waveforms only know these two: a gray pixel in the frame buffer
// would be left as it was on the panel while the controller books it as
// drawn, and later updates would no longer repair it.
func BlitMonoToFB(dst []byte, f FBFormat, img *image.Gray, r image.Rectangle, rot int) (image.Rectangle, error) {
	return blitToFB(dst, f, img, r, rot, true)
}

func blitToFB(dst []byte, f FBFormat, img *image.Gray, r image.Rectangle, rot int, mono bool) (image.Rectangle, error) {
	rot = ((rot % 360) + 360) % 360
	lw, lh := LogicalSize(f.W, f.H, rot)
	if img.Rect.Dx() != lw || img.Rect.Dy() != lh {
		return image.Rectangle{}, fmt.Errorf("image is %dx%d, display wants %dx%d", img.Rect.Dx(), img.Rect.Dy(), lw, lh)
	}
	r = r.Intersect(image.Rect(0, 0, lw, lh))
	if r.Empty() {
		return image.Rectangle{}, nil
	}
	p := ToPhysical(r, f.W, f.H, rot)
	bytesPP := f.BPP / 8
	if bytesPP != 1 && bytesPP != 2 && bytesPP != 4 {
		return image.Rectangle{}, fmt.Errorf("unsupported framebuffer depth: %d bpp", f.BPP)
	}
	if need := (p.Max.Y-1)*f.Stride + p.Max.X*bytesPP; need > len(dst) {
		return image.Rectangle{}, fmt.Errorf("framebuffer too small: need %d bytes, have %d", need, len(dst))
	}
	for py := p.Min.Y; py < p.Max.Y; py++ {
		row := dst[py*f.Stride:]
		for px := p.Min.X; px < p.Max.X; px++ {
			lx, ly := Transform(px, py, f.W, f.H, rot)
			v := img.Pix[ly*img.Stride+lx]
			if mono {
				if v >= 0x80 {
					v = 0xFF
				} else {
					v = 0
				}
			}
			if f.Invert {
				v = 255 - v
			}
			switch bytesPP {
			case 1:
				row[px] = v
			case 2:
				c := uint16(v>>3)<<11 | uint16(v>>2)<<5 | uint16(v>>3)
				row[px*2], row[px*2+1] = byte(c), byte(c>>8)
			default:
				o := px * 4
				row[o], row[o+1], row[o+2], row[o+3] = v, v, v, 0xFF
			}
		}
	}
	return p, nil
}

// ---- NXP / Freescale EPDC ("mxcfb") update requests -----------------------------
//
// E-ink panels driven by the i.MX EPDC need an explicit update request after
// the framebuffer memory changed. The request structure differs between
// kernel generations and vendors; the variants below cover mainline NXP
// kernels and the Kindle families. The ioctl number encodes the structure
// size, so a mismatch is rejected by the driver instead of misread.

// EPDC update modes and special values.
const (
	epdcUpdatePartial = 0
	epdcUpdateFull    = 1
	epdcTempAmbient   = 0x1000
	// WaveformAuto lets the driver pick the waveform from the pixel content.
	WaveformAuto = 257
)

// EPDCVariant is one layout of struct mxcfb_update_data.
type EPDCVariant struct {
	Name string
	Size int
	// Waveform ids for the ReaderOS refresh classes.
	WfFull, WfPartial, WfUI, WfFast int
	// Offsets of the optional fields (0 = not present).
	offTemp, offFlags, offDither, offQuant, offHistBW, offHistGray int
	histBW, histGray                                               int
}

// Known variants. Layouts follow the kernel headers (mxcfb.h) of each family:
//
//	rect{top,left,width,height} waveform_mode update_mode update_marker ...
//
// Waveforms. Page turns keep the REAGL waveform of the Kindle families. The
// interface uses the plain 16-level waveform (id 3 on every Kindle: GL16 or
// "GC16 fast"): REAGL is made for whole pages, and small interface updates
// that follow each other within the same second came out wrong with it on
// the Oasis 2 (parts of an update missing until the next one). Fast updates
// use DU (id 1), which takes a pixel from any gray level to black or white;
// A2 only works between pure black and white and left gray text standing.
var epdcVariants = map[string]EPDCVariant{
	// Kindle Oasis 2/3 ("zelda", i.MX7D): rect, wf, mode, marker, temp, flags,
	// dither_mode, quant_bit, alt_buffer_data(28), hist_bw, hist_gray, ts_pxp, ts_epdc.
	"kindle-zelda": {Name: "kindle-zelda", Size: 88, WfFull: 2, WfPartial: 4, WfUI: 3, WfFast: 1,
		offTemp: 28, offFlags: 32, offDither: 36, offQuant: 40, offHistBW: 72, offHistGray: 76, histBW: 1, histGray: 2},
	// Kindle PW4 / Basic 4 ("rex", i.MX6SLL): as zelda without the timestamps.
	"kindle-rex": {Name: "kindle-rex", Size: 80, WfFull: 2, WfPartial: 4, WfUI: 3, WfFast: 1,
		offTemp: 28, offFlags: 32, offDither: 36, offQuant: 40, offHistBW: 72, offHistGray: 76, histBW: 1, histGray: 2},
	// Kindle PW2/PW3/Voyage/Oasis 1 (i.MX6SL): rect, wf, mode, marker,
	// hist_bw, hist_gray, temp, flags, alt_buffer_data(28).
	"kindle-pw2": {Name: "kindle-pw2", Size: 72, WfFull: 2, WfPartial: 8, WfUI: 3, WfFast: 1,
		offHistBW: 28, offHistGray: 32, offTemp: 36, offFlags: 40, histBW: 1, histGray: 2},
	// Mainline NXP 4.x+: rect, wf, mode, marker, temp, flags, dither_mode,
	// quant_bit, alt_buffer_data(28).
	"nxp": {Name: "nxp", Size: 72, WfFull: 2, WfPartial: WaveformAuto, WfUI: WaveformAuto, WfFast: 1,
		offTemp: 28, offFlags: 32, offDither: 36, offQuant: 40},
	// Older NXP 3.x: rect, wf, mode, marker, temp, flags, alt_buffer_data(28).
	"nxp-legacy": {Name: "nxp-legacy", Size: 64, WfFull: 2, WfPartial: WaveformAuto, WfUI: WaveformAuto, WfFast: 1,
		offTemp: 28, offFlags: 32},
}

// EPDCVariantByName looks up a variant.
func EPDCVariantByName(name string) (EPDCVariant, bool) {
	v, ok := epdcVariants[name]
	return v, ok
}

// EPDCProbeOrder is the order in which variants are tried for a device family.
func EPDCProbeOrder(kindle bool) []string {
	if kindle {
		return []string{"kindle-zelda", "kindle-rex", "kindle-pw2"}
	}
	return []string{"nxp", "nxp-legacy"}
}

// Request returns the MXCFB_SEND_UPDATE ioctl number: _IOW('F', 0x2E, size).
func (v EPDCVariant) Request() uintptr {
	return uintptr(1<<30 | v.Size<<16 | 'F'<<8 | 0x2E)
}

// Encode builds the update request for a physical rectangle.
func (v EPDCVariant) Encode(r image.Rectangle, mode RefreshMode, marker uint32) []byte {
	b := make([]byte, v.Size)
	le := binary.LittleEndian
	le.PutUint32(b[0:], uint32(r.Min.Y)) // top
	le.PutUint32(b[4:], uint32(r.Min.X)) // left
	le.PutUint32(b[8:], uint32(r.Dx()))  // width
	le.PutUint32(b[12:], uint32(r.Dy())) // height
	wf, update := v.WfPartial, epdcUpdatePartial
	switch mode {
	case RefreshFull:
		wf, update = v.WfFull, epdcUpdateFull
	case RefreshUI:
		wf = v.WfUI
	case RefreshFast:
		wf = v.WfFast
	}
	le.PutUint32(b[16:], uint32(wf))
	le.PutUint32(b[20:], uint32(update))
	le.PutUint32(b[24:], marker)
	if v.offTemp > 0 {
		le.PutUint32(b[v.offTemp:], epdcTempAmbient)
	}
	if v.offHistBW > 0 {
		le.PutUint32(b[v.offHistBW:], uint32(v.histBW))
		le.PutUint32(b[v.offHistGray:], uint32(v.histGray))
	}
	return b
}

// fbVarInfo is the part of struct fb_var_screeninfo ReaderOS needs.
type fbVarInfo struct {
	XRes, YRes, BPP, Grayscale, Rotate uint32
}

func parseVarInfo(b []byte) fbVarInfo {
	le := binary.LittleEndian
	return fbVarInfo{XRes: le.Uint32(b[0:]), YRes: le.Uint32(b[4:]), BPP: le.Uint32(b[24:]), Grayscale: le.Uint32(b[28:]), Rotate: le.Uint32(b[136:])}
}

// parseFixInfo extracts smem_len and line_length from struct
// fb_fix_screeninfo; the offsets depend on the size of "unsigned long".
func parseFixInfo(b []byte, longSize int) (smemLen, lineLength uint32) {
	le := binary.LittleEndian
	smemLen = le.Uint32(b[16+longSize:])
	lineLength = le.Uint32(b[16+longSize+4*4+6+2:])
	return
}
