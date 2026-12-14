package ui

import (
	"fmt"
	"image"
	"math"

	"readeros/internal/core"
	"readeros/internal/gfx"
	"readeros/internal/hal"
	"readeros/internal/library"
	"readeros/internal/pdf"
)

// copybookView shows a copybook (a PDF or a picture from the Copybooks
// folder) for practising handwriting next to the device. A copybook is a
// picture, whatever its file format: nothing in it is treated as text, there
// is no reading order, no search and no notes. The page can be enlarged, and
// the screen is then a window onto it that the user places with buttons.
//
// The buttons lie where they act: an arrow in the middle of each edge of the
// screen, smaller and larger in the bottom corners, back in the top left
// corner. The top right corner shows and hides all of them; with the buttons
// hidden nothing but the page is on the screen, and a hand resting on it
// while writing does nothing. The page keys turn the pages of a copybook
// with several pages; the window stays where it is.
//
// Only the part of the page that is on the screen is ever rendered (see
// pdf.Client.RenderRegion), so the enlargement costs no memory.
//
// A copybook that is a picture (PNG, JPG) is often a long scroll: a 手卷
// many times wider than high, or a hanging scroll many times higher than
// wide. Such a strip (see isStrip) is shown at 100% with its short side
// filling the screen, so that the characters are large, and is read along
// its length: the page keys move the window one screen on, in the reading
// order of a wide strip (right to left unless the user turned it), and two
// buttons go straight to either end.
//
// A picture can also carry its reading order in the file (see
// core.PictureOrder), chosen on the Mac when it is added: left to right,
// right to left, top to bottom or bottom to top. Such a picture is a scroll
// whatever its shape: it fills the screen across its reading direction,
// opens at the end where it starts, and the page keys move along it.
type copybookView struct {
	open      bool
	card      library.Card
	client    *pdf.Client
	session   int
	picture   bool    // the copybook is a picture, not a PDF
	pw, ph    float64 // the size of the page shown, once known
	order     string  // the reading order of a picture: core.OrderRTL and so on
	fileOrder string  // the order stored in the file, "" if none

	page   int
	zoom   int     // percent of "the whole page fits the screen"
	cx, cy float64 // the point of the page in the middle of the screen (0..1)

	frame   *copyFrame // what is on the screen
	loading bool
	loadSeq int
	panel   bool // the buttons are shown
	steps   int  // moves since the last full refresh
}

// copyFrame is one rendered window onto a page.
type copyFrame struct {
	page   int
	vw, vh int
	g      copyGeom
	img    *image.Gray
}

// copyGeom places a window of the screen's size on an enlarged page.
type copyGeom struct {
	sw, sh int             // the whole page at this enlargement, in pixels
	src    image.Rectangle // the part of it on the screen
	dst    image.Point     // where that part is drawn (a page smaller than the screen is centred)
}

// copyZooms are the steps of the "larger" and "smaller" buttons, for a PDF
// and a picture alike: 100% to 160% by 5%.
var copyZooms = func() []int {
	var z []int
	for p := 100; p <= 160; p += 5 {
		z = append(z, p)
	}
	return z
}()

// copyMove is the part of the screen an arrow button moves the window by:
// fine enough to bring an edge of the copybook's grid to the edge of the screen.
const copyMove = 0.125

// stripMove is the part of the screen a page key moves the window of a
// picture by: a screen less a band that is seen again.
const stripMove = 0.75

// isStrip reports whether a picture is a long scroll rather than a sheet:
// its long side is at least twice its short side.
func isStrip(pw, ph float64) bool {
	return pw >= 2*ph || ph >= 2*pw
}

