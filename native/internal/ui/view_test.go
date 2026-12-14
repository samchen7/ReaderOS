package ui

import (
	"path/filepath"
	"testing"
	"time"

	"readeros/internal/core"
	"readeros/internal/hal"
	"readeros/internal/lock"
)

// TestBookLandscapeParts: on a screen that lies on its side a book is as
// wide as the screen; the page keys go through its upper and lower part.
func TestBookLandscapeParts(t *testing.T) {
	h := newHarness(t, hopts{})
	h.tap("tab:settings")
	h.tap("display:rotate")
	h.tap("tab:library")
	id := h.openBook("Lighthouse")
	s := h.state()
	h.want(s.Segments == 2 && s.Segment == 0 && s.Zoom == 100, "first page in landscape: %+v", s)
	l := h.app.rd.cur.layout
	h.want(int(l.ScaledW) == 1680 && l.OffsetX == 0, "the page must be as wide as the screen: %+v", l)
	h.want(h.app.rd.cur.img.Rect.Dx() == 1680, "rendered %d wide", h.app.rd.cur.img.Rect.Dx())
	h.shot("landscape-book-top")
	h.key(hal.KeyNext)
	h.want(h.state().Page == 1 && h.state().Segment == 1, "lower part: %+v", h.state())
	h.shot("landscape-book-bottom")
	h.key(hal.KeyNext)
	h.want(h.state().Page == 2 && h.state().Segment == 0, "next page, upper part: %+v", h.state())
	h.key(hal.KeyPrev)
	h.want(h.state().Page == 1 && h.state().Segment == 1, "back: the lower part of the page before: %+v", h.state())
	// taps turn as the keys do
	h.tapXY(1600, 600)
	h.want(h.state().Page == 2 && h.state().Segment == 0, "tap on the right: %+v", h.state())
	h.tapXY(60, 600)
	h.tapXY(60, 600)
	h.want(h.state().Page == 1 && h.state().Segment == 0, "taps on the left: %+v", h.state())

	// the part is remembered, and a turn of the screen keeps the page
	h.key(hal.KeyNext)
	h.leaveReader()
	card, _ := h.lib.Card(id)
	h.want(card.State.Page == 1 && card.State.Segment == 1, "stored position: %+v", card.State)
	h.openBook("Lighthouse")
	h.want(h.state().Page == 1 && h.state().Segment == 1, "reopened: %+v", h.state())
	h.openToolbar()
	h.tap("reader:rotate")
	s = h.state()
	h.want(s.Width == 1264 && s.Page == 1 && s.Segments == 1 && s.Segment == 0, "upright again, the whole page: %+v", s)
}

