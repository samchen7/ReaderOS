package ui

import (
	"errors"
	"image"
	"time"

	"readeros/internal/core"
	"readeros/internal/hal"
)

// DirectHardware adapts a hal.System living in the same process to the
// Hardware interface (single-process preview and tests). On a device the UI
// talks to the hardware service through hal.Client instead.
type DirectHardware struct{ Sys *hal.System }

var errNoCap = errors.New("capability not available on this device")

func (d DirectHardware) Snapshot() (hal.Snapshot, error) { return d.Sys.Snapshot(), nil }
func (d DirectHardware) SetFrontlight(level int) error {
	if d.Sys.Frontlight == nil {
		return errNoCap
	}
	return d.Sys.Frontlight.Set(level)
}
func (d DirectHardware) WifiEnable(on bool) error            { return d.Sys.Wifi.SetEnabled(on) }
func (d DirectHardware) WifiScan() ([]hal.Network, error)    { return d.Sys.Wifi.Scan() }
func (d DirectHardware) WifiConnect(ssid, pass string) error { return d.Sys.Wifi.Connect(ssid, pass) }
func (d DirectHardware) WifiDisconnect() error               { return d.Sys.Wifi.Disconnect() }
func (d DirectHardware) USBSetMode(mode string) error        { return d.Sys.USB.SetMode(mode) }
func (d DirectHardware) Suspend() error                      { return d.Sys.Power.Suspend() }
func (d DirectHardware) Shutdown() error                     { return d.Sys.Power.Shutdown() }
func (d DirectHardware) Reboot() error                       { return d.Sys.Power.Reboot() }

// Hits lists the ids of the touch regions of the last frame (tests, ctl).
func (a *App) Hits() map[string][4]int {
	out := map[string][4]int{}
	for _, h := range a.hits {
		out[h.id] = [4]int{h.r.Min.X, h.r.Min.Y, h.r.Max.X, h.r.Max.Y}
	}
	return out
}

// State is a snapshot of the UI state for tests and the status command.
type State struct {
	Mode, View, BookID string
	Page, Segment      int
	Segments           int
	Overlay            string
	Asleep             bool
	PoweringOff        bool // the power-off picture is on the screen
	Locked             bool // the passcode is being asked for
	Zoom               int  // the enlargement of a copybook or a book in percent (0: neither)
	Adjust             bool // the buttons that place and enlarge the page of a book are shown
	Toolbar, Ink       bool
	Selecting          bool
	Loading            bool
	Toast              string
	Rotation           int
	Width, Height      int
	LibraryCount       int
	BootConfirm        string // "", "pending", "kept", "declined" (first boot as the boot interface)
	Metrics            Metrics
}

// State returns the current UI state. Call it on the UI loop.
func (a *App) State() State {
	s := State{Mode: a.nav.Mode, View: a.nav.View, BookID: a.nav.Params.BookID, Overlay: a.TopOverlay(), Asleep: a.asleep, PoweringOff: a.poweringOff, Locked: a.lockShown(),
		Toast: a.toast, Rotation: a.env.Display.Rotation(), Width: a.w, Height: a.h, LibraryCount: a.lib.count(a), BootConfirm: a.bootConfirm, Metrics: a.Metrics}
	if a.rd.open {
		s.Page, s.Segment, s.Toolbar, s.Ink, s.Selecting, s.Loading = a.rd.page, a.rd.seg, a.rd.toolbar, a.rd.ink, a.rd.sel.active, a.rd.loading || a.rd.cur == nil
		if a.rd.cur != nil {
			s.Segments = len(a.rd.cur.layout.Segments)
		}
		if a.rd.mode != core.TypeScore {
			s.Zoom, s.Adjust = a.rd.pageView(a).Zoom, a.rd.adjust
		}
	}
	if a.cb.open {
		s.Page, s.Zoom, s.Toolbar, s.Segments, s.Loading = a.cb.page, a.cb.zoom, a.cb.panel, 1, a.cb.loading || a.cb.frame == nil
	}
	if a.gv.open {
		s.Page, s.Segments, s.Loading = a.gv.step+1, 1, false
	}
	return s
}

// Frame returns a copy of the frame that was last sent to the panel (logical
// orientation). Call it on the UI loop.
func (a *App) Frame() *image.Gray {
	out := image.NewGray(a.front.Gray.Rect)
	copy(out.Pix, a.front.Gray.Pix)
	return out
}

// Do runs fn on the UI loop and waits for it. It returns false when the loop
// did not get to it in time (busy or stopped).
func (a *App) Do(fn func(), timeout time.Duration) bool {
	done := make(chan struct{})
	go a.Post(func() { fn(); close(done) })
	select {
	case <-done:
		return true
	case <-a.quit:
		return false
	case <-time.After(timeout):
		return false
	}
}