// copyLayout computes the window for a page of pw x ph points on a screen of
// vw x vh pixels, enlarged to zoom percent, with (cx, cy) of the page as near
// to the middle of the screen as the edges of the page allow. At 100% the
// whole page fits the screen, or as fit says otherwise.
func copyLayout(pw, ph float64, vw, vh, zoom int, cx, cy float64, fit copyFit) copyGeom {
	base := math.Min(float64(vw)/pw, float64(vh)/ph)
	switch fit {
	case fitShort:
		base = math.Max(float64(vw)/pw, float64(vh)/ph)
	case fitHeight:
		base = float64(vh) / ph
	case fitWidth:
		base = float64(vw) / pw
	}
	s := base * float64(zoom) / 100
	g := copyGeom{sw: max(16, int(math.Round(pw*s))), sh: max(16, int(math.Round(ph*s)))}
	axis := func(size, view int, centre float64) (from, to, at int) {
		if size <= view {
			return 0, size, (view - size) / 2
		}
		o := min(max(0, int(math.Round(centre*float64(size)))-view/2), size-view)
		return o, o + view, 0
	}
	x0, x1, dx := axis(g.sw, vw, cx)
	y0, y1, dy := axis(g.sh, vh, cy)
	g.src, g.dst = image.Rect(x0, y0, x1, y1), image.Pt(dx, dy)
	return g
}

// zooms are the enlargements a copybook offers.
func (v *copybookView) zooms() []int { return copyZooms }

func (v *copybookView) clampZoom(z int) int {
	zs := v.zooms()
	return min(max(z, zs[0]), zs[len(zs)-1])
}

// strip reports whether the copybook is a picture that is read as a long
// scroll: one that is long, or one that carries its reading order.
func (v *copybookView) strip() bool {
	return v.picture && v.pw > 0 && v.ph > 0 && (v.fileOrder != "" || isStrip(v.pw, v.ph))
}

// wide reports whether the copybook is a strip read sideways.
func (v *copybookView) wide() bool {
	if v.fileOrder != "" {
		return orderSideways(v.fileOrder)
	}
	return v.strip() && v.pw > v.ph
}

// orderSideways reports whether a reading order runs across the screen.
func orderSideways(o string) bool { return o == core.OrderLTR || o == core.OrderRTL }

// orderBackwards reports whether a reading order runs to the left or up.
func orderBackwards(o string) bool { return o == core.OrderRTL || o == core.OrderBTT }

// toStart places the window at the end of the picture where its reading
// order starts.
func (v *copybookView) toStart() {
	switch v.order {
	case core.OrderLTR:
		v.cx = 0
	case core.OrderRTL:
		v.cx = 1
	case core.OrderBTT:
		v.cy = 1
	default:
		v.cy = 0
	}
}

// copyFit says how a page of pw x ph is fitted to the screen at 100%.
type copyFit int

const (
	fitWhole  copyFit = iota // the whole page is on the screen
	fitShort                 // its short side fills the screen (a long scroll)
	fitHeight                // its height fills the screen (read sideways)
	fitWidth                 // its width fills the screen (read up or down)
)

// fitFor is the fit of a page: a picture with a stored reading order fills
// the screen across that order, a long picture with its short side.
func fitFor(picture bool, fileOrder string, pw, ph float64) copyFit {
	switch {
	case !picture:
		return fitWhole
	case fileOrder != "" && orderSideways(fileOrder):
		return fitHeight
	case fileOrder != "":
		return fitWidth
	case isStrip(pw, ph):
		return fitShort
	}
	return fitWhole
}

