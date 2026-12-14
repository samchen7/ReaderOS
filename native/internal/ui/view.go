package ui

import (
	"fmt"
	"image"
	"math"

	"readeros/internal/core"
	"readeros/internal/gfx"
	"readeros/internal/hal"
	"readeros/internal/library"
)

// The view of a book: how large its pages are shown and which part of an
// enlarged page is on the screen.
//
// A book whose print is small can be enlarged, up to core.MaxBookZoom
// percent. The page is then larger than the screen. What the page keys do
// stays what it is: they go on through the text, window by window from the
// top of a page to its bottom and on to the next page, so that nothing is
// skipped. The buttons of the view (the "aA" of the toolbar shows them, as
// the copybooks have them) enlarge the page and move the window: left and
// right for good, since the margin that is cut off is the same on every
// page; up and down until the next page turn.
//
// The enlargement belongs to the book and to the direction of the screen:
// on a screen that lies on its side the plain page is as wide as the screen
// already (see core.ReadLayout).

// viewMove is the part of the screen an arrow moves the window by.
const viewMove = 0.125

// normalView brings a stored view into the allowed range.
func normalView(v library.BookView) library.BookView {
	for _, pv := range []*library.PageView{&v.Portrait, &v.Landscape} {
		pv.Zoom = core.ClampBookZoom(pv.Zoom)
		if pv.X <= 0 || pv.X >= 1 {
			pv.X = 0.5
		}
	}
	return v
}

// pageLayout places a page of pw x ph points on a screen of vw x vh pixels.
func pageLayout(mode string, pw, ph float64, vw, vh int, pv library.PageView) core.Layout {
	d := core.Dims{PageW: pw, PageH: ph, ViewW: float64(vw), ViewH: float64(vh)}
	if mode == core.TypeScore {
		return core.ComputeLayout(mode, d)
	}
	return core.ReadLayout(d, pv.Zoom, pv.X)
}

// windowAt returns the window of a layout that is nearest to the height y
// (0..1) of the page, and how far it has to be moved to bring y to the top
// of the screen.
func windowAt(l core.Layout, y float64) (seg, dy int) {
	if len(l.Segments) < 2 {
		return 0, 0
	}
	h := l.Segments[0].Height
	top := math.Min(math.Max(0, y*l.ScaledH), l.ScaledH-h)
	for i, s := range l.Segments {
		if math.Abs(s.Top-top) < math.Abs(l.Segments[seg].Top-top) {
			seg = i
		}
	}
	return seg, int(math.Round(top - l.Segments[seg].Top))
}

// pageView is the view for the direction the screen has now.
func (v *readerView) pageView(a *App) *library.PageView {
	if a.w > a.h {
		return &v.view.Landscape
	}
	return &v.view.Portrait
}

// place gives a rendered page the window the view asks for now: the
// picture stays, only where it lies on the screen changes.
func (v *readerView) place(a *App, pd *pageData) {
	if pd != nil {
		pd.layout = pageLayout(v.mode, pd.pw, pd.ph, pd.vw, pd.vh, *v.pageView(a))
	}
}

func (v *readerView) saveView(a *App) {
	if a.env.Lib == nil {
		return
	}
	lib, id, view := a.env.Lib, v.card.ID, v.view
	a.bg("book view", func() error { return lib.SetBookView(id, view) })
}

// viewRoom reports how far the window can still move in each direction.
func (v *readerView) viewRoom() (left, right, up, down int) {
	if v.cur == nil {
		return
	}
	l := v.cur.layout
	s := l.Segments[v.seg]
	if l.ScaledW > l.ViewW+0.5 {
		left = int(math.Round(-l.OffsetX))
		right = int(math.Round(l.ScaledW - l.ViewW + l.OffsetX))
	}
	if len(l.Segments) > 1 {
		top := s.Top + float64(v.dy)
		up = int(math.Round(top))
		down = int(math.Round(l.ScaledH - s.Height - top))
	}
	return max(0, left), max(0, right), max(0, up), max(0, down)
}

func (v *readerView) startAdjust(a *App) {
	if v.cur == nil || v.mode == core.TypeScore {
		return
	}
	v.toolbar, v.adjust = false, true
	v.sel = selection{}
	a.scopeChanged()
	a.invalidate()
}

func (v *readerView) endAdjust(a *App) {
	v.adjust = false
	a.scopeChanged()
	a.invalidate()
}

// viewMoved shows the window at its new place: with a page-turn refresh,
// and a full one every few moves to clear the ghosting.
func (v *readerView) viewMoved(a *App) {
	v.sel = selection{}
	v.turnsSinceFull++
	mode := hal.RefreshPartial
	if v.turnsSinceFull >= fullRefreshEvery {
		mode, v.turnsSinceFull = hal.RefreshFull, 0
	}
	a.invalidateWith(mode)
}