// TestBookZoom: a book can be enlarged up to 180 percent; the page keys go
// through all of the enlarged page, the buttons of the view move the window.
func TestBookZoom(t *testing.T) {
	h := newHarness(t, hopts{})
	id := h.openBook("Lighthouse")
	h.openToolbar()
	h.want(h.has("reader:zoom") && h.has("reader:light"), "toolbar: %v", keys(h.app.Hits()))
	h.shot("reader-toolbar")
	h.tap("reader:zoom")
	s := h.state()
	h.want(s.Adjust && !s.Toolbar && s.Zoom == 100, "the buttons of the view: %+v", s)
	for _, b := range []string{"up", "down", "left", "right", "zoom-out", "reset"} {
		h.want(!h.has("view:"+b), "%s must be off on the plain page", b)
	}
	h.want(h.has("view:zoom-in") && h.has("view:done"), "larger and done: %v", keys(h.app.Hits()))
	h.shot("view-buttons")

	// a tap on the page does nothing while the buttons are shown
	h.tapXY(1100, 500)
	h.want(h.state().Page == 1 && h.state().Adjust, "tap on the page: %+v", h.state())

	for i := 0; i < 4; i++ {
		h.tap("view:zoom-in")
	}
	s = h.state()
	h.want(s.Zoom == 140 && s.Segments == 2 && !s.Loading, "140%%: %+v", s)
	rd := &h.app.rd
	l := rd.cur.layout
	h.want(l.ScaledW > 1264 && l.OffsetX < 0, "the page is wider than the screen: %+v", l)
	h.want(rd.cur.img.Rect.Dx() == int(l.ScaledW+0.5), "rendered %d wide for %v", rd.cur.img.Rect.Dx(), l.ScaledW)
	h.want(h.has("view:left") && h.has("view:right") && h.has("view:down") && h.has("view:zoom-out") && h.has("view:reset"), "the window can move: %v", keys(h.app.Hits()))
	h.shot("view-140")

	// left as far as it goes, then the button is off
	x0 := l.OffsetX
	h.tap("view:left")
	h.want(rd.cur.layout.OffsetX > x0, "the window did not move left: %v -> %v", x0, rd.cur.layout.OffsetX)
	for i := 0; i < 8 && h.has("view:left"); i++ {
		h.tap("view:left")
	}
	h.want(rd.cur.layout.OffsetX == 0 && !h.has("view:left"), "left edge: %v", rd.cur.layout.OffsetX)
	// down and up: until the next page turn
	h.tap("view:down")
	h.want(rd.dy == 1680/8, "down: %d", rd.dy)
	h.tap("view:up")
	h.want(rd.dy == 0 && !h.has("view:up"), "up stops at the top of the page: %d", rd.dy)

	// the page keys go through the whole page; the window keeps its side
	h.key(hal.KeyNext)
	h.want(h.state().Page == 1 && h.state().Segment == 1, "lower part: %+v", h.state())
	h.key(hal.KeyNext)
	s = h.state()
	h.want(s.Page == 2 && s.Segment == 0 && s.Zoom == 140 && rd.cur.layout.OffsetX == 0, "next page, same view: %+v %v", s, rd.cur.layout.OffsetX)

	// the largest; a word of the page can still be selected where it is drawn
	for i := 0; i < 10 && h.has("view:zoom-in"); i++ {
		h.tap("view:zoom-in")
	}
	h.want(h.state().Zoom == core.MaxBookZoom && !h.has("view:zoom-in"), "the largest: %+v", h.state())
	h.tap("view:done")
	h.want(!h.state().Adjust, "done")

	// stored with the book
	h.leaveReader()
	v := h.lib.GetBookView(id)
	h.want(v.Portrait.Zoom == core.MaxBookZoom && v.Landscape.Zoom <= 100, "stored view: %+v", v)
	h.openBook("Lighthouse")
	s = h.state()
	h.want(s.Zoom == core.MaxBookZoom && s.Page == 2, "reopened: %+v", s)
	// on its side the book has its own enlargement
	h.openToolbar()
	h.tap("reader:rotate")
	h.want(h.state().Zoom == 100 && h.state().Width == 1680, "landscape has its own: %+v", h.state())
	h.openToolbar()
	h.tap("reader:rotate")
	h.want(h.state().Zoom == core.MaxBookZoom, "upright again: %+v", h.state())

	// the plain page again
	h.openToolbar()
	h.tap("reader:zoom")
	h.tap("view:reset")
	s = h.state()
	h.want(s.Zoom == 100 && s.Segments == 1 && s.Page == 2 && !s.Loading, "reset: %+v", s)
	h.want(rd.cur.layout.OffsetX > 0, "centred again: %v", rd.cur.layout.OffsetX)
	h.tap("view:done")

	// a score has no enlargement
	h.leaveReader()
	h.openBook("Sonatina")
	h.openToolbar()
	h.want(!h.has("reader:zoom") && h.has("reader:light"), "score toolbar: %v", keys(h.app.Hits()))
}

// TestBookZoomKeepsTheTop: a change of the enlargement keeps the line at the
// top of the screen there.
func TestBookZoomKeepsTheTop(t *testing.T) {
	h := newHarness(t, hopts{})
	h.openBook("Lighthouse")
	h.openToolbar()
	h.tap("reader:zoom")
	for i := 0; i < 6; i++ {
		h.tap("view:zoom-in")
	}
	rd := &h.app.rd
	top := func() float64 {
		l := rd.cur.layout
		return (l.Segments[rd.seg].Top + float64(rd.dy)) / l.ScaledH
	}
	h.want(top() == 0, "from the whole page: the top of the page, got %v (window %d, moved %d)", top(), rd.seg, rd.dy)
	h.tap("view:down")
	h.tap("view:down")
	before := top()
	h.want(before > 0.1, "moved down: %v", before)
	h.tap("view:zoom-out")
	h.want(top() > before-0.002 && top() < before+0.002, "smaller, same top line: %v -> %v", before, top())
	h.tap("view:zoom-in")
	h.want(top() > before-0.002 && top() < before+0.002, "larger, same top line: %v -> %v", before, top())
}