func (v *copybookView) enter(a *App) {
	lib := a.env.Lib
	card, err := lib.Card(a.nav.Params.BookID)
	if err != nil {
		a.fail("copybook", err)
		return
	}
	path, err := lib.FilePath(card.ID)
	if err != nil {
		a.fail("copybook", err)
		return
	}
	*v = copybookView{open: true, card: card, session: v.session + 1, zoom: 100, cx: 0.5, cy: 0.5, picture: core.IsImageName(path)}
	cv, found := lib.GetCopyView(card.ID)
	if found {
		v.zoom, v.cx, v.cy = v.clampZoom(cv.Zoom), cv.X, cv.Y
	}
	v.panel = !found // the first time: show what can be adjusted
	p := a.nav.Params
	switch {
	case p.Restart:
		v.page = 1
	case p.Page > 0:
		v.page = p.Page
	default:
		v.page = card.State.Page
	}
	v.page = min(max(1, v.page), max(1, card.PageCount))
	v.client = newPDFClient(a.env.Helper)
	client, session, page, picture := v.client, v.session, v.page, v.picture
	v.loading = true
	type opened struct {
		pw, ph float64
		order  string
	}
	a.async(func() any {
		if _, err := client.Open(path); err != nil {
			return err
		}
		pw, ph, err := client.PageSize(page)
		if err != nil {
			return err
		}
		o := opened{pw: pw, ph: ph}
		if picture {
			o.order = core.PictureOrder(path)
		}
		return o
	}, func(res any) {
		if !v.open || session != v.session {
			return
		}
		if err, _ := res.(error); err != nil {
			msg := T("无法打开这本字帖：")
			if v.card.Type == core.TypeDrawing {
				msg = T("无法打开这张素描：")
			}
			a.fail("copybook", library.UserError{Msg: msg + err.Error()})
			return
		}
		o := res.(opened)
		v.pw, v.ph, v.fileOrder = o.pw, o.ph, o.order
		switch {
		case v.fileOrder != "":
			v.order = v.fileOrder
			if !found || cv.Order != v.fileOrder {
				// the first time, or the order was changed on the Mac:
				// from the start, at 100%
				v.zoom = copyZooms[0]
				v.toStart()
			}
		case core.ValidOrder(cv.Order):
			v.order = cv.Order
		case cv.Order == "ltr" || v.wide():
			v.order = core.OrderRTL
			if cv.Order == "ltr" {
				v.order = core.OrderLTR
			}
		default:
			v.order = core.OrderTTB
		}
		if v.fileOrder == "" && !found && v.strip() {
			v.toStart() // the first time: a scroll opens at the end where it starts
		}
		v.render(a, hal.RefreshFull)
	})
	id := card.ID
	a.bg("reading state", func() error {
		_, err := lib.PatchState(id, library.StatePatch{Opened: true})
		return err
	})
}

// close saves the view and stops the renderer process.
func (v *copybookView) close(a *App) {
	if !v.open {
		return
	}
	v.persist(a)
	v.open = false
	v.session++
	if c := v.client; c != nil {
		go c.Close() // releases the renderer's memory
	}
	v.client, v.frame = nil, nil
}

func (v *copybookView) persist(a *App) {
	if !v.open || v.frame == nil || a.env.Lib == nil {
		return
	}
	lib, id := a.env.Lib, v.card.ID
	page, pages := v.page, v.card.PageCount
	view := library.CopyView{Zoom: v.zoom, X: v.cx, Y: v.cy, Order: v.order}
	pct := core.ProgressPercent(core.Position{Page: page}, pages, 1)
	a.bg("copybook view", func() error {
		if _, err := lib.PatchState(id, library.StatePatch{Page: &page, Percent: &pct}); err != nil {
			return err
		}
		return lib.SetCopyView(id, view)
	})
}

// render draws the window described by page, zoom and (cx, cy).
func (v *copybookView) render(a *App, mode hal.RefreshMode) {
	if !v.open {
		return
	}
	v.loading = true
	v.loadSeq++
	seq, session, client := v.loadSeq, v.session, v.client
	page, zoom, cx, cy, vw, vh, picture, fileOrder := v.page, v.zoom, v.cx, v.cy, a.w, a.h, v.picture, v.fileOrder
	a.async(func() any {
		pw, ph, err := client.PageSize(page)
		if err != nil {
			return err
		}
		if pw <= 0 || ph <= 0 {
			return fmt.Errorf("empty page")
		}
		g := copyLayout(pw, ph, vw, vh, zoom, cx, cy, fitFor(picture, fileOrder, pw, ph))
		img, err := client.RenderRegion(page, g.sw, g.src)
		if err != nil {
			return err
		}
		return &copyFrame{page: page, vw: vw, vh: vh, g: g, img: img}
	}, func(res any) {
		if !v.open || session != v.session || seq != v.loadSeq {
			return
		}
		v.loading = false
		if err, ok := res.(error); ok {
			a.fail("copybook", library.UserError{Msg: fmt.Sprintf(T("无法显示第 %d 页：%s"), page, err.Error())})
			return
		}
		f := res.(*copyFrame)
		v.frame = f
		// Where the window really is: the edges of the page may have stopped
		// it. A direction in which the whole page is visible keeps its point,
		// so that enlarging again goes back to where the user was.
		if f.g.sw > f.vw {
			v.cx = (float64(f.g.src.Min.X) + float64(f.vw)/2) / float64(f.g.sw)
		}
		if f.g.sh > f.vh {
			v.cy = (float64(f.g.src.Min.Y) + float64(f.vh)/2) / float64(f.g.sh)
		}
		a.invalidateWith(mode)
		v.persist(a)
	})
}