// shiftView moves the window by parts of the screen (fx to the right, fy
// down), as far as the page goes.
func (v *readerView) shiftView(a *App, fx, fy float64) {
	if v.cur == nil || v.loading {
		return
	}
	left, right, up, down := v.viewRoom()
	dx := min(max(int(fx*float64(a.w)), -left), right)
	dy := min(max(int(fy*float64(a.h)), -up), down)
	if dx == 0 && dy == 0 {
		return
	}
	if dx != 0 {
		l := v.cur.layout
		x0 := -l.OffsetX + float64(dx)
		if x0 < 1 { // at an edge: exactly there
			x0 = 0
		} else if most := l.ScaledW - l.ViewW; x0 > most-1 {
			x0 = most
		}
		v.pageView(a).X = (x0 + l.ViewW/2) / l.ScaledW
		v.place(a, v.cur)
		for _, pd := range v.cache {
			v.place(a, pd)
		}
		v.saveView(a)
	}
	v.dy += dy
	v.viewMoved(a)
}

// setZoom changes the enlargement. The line at the top of the screen stays
// there, so that reading goes on where it was; sideways the middle of the
// screen stays.
func (v *readerView) setZoom(a *App, zoom int) {
	pv := v.pageView(a)
	zoom = core.ClampBookZoom(zoom)
	if v.cur == nil || v.loading || zoom == pv.Zoom {
		return
	}
	l := v.cur.layout
	s := l.Segments[v.seg]
	v.keep, v.keepY = true, (s.Top+float64(v.dy))/l.ScaledH
	if l.ScaledW > l.ViewW+0.5 {
		pv.X = (-l.OffsetX + l.ViewW/2) / l.ScaledW // where the window really is
	}
	pv.Zoom = zoom
	v.saveView(a)
	// The page as it is stays on the screen until the new picture is there.
	v.cache = map[int]*pageData{}
	v.load(a, v.page, v.seg, hal.RefreshFull)
}

// resetView: the plain page again.
func (v *readerView) resetView(a *App) {
	pv := v.pageView(a)
	if pv.Zoom == core.MinBookZoom {
		return
	}
	v.setZoom(a, core.MinBookZoom)
	pv.X = 0.5 // the next enlargement starts from the middle of the page
	v.saveView(a)
}

// drawViewButtons lays the buttons of the view over the page, each where it
// acts: an arrow in the middle of each edge, smaller and larger in the
// bottom corners, done in the top right corner.
func (v *readerView) drawViewButtons(a *App, c gfx.Canvas) {
	left, right, up, down := v.viewRoom()
	zoom := v.pageView(a).Zoom
	sign := func(r image.Rectangle, id, glyph string, dx, dy int, ok bool, fn func()) {
		style, ink := btnNormal, gfx.Black
		if !ok {
			style, ink = btnDisabled, gfx.Mid
		}
		a.button(c, r, "view:"+id, "", style, fn)
		drawGlyph(c, r, glyph, dx, dy, ink)
	}
	sq := func(x, y int) image.Rectangle { return image.Rect(x, y, x+copyBtn, y+copyBtn) }
	top, bottom := copyEdge, a.h-copyEdge-copyBtn
	midX, midY := (a.w-copyBtn)/2, (a.h-copyBtn)/2
	rightX := a.w - copyEdge - copyBtn

	sign(sq(midX, top), "up", "", 0, -1, up > 0, func() { v.shiftView(a, 0, -viewMove) })
	sign(sq(midX, bottom), "down", "", 0, 1, down > 0, func() { v.shiftView(a, 0, viewMove) })
	sign(sq(copyEdge, midY), "left", "", -1, 0, left > 0, func() { v.shiftView(a, -viewMove, 0) })
	sign(sq(rightX, midY), "right", "", 1, 0, right > 0, func() { v.shiftView(a, viewMove, 0) })

	sign(sq(copyEdge, bottom), "zoom-out", "-", 0, 0, zoom > core.MinBookZoom, func() { v.setZoom(a, zoom-core.BookZoomStep) })
	sign(sq(rightX, bottom), "zoom-in", "+", 0, 0, zoom < core.MaxBookZoom, func() { v.setZoom(a, zoom+core.BookZoomStep) })
	plain := btnNormal
	if zoom == core.MinBookZoom {
		plain = btnDisabled
	}
	text := T("还原")
	fr := image.Rect(copyEdge+copyBtn+12, bottom+12, copyEdge+copyBtn+12+gfx.TextWidth(text, fSmall)+48, bottom+copyBtn-12)
	a.button(c, fr, "view:reset", text, plain, func() { v.resetView(a) })
	pct := fmt.Sprintf("%d%%", zoom)
	pr := image.Rect(fr.Max.X+12, fr.Min.Y, fr.Max.X+12+gfx.TextWidth(pct, fSmall)+32, fr.Max.Y)
	c.RoundFill(pr, radiusFor(pr), gfx.White)
	c.TextIn(pr, pct, fSmall, gfx.Black, gfx.Center)

	sign(sq(rightX, top), "done", "x", 0, 0, true, func() { v.endAdjust(a) })
}
