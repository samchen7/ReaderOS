package hal

import (
	"encoding/binary"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Linux input event constants (linux/input-event-codes.h).
const (
	evSyn = 0x00
	evKey = 0x01
	evAbs = 0x03

	synReport   = 0
	synMTReport = 2

	absX            = 0x00
	absY            = 0x01
	absMTSlot       = 0x2f
	absMTPositionX  = 0x35
	absMTPositionY  = 0x36
	absMTTrackingID = 0x39

	btnTouch      = 0x14a
	btnToolFinger = 0x145
)

// KeyMap translates Linux key codes to logical keys.
type KeyMap map[uint16]Key

// DefaultKeyMap covers the Kindle page-turn buttons and common generic keys.
func DefaultKeyMap() KeyMap {
	return KeyMap{
		109: KeyNext, // KEY_PAGEDOWN (Kindle Oasis / Voyage forward)
		104: KeyPrev, // KEY_PAGEUP
		106: KeyNext, // KEY_RIGHT
		105: KeyPrev, // KEY_LEFT
		407: KeyNext, // KEY_NEXT
		412: KeyPrev, // KEY_PREVIOUS
		116: KeyPower,
		102: KeyHome,
		158: KeyHome, // KEY_BACK
	}
}

// ParseKeyMap reads "KEYS_NEXT=109,106"-style settings on top of the defaults.
func ParseKeyMap(c Config) KeyMap {
	m := DefaultKeyMap()
	for name, key := range map[string]Key{"KEYS_NEXT": KeyNext, "KEYS_PREV": KeyPrev, "KEYS_POWER": KeyPower, "KEYS_HOME": KeyHome} {
		v := c.Get(name, "")
		if v == "" {
			continue
		}
		for code, k := range m { // an explicit list replaces the defaults for that key
			if k == key {
				delete(m, code)
			}
		}
		for _, part := range strings.Split(v, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(part)); err == nil && n > 0 {
				m[uint16(n)] = key
			}
		}
	}
	return m
}

// TouchCalib maps raw touch coordinates onto the physical panel.
type TouchCalib struct {
	MinX, MaxX, MinY, MaxY   int // raw axis ranges
	PhysW, PhysH             int
	SwapXY, MirrorX, MirrorY bool
}

// Apply converts raw coordinates to panel pixels.
func (t TouchCalib) Apply(x, y int) (int, int) {
	if t.SwapXY {
		x, y = y, x
	}
	scale := func(v, lo, hi, size int) int {
		if hi <= lo || size <= 0 {
			return v
		}
		p := (v - lo) * (size - 1) / (hi - lo)
		return min(size-1, max(0, p))
	}
	minX, maxX, minY, maxY := t.MinX, t.MaxX, t.MinY, t.MaxY
	if t.SwapXY {
		minX, maxX, minY, maxY = minY, maxY, minX, maxX
	}
	x, y = scale(x, minX, maxX, t.PhysW), scale(y, minY, maxY, t.PhysH)
	if t.MirrorX {
		x = t.PhysW - 1 - x
	}
	if t.MirrorY {
		y = t.PhysH - 1 - y
	}
	return x, y
}

// EventTrace counts the raw events of one device and keeps the newest ones:
// the facts that are needed when a device does not react on real hardware.
type EventTrace struct {
	mu      sync.Mutex
	raw     int64
	emitted int64
	ring    [64][3]int32
	n       int
}

func (t *EventTrace) add(typ, code uint16, value int32, emitted int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.ring[t.n%len(t.ring)] = [3]int32{int32(typ), int32(code), value}
	t.n++
	t.raw++
	t.emitted += int64(emitted)
	t.mu.Unlock()
}