// relayout draws the window again after the screen was rotated.
func (v *copybookView) relayout(a *App) {
	if !v.open {
		return
	}
	v.frame = nil
	v.render(a, hal.RefreshFull)
}

// moved draws the new window with a page-turn refresh, and with a full one
// every few moves to clear the ghosting.
func (v *copybookView) moved(a *App) {
	v.steps++
	mode := hal.RefreshPartial
	if v.steps >= fullRefreshEvery {
		mode, v.steps = hal.RefreshFull, 0
	}
	v.render(a, mode)
}

func (v *copybookView) busy() bool { return !v.open || v.frame == nil || v.loading }

// room reports how far the window can still move in each direction (pixels).
func (v *copybookView) room() (left, right, up, down int) {
	if v.frame == nil {
		return
	}
	g := v.frame.g
	return g.src.Min.X, g.sw - g.src.Max.X, g.src.Min.Y, g.sh - g.src.Max.Y
}

// shift moves the window by parts of the screen (fx to the right, fy down).
func (v *copybookView) shift(a *App, fx, fy float64) {
	if v.busy() {
		return
	}
	f := v.frame
	x := min(max(0, f.g.src.Min.X+int(fx*float64(f.vw))), max(0, f.g.sw-f.vw))
	y := min(max(0, f.g.src.Min.Y+int(fy*float64(f.vh))), max(0, f.g.sh-f.vh))
	if x == f.g.src.Min.X && y == f.g.src.Min.Y {
		return
	}
	v.cx = (float64(x) + float64(f.vw)/2) / float64(f.g.sw)
	v.cy = (float64(y) + float64(f.vh)/2) / float64(f.g.sh)
	v.moved(a)
}

// setZoom changes the enlargement around the middle of the screen.
func (v *copybookView) setZoom(a *App, zoom int) {
	if v.busy() || zoom == v.zoom {
		return
	}
	v.zoom = v.clampZoom(zoom)
	v.render(a, hal.RefreshFull)
}

func (v *copybookView) zoomBy(a *App, dir int) {
	next := v.zoom
	for _, z := range v.zooms() {
		if dir > 0 && z > v.zoom {
			next = z
			break
		}
		if dir < 0 && z < v.zoom {
			next = z
		}
	}
	v.setZoom(a, next)
}

// toEnd moves the window straight to an edge of the page: dx -1 the left,
// +1 the right, dy -1 the top, +1 the bottom.
func (v *copybookView) toEnd(a *App, dx, dy int) {
	if v.busy() {
		return
	}
	f := v.frame
	v.shift(a, float64(dx*f.g.sw)/float64(f.vw), float64(dy*f.g.sh)/float64(f.vh))
}

// along is the direction (dx, dy) in which a picture is read on, or (0, 0)
// when the whole of it is on the screen: in its reading order, and along
// the other side (right or down) when only that is left.
func (v *copybookView) along() (dx, dy int) {
	f := v.frame
	if f == nil {
		return 0, 0
	}
	step := 1
	if orderBackwards(v.order) {
		step = -1
	}
	sideways, down := f.g.sw > f.vw, f.g.sh > f.vh
	across := orderSideways(v.order)
	switch {
	case across && sideways:
		return step, 0
	case !across && down:
		return 0, step
	case down:
		return 0, 1
	case sideways:
		return 1, 0
	}
	return 0, 0
}

