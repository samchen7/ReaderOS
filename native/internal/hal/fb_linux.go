//go:build linux

package hal

import (
	"fmt"
	"image"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	fbioGetVScreenInfo = 0x4600
	fbioGetFScreenInfo = 0x4602
)

func ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

// FBDisplay drives a Linux framebuffer, with EPDC update requests when the
// panel is e-ink.
type FBDisplay struct {
	mu      sync.Mutex
	f       *os.File
	mem     []byte
	format  FBFormat
	rot     int
	variant *EPDCVariant
	order   []string
	marker  uint32
	info    DisplayInfo
}

// OpenFB opens the framebuffer device described by the configuration:
//
//	FB_DEVICE         /dev/fb0
//	DISPLAY_ROTATION  auto | 0 | 90 | 180 | 270 (logical portrait by default)
//	EPDC_VARIANT      auto | none | kindle-zelda | kindle-rex | kindle-pw2 | nxp | nxp-legacy
//	EPDC_WF_FULL, EPDC_WF_PARTIAL, EPDC_WF_UI, EPDC_WF_FAST   waveform id overrides
//	FB_INVERT         1 when the panel expects 0 = white
func OpenFB(c Config, kindle bool) (*FBDisplay, error) {
	dev := c.Get("FB_DEVICE", "/dev/fb0")
	f, err := os.OpenFile(dev, os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("open framebuffer: %w", err)
	}
	vbuf := make([]byte, 160)
	if err := ioctl(f.Fd(), fbioGetVScreenInfo, unsafe.Pointer(&vbuf[0])); err != nil {
		f.Close()
		return nil, fmt.Errorf("FBIOGET_VSCREENINFO: %w", err)
	}
	fbuf := make([]byte, 96)
	if err := ioctl(f.Fd(), fbioGetFScreenInfo, unsafe.Pointer(&fbuf[0])); err != nil {
		f.Close()
		return nil, fmt.Errorf("FBIOGET_FSCREENINFO: %w", err)
	}
	vi := parseVarInfo(vbuf)
	smem, line := parseFixInfo(fbuf, int(unsafe.Sizeof(uintptr(0))))
	if vi.XRes == 0 || vi.YRes == 0 || line == 0 || smem == 0 {
		f.Close()
		return nil, fmt.Errorf("framebuffer reports %dx%d, line %d, memory %d", vi.XRes, vi.YRes, line, smem)
	}
	mem, err := syscall.Mmap(int(f.Fd()), 0, int(smem), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("mmap framebuffer: %w", err)
	}
	d := &FBDisplay{f: f, mem: mem, format: FBFormat{W: int(vi.XRes), H: int(vi.YRes), Stride: int(line), BPP: int(vi.BPP), Invert: c.Bool("FB_INVERT", false)}}
	switch c.Get("DISPLAY_ROTATION", "auto") {
	case "90":
		d.rot = 90
	case "180":
		d.rot = 180
	case "270":
		d.rot = 270
	case "0":
		d.rot = 0
	default: // auto: logical portrait
		if d.format.W > d.format.H {
			d.rot = 90
		}
	}
	switch name := c.Get("EPDC_VARIANT", "auto"); name {
	case "none":
	case "auto":
		d.order = EPDCProbeOrder(kindle)
	default:
		if _, ok := EPDCVariantByName(name); !ok {
			d.Close()
			return nil, fmt.Errorf("unknown EPDC_VARIANT %q", name)
		}
		d.order = []string{name}
	}
	d.info = DisplayInfo{Backend: "fbdev", PhysW: d.format.W, PhysH: d.format.H, BitsPerPixel: d.format.BPP}
	d.cfg(c)
	return d, nil
}

var wfOverride struct{ full, partial, ui, fast int }

func (d *FBDisplay) cfg(c Config) {
	wfOverride.full, wfOverride.partial, wfOverride.fast = c.Int("EPDC_WF_FULL", -1), c.Int("EPDC_WF_PARTIAL", -1), c.Int("EPDC_WF_FAST", -1)
	wfOverride.ui = c.Int("EPDC_WF_UI", -1)
}

func applyOverrides(v EPDCVariant) EPDCVariant {
	if wfOverride.full >= 0 {
		v.WfFull = wfOverride.full
	}
	if wfOverride.partial >= 0 {
		v.WfPartial = wfOverride.partial
	}
	if wfOverride.ui >= 0 {
		v.WfUI = wfOverride.ui
	}
	if wfOverride.fast >= 0 {
		v.WfFast = wfOverride.fast
	}
	return v
}

func (d *FBDisplay) Size() (int, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return LogicalSize(d.format.W, d.format.H, d.rot)
}

func (d *FBDisplay) Rotation() int { d.mu.Lock(); defer d.mu.Unlock(); return d.rot }

func (d *FBDisplay) SetRotation(deg int) error {
	if deg%90 != 0 {
		return fmt.Errorf("rotation must be a multiple of 90")
	}
	d.mu.Lock()
	d.rot = ((deg % 360) + 360) % 360
	d.mu.Unlock()
	return nil
}

// sendUpdate asks the EPDC to refresh a physical rectangle. On the first call
// the variants are probed in order; a driver that knows none of them is
// treated as a plain (self-refreshing) framebuffer from then on. Once a
// variant is known, a request the driver refuses is an error: the panel
// would silently keep its old content.
func (d *FBDisplay) sendUpdate(p image.Rectangle, mode RefreshMode) error {
	d.marker++
	if d.variant != nil {
		buf := d.variant.Encode(p, mode, d.marker)
		if err := ioctl(d.f.Fd(), d.variant.Request(), unsafe.Pointer(&buf[0])); err != nil {
			return fmt.Errorf("e-ink update refused (%s, %v): %w", mode, p, err)
		}
		return nil
	}
	for _, name := range d.order {
		v, _ := EPDCVariantByName(name)
		v = applyOverrides(v)
		buf := v.Encode(p, mode, d.marker)
		if err := ioctl(d.f.Fd(), v.Request(), unsafe.Pointer(&buf[0])); err == nil {
			d.variant = &v
			d.info.Backend = "mxcfb-" + v.Name
			return nil
		}
	}
	d.order = nil // nothing matched: plain framebuffer
	return nil
}

func (d *FBDisplay) Present(img *image.Gray, r image.Rectangle, mode RefreshMode) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	epdc := d.variant != nil || len(d.order) > 0
	// see BlitMonoToFB: the fast waveform gets black and white only
	p, err := blitToFB(d.mem, d.format, img, r, d.rot, epdc && mode == RefreshFast)
	if err != nil || p.Empty() {
		return err
	}
	switch mode {
	case RefreshFull:
		d.info.UpdatesFull++
	case RefreshPartial:
		d.info.UpdatesPartial++
	case RefreshUI:
		d.info.UpdatesUI++
	default:
		d.info.UpdatesFast++
	}
	if epdc {
		t0 := time.Now()
		err := d.sendUpdate(p, mode)
		d.info.UpdateMsLast = int(time.Since(t0).Milliseconds())
		d.info.UpdateMsMax = max(d.info.UpdateMsMax, d.info.UpdateMsLast)
		return err
	}
	return nil
}

func (d *FBDisplay) Info() DisplayInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	i := d.info
	i.Rotation = d.rot
	return i
}

func (d *FBDisplay) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.mem != nil {
		_ = syscall.Munmap(d.mem)
		d.mem = nil
	}
	return d.f.Close()
}

// OpenDisplay opens the real display.
func OpenDisplay(c Config, kindle bool) (Display, error) { return OpenFB(c, kindle) }