// Snapshot returns the number of raw events read, the number of logical
// events made from them and the newest raw events as "type/code/value",
// oldest first.
func (t *EventTrace) Snapshot() (raw, emitted int64, last []string) {
	if t == nil {
		return 0, 0, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	count := min(t.n, len(t.ring))
	for i := t.n - count; i < t.n; i++ {
		e := t.ring[i%len(t.ring)]
		last = append(last, fmt.Sprintf("%d/%d/%d", e[0], e[1], e[2]))
	}
	return t.raw, t.emitted, last
}

// DeviceStats describes one input device in use.
type DeviceStats struct {
	Path  string `json:"path"`
	Name  string `json:"name,omitempty"`
	Touch bool   `json:"touch"`
	Keys  bool   `json:"keys"`
	// Grab is "off" (not asked for), "held" (only this program sees the
	// events) or "busy" (another program holds the device for itself: no
	// event reaches this program until that one ends).
	Grab      string   `json:"grab"`
	RangeX    [2]int   `json:"rangeX"`
	RangeY    [2]int   `json:"rangeY"`
	RawEvents int64    `json:"rawEvents"`
	Emitted   int64    `json:"emitted"`
	Last      []string `json:"last,omitempty"`
}

// InputDiag is implemented by inputs that can describe their devices.
type InputDiag interface {
	Diag() []DeviceStats
}

const maxSlots = 16

// EvdevParser turns a stream of struct input_event into InputEvents.
// It understands multi-touch protocol B (slots), protocol A and single-touch
// devices. The UI is single-touch: the first finger that comes down is
// followed until it lifts, whatever slot the driver gives it; the others are
// ignored.
type EvdevParser struct {
	EventSize int // 16 on 32-bit kernels, 24 on 64-bit
	Keys      KeyMap
	Calib     TouchCalib
	Trace     *EventTrace // optional

	slot          int
	pos           [maxSlots][2]int // last position per slot (the kernel only sends changes)
	active        int              // slot of the finger that is followed
	hasActive     bool
	touching      bool
	sawTrackID    bool
	sawMT         bool
	frameContacts int // protocol A: contacts already finished in this frame
	wasDown       bool
	lastX         int
	lastY         int
	dirty         bool
}

func (p *EvdevParser) curSlot() int { return min(maxSlots-1, max(0, p.slot)) }

// Feed consumes one raw event and returns zero or more logical events.
func (p *EvdevParser) Feed(typ, code uint16, value int32, now time.Time) []InputEvent {
	switch typ {
	case evAbs:
		switch code {
		case absMTSlot:
			p.slot = int(value)
		case absMTTrackingID:
			p.sawTrackID = true
			if value >= 0 {
				if !p.hasActive {
					p.hasActive, p.active, p.touching, p.dirty = true, p.curSlot(), true, true
				}
			} else if p.hasActive && p.curSlot() == p.active {
				p.hasActive, p.touching, p.dirty = false, false, true
			}
		case absMTPositionX, absMTPositionY:
			p.sawMT = true
			if p.frameContacts > 0 { // protocol A: only the first contact of a frame
				break
			}
			s := p.curSlot()
			p.pos[s][code-absMTPositionX] = int(value)
			if !p.sawTrackID || (p.hasActive && s == p.active) {
				p.dirty = true
			}
		case absX, absY:
			if !p.sawMT { // a multi-touch device may repeat its first contact here in another scale
				p.pos[0][code-absX], p.dirty = int(value), true
			}
		}
	case evKey:
		if code == btnTouch || code == btnToolFinger {
			if !p.sawTrackID { // protocol A / single touch: the button is the contact state
				p.touching = value != 0
				p.dirty = true
			}
			return nil
		}
		if k, ok := p.Keys[code]; ok && value != 2 { // 2 = autorepeat
			kind := KeyDown
			if value == 0 {
				kind = KeyUp
			}
			return []InputEvent{{Kind: kind, Key: k, Time: now}}
		}
	case evSyn:
		if code == synMTReport {
			p.frameContacts++
			return nil
		}
		if code != synReport {
			return nil
		}
		p.frameContacts = 0
		if !p.dirty {
			return nil
		}
		p.dirty = false
		cur := 0
		if p.sawTrackID {
			cur = p.active
		}
		x, y := p.Calib.Apply(p.pos[cur][0], p.pos[cur][1])
		switch {
		case p.touching && !p.wasDown:
			p.wasDown, p.lastX, p.lastY = true, x, y
			return []InputEvent{{Kind: TouchDown, X: x, Y: y, Time: now}}
		case p.touching && (x != p.lastX || y != p.lastY):
			p.lastX, p.lastY = x, y
			return []InputEvent{{Kind: TouchMove, X: x, Y: y, Time: now}}
		case !p.touching && p.wasDown:
			p.wasDown = false
			return []InputEvent{{Kind: TouchUp, X: p.lastX, Y: p.lastY, Time: now}}
		}
	}
	return nil
}

// Run reads events until the reader fails and sends them to out.
func (p *EvdevParser) Run(r io.Reader, out chan<- InputEvent) error {
	size := p.EventSize
	if size != 16 && size != 24 {
		size = 16
	}
	buf := make([]byte, size)
	for {
		if _, err := io.ReadFull(r, buf); err != nil {
			return err
		}
		body := buf[size-8:]
		typ := binary.LittleEndian.Uint16(body[0:])
		code := binary.LittleEndian.Uint16(body[2:])
		value := int32(binary.LittleEndian.Uint32(body[4:]))
		evs := p.Feed(typ, code, value, time.Now())
		p.Trace.add(typ, code, value, len(evs))
		for _, ev := range evs {
			out <- ev
		}
	}
}

// EncodeEvent builds a raw input_event (used by tests and by the simulator's
// virtual input device).
func EncodeEvent(size int, typ, code uint16, value int32) []byte {
	b := make([]byte, size)
	body := b[size-8:]
	binary.LittleEndian.PutUint16(body[0:], typ)
	binary.LittleEndian.PutUint16(body[2:], code)
	binary.LittleEndian.PutUint32(body[4:], uint32(value))
	return b
}