// advance is a page key on a picture: the window moves one screen on (dir
// +1) or back along the picture.
func (v *copybookView) advance(a *App, dir int) {
	if v.busy() {
		return
	}
	dx, dy := v.along()
	if dx == 0 && dy == 0 {
		if dir > 0 {
			a.Toast(T("已经是最后一页"))
		} else {
			a.Toast(T("已经是第一页"))
		}
		return
	}
	dx, dy = dx*dir, dy*dir
	left, right, up, down := v.room()
	if (dx < 0 && left == 0) || (dx > 0 && right == 0) || (dy < 0 && up == 0) || (dy > 0 && down == 0) {
		if dir > 0 {
			a.Toast(T("已经到结尾了"))
		} else {
			a.Toast(T("已经在开头了"))
		}
		return
	}
	a.Metrics.PageTurns++
	v.shift(a, float64(dx)*stripMove, float64(dy)*stripMove)
}

// flipOrder turns the reading order of a wide strip that carries none in
// its file.
func (v *copybookView) flipOrder(a *App) {
	if v.busy() || v.fileOrder != "" {
		return
	}
	if v.order == core.OrderLTR {
		v.order = core.OrderRTL
	} else {
		v.order = core.OrderLTR
	}
	v.persist(a)
	a.invalidate()
}

// turn goes to the next (dir +1) or the previous page: the page keys. The
// window stays at the same place of the page, so that the pages of a
// copybook with one layout are all shown the same way.
func (v *copybookView) turn(a *App, dir int) {
	if v.busy() {
		return
	}
	if v.picture && v.card.PageCount <= 1 {
		v.advance(a, dir)
		return
	}
	page := v.page + dir
	if page < 1 {
		a.Toast(T("已经是第一页"))
		return
	}
	if page > v.card.PageCount {
		a.Toast(T("已经是最后一页"))
		return
	}
	a.Metrics.PageTurns++
	v.page = page
	v.moved(a)
}

func (v *copybookView) goTo(a *App, page int) {
	if page < 1 || page > v.card.PageCount {
		a.Toast(fmt.Sprintf(T("页码应在 1 到 %d 之间"), v.card.PageCount))
		return
	}
	if v.busy() {
		return
	}
	v.page = page
	v.render(a, hal.RefreshFull)
}

func (v *copybookView) gotoPrompt(a *App) {
	total := v.card.PageCount
	a.openJump(jumpSpec{id: "jump", cur: v.page, lo: 1, hi: total, promptI: "goto-page",
		ask:   fmt.Sprintf(T("跳到第几页（1 - %d）"), total),
		label: func(n int) string { return fmt.Sprintf(T("第 %d / %d 页"), n, total) },
		jump:  func(n int) { v.goTo(a, n) }})
}

// ---- drawing --------------------------------------------------------------------------

// Sizes of the buttons that lie over the page.
const (
	copyBtn    = 104 // an arrow, smaller, larger, show/hide: a square
	copyEdge   = 20  // distance from the edge of the screen
	copyCorner = 200 // the top right corner that brings the buttons back
)

func (v *copybookView) draw(a *App, c gfx.Canvas) {
	f := v.frame
	if f == nil || f.vw != a.w || f.vh != a.h {
		c.TextIn(image.Rect(0, a.h/2-40, a.w, a.h/2+40), fmt.Sprintf(T("正在打开《%s》…"), gfx.Ellipsize(v.card.Title, fBody, a.w-400)), fBody, gfx.Black, gfx.Center)
		a.button(c, image.Rect(copyEdge, copyEdge, copyEdge+170, copyEdge+copyBtn), "copy:back", T("‹ 返回"), btnNormal, a.goBack)
		return
	}
	c.Blit(f.img, f.g.dst, image.Point{}, c.Rect)
	if !v.panel {
		// Nothing but the page. The corner is the one place that answers.
		a.hit(image.Rect(a.w-copyCorner, 0, a.w, copyCorner), "copy:toggle", func() {
			v.panel = true
			a.invalidate()
		})
		return
	}
	v.drawButtons(a, c)
}

