package ui

import (
	"strings"
	"time"

	"readeros/internal/hal"
)

// Saving power while nobody reads.
//
// The front light is off while the device sleeps, and at its lowest step
// while the passcode is asked for: enough to find the keys in the dark. The
// reader's own level comes back with the unlocked screen. A lock screen that
// nobody answers goes back to sleep after lockIdle instead of the long idle
// time of an open book, and nothing is looked for or read in the library
// before the screen is unlocked.
//
// The level to go back to is written down (lightFile). The interface can be
// started again while the light is down (the boot gate does so shortly
// after every boot, and the lock screen is what is shown then): what the
// hardware reports at that start is the dimmed light, not the reader's.

const (
	lockLight = 1            // the light of the passcode screen
	lockIdle  = time.Minute  // an unanswered passcode screen goes back to sleep
	lightFile = "light.json" // the level to restore, while the light is down
	noDim     = -1           // dimFrom: the light is the reader's own
)

type dimmedLight struct {
	Restore int `json:"restore"`
}

// loadDim reads what an earlier run of the interface left: the light was
// down when it ended.
func (a *App) loadDim() {
	a.dimFrom = noDim
	if a.env.Data == nil {
		return
	}
	var d dimmedLight
	if found, err := a.env.Data.ReadJSON(lightFile, &d); found && err == nil && d.Restore >= 0 {
		a.dimFrom = d.Restore
	}
}

func (a *App) noteDim() {
	if a.env.Data == nil {
		return
	}
	if err := a.env.Data.WriteJSON(lightFile, &dimmedLight{Restore: a.dimFrom}); err != nil {
		a.logError("power", "cannot note the brightness to restore", "error", err.Error())
	}
}

func (a *App) forgetDim() {
	if a.env.Data == nil {
		return
	}
	a.env.Data.Remove(lightFile)
}

// lightRead reports whether a reading of the hardware includes the light.
func lightRead(s hal.Snapshot) bool {
	if s.FrontlightMax <= 0 {
		return false
	}
	for _, e := range s.Errors {
		if strings.HasPrefix(e, "frontlight") {
			return false
		}
	}
	return true
}

// syncLight brings the front light to what the screen calls for. It is
// called whenever that may have changed, and does nothing when it has not.
func (a *App) syncLight() {
	if a.env.HW == nil || a.poweringOff || a.hw.FrontlightMax <= 0 {
		return
	}
	want := noDim
	switch {
	case a.asleep:
		want = 0
	case a.lockShown():
		want = lockLight
	}
	if want == noDim {
		if a.dimFrom == noDim {
			return
		}
		level := a.dimFrom
		a.dimFrom = noDim
		a.forgetDim()
		a.lightTo(level)
		return
	}
	if a.dimFrom == noDim {
		if !a.lightKnown {
			return // not read yet (right after a boot): the next reading comes back here
		}
		a.dimFrom = a.hw.Frontlight
		a.noteDim()
	}
	a.lightTo(min(want, a.dimFrom)) // never brighter than the reader had it
}

// lightTo sets the front light without a word on the screen.
func (a *App) lightTo(level int) {
	level = min(a.hw.FrontlightMax, max(0, level))
	if level == a.hw.Frontlight && a.flBusy == 0 {
		return
	}
	a.hw.Frontlight = level
	a.flGen++
	a.flWant = level
	if a.flBusy == 0 {
		a.flSend()
	}
}

// sleepIfIdle puts the device to sleep for being left alone. The hardware
// is read once more first: whether a computer is attached may have changed
// since the last reading, which is long ago on a screen without a status
// bar, and a sleeping device drops the SSH session of that computer.
func (a *App) sleepIfIdle() {
	hw := a.env.HW
	if hw == nil {
		a.sleep()
		return
	}
	a.async(func() any {
		snap, err := hw.Snapshot()
		if err != nil {
			return err
		}
		return snap
	}, func(res any) {
		if snap, ok := res.(hal.Snapshot); ok {
			a.hw.USB = snap.USB
		}
		if a.idleSleepDue(time.Now()) {
			a.logInfo("power", "idle, going to sleep", "locked", a.lockShown())
			a.sleep()
		}
	})
}