// TestLightPanel: the front light can be set from whatever is being read.
func TestLightPanel(t *testing.T) {
	h := newHarness(t, hopts{extras: true})
	start := h.sim.State().Frontlight
	check := func(open func(), name string) {
		t.Helper()
		open()
		h.want(h.state().Overlay == "light" && h.has("brightness:up") && h.has("brightness:down"), "%s: the light panel: %+v", name, h.state())
		h.shot("light-" + name)
		h.tap("brightness:up")
		start++
		h.want(h.sim.State().Frontlight == start, "%s: brightness %d, want %d", name, h.sim.State().Frontlight, start)
		h.tap("light:outside")
		h.want(h.state().Overlay == "", "%s: a tap beside the panel closes it", name)
	}
	h.openBook("Lighthouse")
	check(func() { h.openToolbar(); h.tap("reader:light") }, "book")
	h.want(h.state().Page == 1, "the page stays: %+v", h.state())
	h.leaveReader()

	h.openBook("Sonatina")
	check(func() { h.openToolbar(); h.tap("reader:light") }, "score")
	h.leaveReader()

	h.tap("category:" + core.TypeCopybook)
	var copy string
	for _, c := range h.lib.List() {
		if c.Type == core.TypeCopybook {
			copy = c.ID
			break
		}
	}
	h.want(copy != "", "no copybook in the fixtures")
	h.tap("book:" + copy)
	if h.state().View == "detail" {
		h.tap("detail:read")
	}
	if !h.has("copy:light") {
		h.tap("copy:toggle")
	}
	check(func() { h.tap("copy:light") }, "copybook")
}

// TestLightWhileLocked: the light is off while the device sleeps and at its
// lowest step on the passcode screen; the reader's level comes back.
func TestLightWhileLocked(t *testing.T) {
	file := filepath.Join(t.TempDir(), "system", "lock.json")
	if err := lock.Set(file, "4821"); err != nil {
		t.Fatal(err)
	}
	env := func(e *Env) { e.LockFile = file; e.IdleSleep = 10 * time.Minute }
	h := newHarness(t, hopts{env: env})
	light := func() int { return h.sim.State().Frontlight }
	h.want(h.state().Locked && light() == lockLight, "passcode screen after the start: light %d", light())

	// the interface is started again while the passcode is asked for (the
	// boot gate does that): the level to go back to is not lost
	h.stop()
	h = newHarness(t, hopts{dir: h.dir, env: env})
	h.want(h.state().Locked && light() == lockLight, "after the restart: light %d", light())
	h.typePasscode("lock", "4821")
	h.want(!h.state().Locked && light() == 10 && h.app.hw.Frontlight == 10, "unlocked: light %d (shown %d)", light(), h.app.hw.Frontlight)
	h.want(!h.data.Exists(lightFile), "the note must be gone once the light is back")

	// the level the reader chose is the one that comes back
	h.tap("tab:settings")
	h.tap("brightness:set:17")
	h.want(light() == 17, "set to 17: %d", light())
	h.key(hal.KeyPower)
	h.want(h.state().Asleep && light() == 0, "asleep: light %d", light())
	h.wakeUp()
	h.want(h.state().Locked && light() == lockLight, "passcode screen after the wake-up: light %d", light())

	// an unanswered passcode screen goes back to sleep after a minute, an
	// open screen only after the idle time
	a := h.app
	h.want(!a.idleSleepDue(a.lastUse.Add(50*time.Second)), "too early")
	h.want(a.idleSleepDue(a.lastUse.Add(61*time.Second)), "the passcode screen must not stay for the whole idle time")
	h.typePasscode("lock", "4821")
	h.want(light() == 17, "unlocked again: light %d", light())
	h.want(!a.idleSleepDue(a.lastUse.Add(9*time.Minute)), "an unlocked screen keeps its idle time")

	// a reader who has the light off does not get it switched on
	h.tap("brightness:down")
	for light() > 0 {
		h.tap("brightness:down")
	}
	h.key(hal.KeyPower)
	h.wakeUp()
	h.want(h.state().Locked && light() == 0, "light off stays off on the passcode screen: %d", light())
	h.typePasscode("lock", "4821")
	h.want(light() == 0, "and afterwards: %d", light())
}

// TestLightAsleepWithoutPasscode: off while asleep, back at the wake-up.
func TestLightAsleepWithoutPasscode(t *testing.T) {
	h := newHarness(t, hopts{})
	h.want(h.sim.State().Frontlight == 10, "start: %d", h.sim.State().Frontlight)
	h.key(hal.KeyPower)
	h.want(h.state().Asleep && h.sim.State().Frontlight == 0, "asleep: %d", h.sim.State().Frontlight)
	h.want(h.data.Exists(lightFile), "the level to restore must be written down")
	h.wakeUp()
	h.want(!h.state().Asleep && h.sim.State().Frontlight == 10 && h.app.hw.Frontlight == 10, "awake: %d", h.sim.State().Frontlight)
	h.want(!h.data.Exists(lightFile), "the note must be gone")
}