// drawGlyph draws the sign of a button with strokes: "+", "-", "x", or an
// arrow in direction (dx, dy) for any other sign.
func drawGlyph(c gfx.Canvas, r image.Rectangle, sign string, dx, dy int, ink uint8) {
	cx, cy := float64(r.Min.X+r.Max.X)/2, float64(r.Min.Y+r.Max.Y)/2
	const half, head, w = 22.0, 14.0, 4.0
	switch sign {
	case "+":
		c.Line(cx, cy-half, cx, cy+half, w, ink)
		c.Line(cx-half, cy, cx+half, cy, w, ink)
	case "-":
		c.Line(cx-half, cy, cx+half, cy, w, ink)
	case "end": // an arrow that stops at a bar: to the edge in (dx, dy)
		fx, fy := float64(dx), float64(dy)
		tipX, tipY := cx+fx*half*0.7, cy+fy*half*0.7
		c.Line(cx-fx*half, cy-fy*half, tipX, tipY, w, ink)
		c.Line(tipX, tipY, tipX-fx*head-fy*head, tipY-fy*head-fx*head, w, ink)
		c.Line(tipX, tipY, tipX-fx*head+fy*head, tipY-fy*head+fx*head, w, ink)
		bx, by := cx+fx*(half+2), cy+fy*(half+2)
		c.Line(bx-fy*half, by-fx*half, bx+fy*half, by+fx*half, w, ink)
	case "x":
		const d = 17.0
		c.Line(cx-d, cy-d, cx+d, cy+d, w, ink)
		c.Line(cx-d, cy+d, cx+d, cy-d, w, ink)
	default:
		fx, fy := float64(dx), float64(dy)
		tipX, tipY := cx+fx*half, cy+fy*half
		c.Line(cx-fx*half, cy-fy*half, tipX, tipY, w, ink)
		// the two strokes of the head: back from the tip, to either side
		c.Line(tipX, tipY, tipX-fx*head-fy*head, tipY-fy*head-fx*head, w, ink)
		c.Line(tipX, tipY, tipX-fx*head+fy*head, tipY-fy*head+fx*head, w, ink)
	}
}

