package hal

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PowerdFrontlight sets the front light of a Kindle through the device's own
// power daemon (lipc, com.lab126.powerd), in the daemon's own levels.
//
// Writing the raw value into /sys/class/backlight behind the daemon's back
// does not work on these devices, for two reasons that were both seen on an
// Oasis 2:
//
//   - The levels are not linear. The daemon's 24 levels end at a raw value
//     of about 1450 of 4095 (level 12 is raw 68): a linear scale puts 16 of
//     the daemon's levels into its first step and drives the LEDs far above
//     anything the device itself ever asks for.
//   - The daemon adapts the light to the room ("flAuto") and writes its own
//     value whenever the light sensor reports a change. Two masters of one
//     light: what was set by hand does not stay.
//
// So the daemon is asked. A level set by hand switches its adaptation off
// first: a bar that is set to 10 has to stay at 10.
type PowerdFrontlight struct {
	GetCmd string // %s = property
	SetCmd string // %s = property, %d = value
	Levels int    // used until the daemon has told its own number

	mu  sync.Mutex
	max int
}

// NewPowerdFrontlight is the front light of a Kindle.
//
//	FRONTLIGHT_POWERD_GET  command that prints a property (default: lipc-get-prop com.lab126.powerd %s)
//	FRONTLIGHT_POWERD_SET  command that sets one (default: lipc-set-prop com.lab126.powerd %s %d)
func NewPowerdFrontlight(c Config) *PowerdFrontlight {
	return &PowerdFrontlight{
		GetCmd: c.Get("FRONTLIGHT_POWERD_GET", "lipc-get-prop com.lab126.powerd %s"),
		SetCmd: c.Get("FRONTLIGHT_POWERD_SET", "lipc-set-prop com.lab126.powerd %s %d"),
		Levels: c.Int("FRONTLIGHT_LEVELS", 24),
	}
}

func (f *PowerdFrontlight) get(prop string) (int, error) {
	out, err := run(fmt.Sprintf(f.GetCmd, prop), 5*time.Second)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("frontlight: %s is %q", prop, strings.TrimSpace(out))
	}
	return n, nil
}

func (f *PowerdFrontlight) set(prop string, v int) error {
	_, err := run(fmt.Sprintf(f.SetCmd, prop, v), 5*time.Second)
	return err
}

// Max is the daemon's number of levels. The daemon does not answer in the
// first seconds after a boot: until it does, the configured number stands.
func (f *PowerdFrontlight) Max() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.max == 0 {
		if n, err := f.get("flMaxIntensity"); err == nil && n > 0 {
			f.max = n
		}
	}
	if f.max > 0 {
		return f.max
	}
	return f.Levels
}

func (f *PowerdFrontlight) Get() (int, error) { return f.get("flIntensity") }

func (f *PowerdFrontlight) Set(level int) error {
	level = min(f.Max(), max(0, level))
	// Setting the level it already has changes nothing, not even the
	// adaptation (the self-test sets the light to the level it read).
	if now, err := f.get("flIntensity"); err == nil && now == level {
		return nil
	}
	if auto, err := f.get("flAuto"); err == nil && auto != 0 {
		if err := f.set("flAuto", 0); err != nil {
			return err
		}
	}
	return f.set("flIntensity", level)
}
