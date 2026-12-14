//go:build linux

package hal

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// _IOC(_IOC_READ, 'E', nr, len)
func eviocRead(nr, length int) uintptr {
	return uintptr(2)<<30 | uintptr(length)<<16 | uintptr('E')<<8 | uintptr(nr)
}

func hasBit(bits []byte, n int) bool { return n/8 < len(bits) && bits[n/8]&(1<<(n%8)) != 0 }

type evdevDevice struct {
	f     *os.File
	stats DeviceStats // the fixed part
	trace *EventTrace
	grab  string
}

// EvdevInput reads every usable /dev/input/event* device.
type EvdevInput struct {
	ch     chan InputEvent
	mu     sync.Mutex // devices' grab state and closed
	devs   []*evdevDevice
	closed bool
	done   chan struct{}
	once   sync.Once
	Found  []string // description of the devices in use
}

// EVIOCGRAB: any argument but zero takes the device.
var eviocGrab = uintptr(1<<30 | 4<<16 | 'E'<<8 | 0x90)

func grabFd(fd uintptr) error {
	one := int32(1)
	return ioctl(fd, eviocGrab, unsafe.Pointer(&one))
}

// OpenInput discovers touch screens and key devices.
//
//	INPUT_DEVICES   comma separated list (default: scan /dev/input/event*)
//	TOUCH_SWAP_XY, TOUCH_MIRROR_X, TOUCH_MIRROR_Y   orientation fixes
//	INPUT_GRAB      1 = grab devices so no other program sees the events
//	KEYS_NEXT, KEYS_PREV, KEYS_POWER, KEYS_HOME     key code lists
//
// A device that another program has grabbed delivers nothing to this one.
// That is reported ("grab=busy") and, with INPUT_GRAB, the grab is tried
// again until the other program lets go.
func OpenInput(c Config, physW, physH int) (*EvdevInput, error) {
	var paths []string
	if list := c.Get("INPUT_DEVICES", ""); list != "" {
		for _, p := range strings.Split(list, ",") {
			paths = append(paths, strings.TrimSpace(p))
		}
	} else {
		paths, _ = filepath.Glob(c.Get("INPUT_GLOB", "/dev/input/event*"))
		sort.Strings(paths)
	}
	in := &EvdevInput{ch: make(chan InputEvent, 256), done: make(chan struct{})}
	keys := ParseKeyMap(c)
	wantGrab := c.Bool("INPUT_GRAB", false)
	for _, p := range paths {
		f, err := os.OpenFile(p, os.O_RDONLY, 0)
		if err != nil {
			continue
		}
		evBits := make([]byte, 4)
		if ioctl(f.Fd(), eviocRead(0x20, len(evBits)), unsafe.Pointer(&evBits[0])) != nil {
			f.Close()
			continue
		}
		absBits := make([]byte, 8)
		_ = ioctl(f.Fd(), eviocRead(0x20+evAbs, len(absBits)), unsafe.Pointer(&absBits[0]))
		keyBits := make([]byte, 96)
		_ = ioctl(f.Fd(), eviocRead(0x20+evKey, len(keyBits)), unsafe.Pointer(&keyBits[0]))

		dev := &evdevDevice{f: f, trace: &EventTrace{}, grab: "off"}
		parser := &EvdevParser{EventSize: int(2*unsafe.Sizeof(uintptr(0))) + 8, Keys: keys, Trace: dev.trace}
		isTouch := hasBit(evBits, evAbs) && (hasBit(absBits, absMTPositionX) || (hasBit(absBits, absX) && hasBit(keyBits, btnTouch)))
		isKeys := false
		for code := range keys {
			if hasBit(keyBits, int(code)) {
				isKeys = true
			}
		}
		if !isTouch && !isKeys {
			f.Close()
			continue
		}
		name := make([]byte, 80)
		if ioctl(f.Fd(), eviocRead(0x06, len(name)), unsafe.Pointer(&name[0])) == nil { // EVIOCGNAME
			dev.stats.Name = strings.TrimRight(string(name), "\x00")
		}
		dev.stats.Path, dev.stats.Touch, dev.stats.Keys = p, isTouch, isKeys
		if isTouch {
			ax, ay := absMTPositionX, absMTPositionY
			if !hasBit(absBits, absMTPositionX) {
				ax, ay = absX, absY
			}
			rangeOf := func(axis int) (int, int) {
				info := make([]byte, 24) // struct input_absinfo
				if ioctl(f.Fd(), eviocRead(0x40+axis, len(info)), unsafe.Pointer(&info[0])) != nil {
					return 0, 0
				}
				return int(int32(binary.LittleEndian.Uint32(info[4:]))), int(int32(binary.LittleEndian.Uint32(info[8:])))
			}
			cal := TouchCalib{PhysW: physW, PhysH: physH, SwapXY: c.Bool("TOUCH_SWAP_XY", false), MirrorX: c.Bool("TOUCH_MIRROR_X", false), MirrorY: c.Bool("TOUCH_MIRROR_Y", false)}
			cal.MinX, cal.MaxX = rangeOf(ax)
			cal.MinY, cal.MaxY = rangeOf(ay)
			parser.Calib = cal
			dev.stats.RangeX, dev.stats.RangeY = [2]int{cal.MinX, cal.MaxX}, [2]int{cal.MinY, cal.MaxY}
		}
		if wantGrab {
			if grabFd(f.Fd()) == nil {
				dev.grab = "held"
			} else {
				dev.grab = "busy"
			}
		}
		in.devs = append(in.devs, dev)
		in.Found = append(in.Found, fmt.Sprintf("%s %q (touch=%v keys=%v grab=%s)", p, dev.stats.Name, isTouch, isKeys, dev.grab))
		go func(f *os.File) { _ = parser.Run(f, in.ch) }(f)
	}
	if len(in.devs) == 0 {
		return nil, fmt.Errorf("no touch or key input device found among %d candidates", len(paths))
	}
	if wantGrab {
		go in.regrab()
	}
	return in, nil
}

// regrab keeps asking for the devices another program held when they were
// opened. While that program holds them no event arrives here at all.
func (in *EvdevInput) regrab() {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-in.done:
			return
		case <-tick.C:
		}
		in.mu.Lock()
		if in.closed {
			in.mu.Unlock()
			return
		}
		for _, d := range in.devs {
			if d.grab == "busy" && grabFd(d.f.Fd()) == nil {
				d.grab = "held"
			}
		}
		in.mu.Unlock()
	}
}

// Diag describes the devices: what they are, who holds them, how many raw
// events arrived and the newest of them.
func (in *EvdevInput) Diag() []DeviceStats {
	in.mu.Lock()
	defer in.mu.Unlock()
	out := make([]DeviceStats, 0, len(in.devs))
	for _, d := range in.devs {
		st := d.stats
		st.Grab = d.grab
		st.RawEvents, st.Emitted, st.Last = d.trace.Snapshot()
		out = append(out, st)
	}
	return out
}

func (in *EvdevInput) Events() <-chan InputEvent { return in.ch }

func (in *EvdevInput) Close() error {
	in.once.Do(func() {
		close(in.done)
		in.mu.Lock()
		in.closed = true
		for _, d := range in.devs {
			d.f.Close()
		}
		in.mu.Unlock()
	})
	return nil
}

// OpenRealInput opens the device's input.
func OpenRealInput(c Config, physW, physH int) (Input, []string, error) {
	in, err := OpenInput(c, physW, physH)
	if err != nil {
		return nil, nil, err
	}
	return in, in.Found, nil
}