// drawButtons lays the buttons over the page, each where it acts.
func (v *copybookView) drawButtons(a *App, c gfx.Canvas) {
	left, right, up, down := v.room()
	sign := func(r image.Rectangle, id, glyph string, dx, dy int, ok bool, fn func()) {
		style, ink := btnNormal, gfx.Black
		if !ok {
			style, ink = btnDisabled, gfx.Mid
		}
		a.button(c, r, "copy:"+id, "", style, fn)
		drawGlyph(c, r, glyph, dx, dy, ink)
	}
	sq := func(x, y int) image.Rectangle { return image.Rect(x, y, x+copyBtn, y+copyBtn) }
	// a button with a label, as wide as the label needs; grow < 0: to the left of x
	label := func(x, y, grow int, id, text string, style btnStyle, fn func()) image.Rectangle {
		w := gfx.TextWidth(text, fSmall) + 48
		if grow < 0 {
			x -= w
		}
		r := image.Rect(x, y+12, x+w, y+copyBtn-12)
		a.button(c, r, "copy:"+id, text, style, fn)
		return r
	}
	top, bottom := copyEdge, a.h-copyEdge-copyBtn
	midX, midY := (a.w-copyBtn)/2, (a.h-copyBtn)/2
	rightX := a.w - copyEdge - copyBtn

	// the four edges: move the window
	sign(sq(midX, top), "up", "", 0, -1, up > 0, func() { v.shift(a, 0, -copyMove) })
	sign(sq(midX, bottom), "down", "", 0, 1, down > 0, func() { v.shift(a, 0, copyMove) })
	sign(sq(copyEdge, midY), "left", "", -1, 0, left > 0, func() { v.shift(a, -copyMove, 0) })
	sign(sq(rightX, midY), "right", "", 1, 0, right > 0, func() { v.shift(a, copyMove, 0) })

	// a picture: beside each arrow, straight to that edge (the ends of a scroll)
	if v.picture {
		f := v.frame
		if f.g.sw > f.vw {
			endY := midY + copyBtn + 24
			sign(sq(copyEdge, endY), "start-left", "end", -1, 0, left > 0, func() { v.toEnd(a, -1, 0) })
			sign(sq(rightX, endY), "end-right", "end", 1, 0, right > 0, func() { v.toEnd(a, 1, 0) })
		}
		if f.g.sh > f.vh {
			endX := midX - copyBtn - 24
			sign(sq(endX, top), "end-top", "end", 0, -1, up > 0, func() { v.toEnd(a, 0, -1) })
			sign(sq(endX, bottom), "end-bottom", "end", 0, 1, down > 0, func() { v.toEnd(a, 0, 1) })
		}
	}

	// the bottom corners: smaller and larger; beside them the whole page
	// again with the enlargement, and the page of a copybook with several
	zs := v.zooms()
	sign(sq(copyEdge, bottom), "zoom-out", "-", 0, 0, v.zoom > zs[0], func() { v.zoomBy(a, -1) })
	sign(sq(rightX, bottom), "zoom-in", "+", 0, 0, v.zoom < zs[len(zs)-1], func() { v.zoomBy(a, 1) })
	fit := btnNormal
	if v.zoom == zs[0] {
		fit = btnDisabled
	}
	fitText := T("整页")
	if v.strip() {
		fitText = T("还原") // a scroll at 100% does not show the whole of it
	}
	fr := label(copyEdge+copyBtn+12, bottom, 1, "fit", fitText, fit, func() { v.setZoom(a, zs[0]) })
	pct := fmt.Sprintf("%d%%", v.zoom)
	pr := image.Rect(fr.Max.X+12, fr.Min.Y, fr.Max.X+12+gfx.TextWidth(pct, fSmall)+32, fr.Max.Y)
	c.RoundFill(pr, radiusFor(pr), gfx.White)
	c.TextIn(pr, pct, fSmall, gfx.Black, gfx.Center)
	ox := rightX - 12
	if v.card.PageCount > 1 {
		gr := label(ox, bottom, -1, "goto", fmt.Sprintf("%d / %d", v.frame.page, v.card.PageCount), btnNormal, func() { v.gotoPrompt(a) })
		ox = gr.Min.X - 12
	}
	switch {
	case v.fileOrder != "":
		// chosen on the Mac: shown, not changed here
		label(ox, bottom, -1, "order", orderLabel(v.order), btnDisabled, func() {})
	case v.wide():
		label(ox, bottom, -1, "order", orderLabel(v.order), btnNormal, func() { v.flipOrder(a) })
	}

	// the top corners: back on the left; on the right hide, and beside it
	// rotate and the front light
	a.button(c, image.Rect(copyEdge, top, copyEdge+170, top+copyBtn), "copy:back", T("‹ 返回"), btnNormal, a.goBack)
	sign(sq(rightX, top), "toggle", "x", 0, 0, true, func() {
		v.panel = false
		a.invalidate()
	})
	rr := label(rightX-12, top, -1, "rotate", T("横竖屏"), btnNormal, func() { a.rotate() })
	a.iconButton(c, image.Rect(rr.Min.X-12-(copyBtn-24), rr.Min.Y, rr.Min.X-12, rr.Max.Y), "copy:light", "light", btnNormal, a.openLight)
}

// orderLabel names a reading order.
func orderLabel(o string) string {
	switch o {
	case core.OrderLTR:
		return T("从左往右")
	case core.OrderBTT:
		return T("自下而上")
	case core.OrderTTB:
		return T("自上而下")
	}
	return T("从右往左")
}
