package ui

import (
	"fmt"
	"image"
	"math"
	"strings"
	"time"
	"unicode"

	"readeros/internal/core"
	"readeros/internal/gfx"
	"readeros/internal/hal"
	"readeros/internal/library"
	"readeros/internal/pdf"
)

func newPDFClient(helper string) *pdf.Client { return pdf.New(helper) }

type pageData struct {
	page   int
	img    *image.Gray
	layout core.Layout
	chars  []pdf.Char
	text   bool // the page has a text layer
	// what the picture was made for: the size of the page in points, the
	// screen and the enlargement
	pw, ph float64
	vw, vh int
	zoom   int
}

type selection struct {
	active  bool
	done    bool // finger lifted: the action bar is shown
	anchorS int
	anchorE int
	start   int
	end     int
}

type readerView struct {
	open    bool
	card    library.Card
	client  *pdf.Client
	mode    string
	page    int
	seg     int
	cur     *pageData
	cache   map[int]*pageData
	loading bool
	loadSeq int
	run     int // counts the books opened: results of an earlier one are dropped

	toolbar bool
	ink     bool
	focus   string

	anns []core.Annotation

	// handwriting (see ink.go)
	inkNotes  map[int][]library.InkNote // the handwritten notes of the book, by page
	notes     []library.InkNote         // those of the page on the screen
	session   int                       // index in notes of the note this writing session adds to; -1: none yet
	stroking  bool
	stroke    library.Stroke
	line      bool // the stroke under the finger was turned into a straight line
	restX     int  // where the finger came to rest, and when
	restY     int
	restAt    time.Time
	restSeq   int
	inkPace   pacer
	eraser    bool // the eraser is the tool, not the pen
	eraseOld  bool // it works on the earlier notes, not on this session's
	eraseSize int  // 0 small, 1 medium, 2 large
	erasing   bool // the finger is down with the eraser
	erased    bool // and has removed something

	sel            selection
	turnsSinceFull int

	// The view of a book (see view.go): its enlargement for each direction
	// of the screen, the buttons that set it, and how far the window was
	// moved up or down from where the page turn left it.
	view   library.BookView
	adjust bool
	dy     int
	keep   bool    // the next page shown has keepY at the top of the screen
	keepY  float64 // a height of the page, 0..1
}

const (
	// landscapeDeg is the one landscape direction: the top of the page is at
	// the panel's left edge (seen in portrait), so the device is turned a
	// quarter clockwise. 90 would be the opposite way round.
	landscapeDeg = 270
	barH         = 120
	inkWidth     = 0.0032
	highlightLv  = 0xB8
	// fullRefreshEvery is the number of page turns between two full (flashing)
	// refreshes, which clear the ghosting the page waveform leaves behind.
	fullRefreshEvery = 6
)

func (v *readerView) enter(a *App) {
	lib := a.env.Lib
	card, err := lib.Card(a.nav.Params.BookID)
	if err != nil {
		a.fail("reader", err)
		return
	}
	path, err := lib.FilePath(card.ID)
	if err != nil {
		a.fail("reader", err)
		return
	}
	*v = readerView{open: true, card: card, mode: card.Type, cache: map[int]*pageData{}, run: v.run + 1, focus: a.nav.Params.Focus, session: -1, eraseSize: 1}
	// "edit:<id>" opens the page of a handwritten note with the pen ready
	if id, ok := strings.CutPrefix(v.focus, "edit:"); ok {
		v.focus, v.ink = id, true
	}
	// Piano scores are read in landscape: the page is fitted to the long edge
	// and shown as three overlapping parts. The rotation is only for this
	// book; leaving the reader restores the user's orientation.
	if card.Type == "score" && a.env.Display.Rotation()%180 == 0 {
		if err := a.env.Display.SetRotation(landscapeDeg); err == nil {
			a.resize()
		} else {
			a.logError("display", "cannot rotate for score", "error", err.Error())
		}
	}
	p := a.nav.Params
	st := card.State
	switch {
	case p.Restart:
		v.page, v.seg = 1, 0
	case p.Page > 0:
		v.page, v.seg = p.Page, max(0, p.Segment)
	default:
		v.page, v.seg = st.Page, st.Segment
	}
	v.page = min(max(1, v.page), max(1, card.PageCount))
	v.anns, _ = lib.BookAnnotations(card.ID)
	v.inkNotes = lib.BookInk(card.ID)
	v.view = normalView(lib.GetBookView(card.ID))
	v.client = newPDFClient(a.env.Helper)
	client, session := v.client, v.run
	v.loading = true
	a.async(func() any {
		_, err := client.Open(path)
		return err
	}, func(res any) {
		if !v.open || session != v.run {
			return
		}
		if err, _ := res.(error); err != nil {
			a.fail("reader", library.UserError{Msg: T("无法打开这本书：") + err.Error()})
			return
		}
		v.loading = false
		v.load(a, v.page, v.seg, hal.RefreshFull)
	})
	id := card.ID
	a.bg("reading state", func() error {
		_, err := lib.PatchState(id, library.StatePatch{Opened: true})
		return err
	})
}

// close saves the position and stops the renderer process.
func (v *readerView) close(a *App) {
	if !v.open {
		return
	}
	if v.ink {
		v.endSession(a)
	}
	v.persist(a)
	v.open = false
	v.run++
	if c := v.client; c != nil {
		go c.Close() // releases the renderer's memory
	}
	v.client, v.cur, v.cache = nil, nil, nil
	a.restoreRotation()
}

// toggleRotation is the reader's portrait / landscape button. For a score it
// only turns this reading session; for a book it changes the preference.
func (v *readerView) toggleRotation(a *App) {
	if v.mode != "score" {
		a.rotate()
		return
	}
	next := 0
	if a.env.Display.Rotation()%180 == 0 {
		next = landscapeDeg
	}
	if err := a.env.Display.SetRotation(next); err != nil {
		a.Toast(T("无法旋转屏幕：") + err.Error())
		return
	}
	a.resize()
	v.toolbar = false
	v.relayout(a)
	a.scopeChanged()
	a.invalidateWith(hal.RefreshFull)
}

func (v *readerView) persist(a *App) {
	if !v.open || v.cur == nil || a.env.Lib == nil {
		return
	}
	lib, id := a.env.Lib, v.card.ID
	page, seg, segs := v.page, v.seg, len(v.cur.layout.Segments)
	pct := core.ProgressPercent(core.Position{Page: page, Segment: seg}, v.card.PageCount, segs)
	fin := page == v.card.PageCount && seg == segs-1
	a.bg("reading state", func() error {
		patch := library.StatePatch{Page: &page, Segment: &seg, SegmentCount: &segs, Percent: &pct}
		if fin {
			patch.Finished = &fin
		}
		_, err := lib.PatchState(id, patch)
		return err
	})
}

func (v *readerView) renderPage(client *pdf.Client, page, vw, vh int, mode string, pv library.PageView) (*pageData, error) {
	pw, ph, err := client.PageSize(page)
	if err != nil {
		return nil, err
	}
	if pw <= 0 || ph <= 0 {
		return nil, fmt.Errorf("empty page")
	}
	layout := pageLayout(mode, pw, ph, vw, vh, pv)
	img, err := client.Render(page, max(16, int(math.Round(layout.ScaledW))))
	if err != nil {
		return nil, err
	}
	pd := &pageData{page: page, img: img, layout: layout, pw: pw, ph: ph, vw: vw, vh: vh, zoom: pv.Zoom}
	if chars, err := client.Text(page); err == nil {
		pd.chars = chars
		n := 0
		for _, ch := range chars {
			if ch.R != '\n' && !unicode.IsSpace(ch.R) {
				n++
			}
		}
		pd.text = n >= 4
	}
	return pd, nil
}

// load shows a page. seg < 0 means "the last part" (turning backwards).
func (v *readerView) load(a *App, page, seg int, mode hal.RefreshMode) {
	if !v.open {
		return
	}
	show := func(pd *pageData) {
		if v.ink && v.cur != nil {
			v.endSession(a) // a writing session belongs to one page
		}
		v.cur, v.page = pd, page
		n := len(pd.layout.Segments)
		if seg < 0 || seg >= n {
			seg = n - 1
		}
		v.seg, v.dy = seg, 0
		if v.keep {
			v.seg, v.dy = windowAt(pd.layout, v.keepY)
			v.keep = false
		}
		v.sel = selection{}
		v.notes, v.session = cloneNotes(v.inkNotes[page]), -1
		a.invalidateWith(mode)
		v.persist(a)
		v.prefetch(a, page+1)
	}
	if pd := v.cache[page]; pd != nil {
		show(pd)
		return
	}
	v.loading = true
	v.loadSeq++
	seq, session, client, vw, vh, m, pv := v.loadSeq, v.run, v.client, a.w, a.h, v.mode, *v.pageView(a)
	a.async(func() any {
		pd, err := v.renderPage(client, page, vw, vh, m, pv)
		if err != nil {
			return err
		}
		return pd
	}, func(res any) {
		if !v.open || session != v.run || seq != v.loadSeq {
			return
		}
		v.loading = false
		if err, ok := res.(error); ok {
			a.fail("reader", library.UserError{Msg: fmt.Sprintf(T("无法显示第 %d 页：%s"), page, err.Error())})
			return
		}
		pd := res.(*pageData)
		v.place(a, pd) // the window may have been moved meanwhile
		v.store(pd)
		show(pd)
	})
}

func (v *readerView) store(pd *pageData) {
	v.cache[pd.page] = pd
	keepPages := 3 // the current page and its neighbours
	if b := pd.img.Rect; b.Dx()*b.Dy() > 6<<20 {
		keepPages = 2 // an enlarged page is several times the screen
	}
	for len(v.cache) > keepPages {
		far, dist := 0, -1
		for p := range v.cache {
			if d := abs(p - v.page); d > dist {
				far, dist = p, d
			}
		}
		delete(v.cache, far)
	}
}

func (v *readerView) prefetch(a *App, page int) {
	if page > v.card.PageCount || v.cache[page] != nil {
		return
	}
	session, client, vw, vh, m, pv := v.run, v.client, a.w, a.h, v.mode, *v.pageView(a)
	a.async(func() any {
		pd, err := v.renderPage(client, page, vw, vh, m, pv)
		if err != nil {
			return err
		}
		return pd
	}, func(res any) {
		if pd, ok := res.(*pageData); ok && v.open && session == v.run && a.w == vw && a.h == vh && v.pageView(a).Zoom == pd.zoom {
			v.place(a, pd)
			v.store(pd)
		}
	})
}

// relayout re-renders after the screen was rotated.
func (v *readerView) relayout(a *App) {
	if !v.open {
		return
	}
	v.cache = map[int]*pageData{}
	v.cur = nil
	v.load(a, v.page, v.seg, hal.RefreshFull)
}

// turn moves one step forwards (+1) or backwards (-1).
func (v *readerView) turn(a *App, dir int) {
	if !v.open || v.cur == nil || v.loading || v.stroking || v.erasing {
		return
	}
	segs := len(v.cur.layout.Segments)
	step := core.StepPosition(core.Position{Page: v.page, Segment: v.seg}, dir, v.card.PageCount, func(int) int { return segs })
	if !step.Moved {
		if step.Edge == "last" {
			a.Toast(T("已经是最后一页"))
		} else {
			a.Toast(T("已经是第一页"))
		}
		return
	}
	a.Metrics.PageTurns++
	v.toolbar = false
	v.focus = ""
	v.turnsSinceFull++
	mode := hal.RefreshPartial
	if v.turnsSinceFull >= fullRefreshEvery {
		mode, v.turnsSinceFull = hal.RefreshFull, 0
	}
	if !step.PageChanged {
		v.seg, v.dy = step.Segment, 0
		v.sel = selection{}
		a.invalidateWith(mode)
		v.persist(a)
		return
	}
	seg := 0
	if dir < 0 {
		seg = -1
	}
	v.load(a, step.Page, seg, mode)
}

func (v *readerView) goTo(a *App, page, seg int, focus string) {
	if page < 1 || page > v.card.PageCount {
		a.Toast(fmt.Sprintf(T("页码应在 1 到 %d 之间"), v.card.PageCount))
		return
	}
	v.toolbar, v.focus = false, focus
	v.load(a, page, max(0, seg), hal.RefreshFull)
}

// ---- geometry -------------------------------------------------------------------------

// origin is the screen position of the page's top-left corner.
func (v *readerView) origin() (ox, oy int, sw, sh float64) {
	l := v.cur.layout
	s := l.Segments[v.seg]
	return int(math.Round(l.OffsetX)), int(math.Round(s.OffsetY-s.Top)) - v.dy, l.ScaledW, l.ScaledH
}

func (v *readerView) window() image.Rectangle {
	s := v.cur.layout.Segments[v.seg]
	return image.Rect(0, int(math.Round(s.OffsetY)), int(math.Ceil(v.cur.layout.ViewW)), int(math.Round(s.OffsetY+s.Height)))
}

func (v *readerView) toScreen(r core.Rect) image.Rectangle {
	ox, oy, sw, sh := v.origin()
	return image.Rect(ox+int(r.X*sw), oy+int(r.Y*sh), ox+int(math.Ceil((r.X+r.W)*sw)), oy+int(math.Ceil((r.Y+r.H)*sh)))
}

func (v *readerView) toPage(x, y int) (float64, float64) {
	ox, oy, sw, sh := v.origin()
	return float64(x-ox) / sw, float64(y-oy) / sh
}

func (v *readerView) charAt(x, y int) int {
	nx, ny := v.toPage(x, y)
	_, _, sw, sh := v.origin()
	best, bestD := -1, 70.0
	for i, ch := range v.cur.chars {
		if ch.R == '\n' {
			continue
		}
		cx, cy := float64(ch.X0+ch.X1)/2, float64(ch.Y0+ch.Y1)/2
		if nx >= float64(ch.X0) && nx <= float64(ch.X1) && ny >= float64(ch.Y0) && ny <= float64(ch.Y1) {
			return i
		}
		if d := math.Hypot((nx-cx)*sw, (ny-cy)*sh); d < bestD {
			best, bestD = i, d
		}
	}
	return best
}

func isWordRune(r rune) bool {
	return (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'' || r == '-') && !unicode.Is(unicode.Han, r)
}

func (v *readerView) wordAt(i int) (int, int) {
	chars := v.cur.chars
	if !isWordRune(chars[i].R) {
		return i, i
	}
	s, e := i, i
	for s > 0 && isWordRune(chars[s-1].R) {
		s--
	}
	for e+1 < len(chars) && isWordRune(chars[e+1].R) {
		e++
	}
	return s, e
}

// rangeRects returns one rectangle per text line for a character range.
func (v *readerView) rangeRects(s, e int) []core.Rect {
	var out []core.Rect
	var cur *core.Rect
	flush := func() {
		if cur != nil {
			out = append(out, *cur)
			cur = nil
		}
	}
	for i := s; i <= e && i < len(v.cur.chars); i++ {
		ch := v.cur.chars[i]
		if ch.R == '\n' {
			flush()
			continue
		}
		x0, y0, x1, y1 := float64(ch.X0), float64(ch.Y0), float64(ch.X1), float64(ch.Y1)
		if cur != nil && math.Abs(y0-cur.Y) > cur.H*0.6 {
			flush()
		}
		if cur == nil {
			cur = &core.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
			continue
		}
		nx0, ny0 := math.Min(cur.X, x0), math.Min(cur.Y, y0)
		nx1, ny1 := math.Max(cur.X+cur.W, x1), math.Max(cur.Y+cur.H, y1)
		*cur = core.Rect{X: nx0, Y: ny0, W: nx1 - nx0, H: ny1 - ny0}
	}
	flush()
	return out
}

func (v *readerView) rangeText(s, e int) string {
	var sb strings.Builder
	var prev rune
	for i := s; i <= e && i < len(v.cur.chars); i++ {
		r := v.cur.chars[i].R
		if r == '\n' {
			if prev != 0 && !unicode.Is(unicode.Han, prev) && prev != ' ' && prev != '-' {
				sb.WriteRune(' ')
				prev = ' '
			}
			continue
		}
		sb.WriteRune(r)
		prev = r
	}
	return strings.TrimSpace(sb.String())
}

// ---- drawing --------------------------------------------------------------------------

func (v *readerView) draw(a *App, c gfx.Canvas) {
	if v.cur == nil {
		c.TextIn(image.Rect(0, a.h/2-40, a.w, a.h/2+40), fmt.Sprintf(T("正在打开《%s》…"), gfx.Ellipsize(v.card.Title, fBody, a.w-400)), fBody, gfx.Black, gfx.Center)
		a.iconButton(c, image.Rect(20, 16, 20+inkBtn, 16+inkBtn), "reader:back", "back", btnNormal, a.goBack)
		return
	}
	ox, oy, sw, _ := v.origin()
	win := v.window()
	c.Blit(v.cur.img, image.Pt(ox, oy), image.Point{}, win)

	for _, an := range v.anns {
		if an.Page != v.page || an.Kind != "highlight" {
			continue
		}
		for _, r := range an.Rects {
			c.Darken(v.toScreen(r).Intersect(win), highlightLv)
		}
	}
	if v.focus != "" && !strings.HasPrefix(v.focus, "a_") && !strings.HasPrefix(v.focus, "ink-") {
		for _, r := range v.matchRects(v.focus) {
			sr := v.toScreen(r).Intersect(win)
			c.Fill(image.Rect(sr.Min.X, sr.Max.Y, sr.Max.X, sr.Max.Y+5).Intersect(win), gfx.Black)
		}
	}
	draw := func(s library.Stroke) {
		w := math.Max(2, s.W*sw)
		for i, p := range s.Pts {
			x, y := float64(ox)+p[0]*sw, float64(oy)+p[1]*v.cur.layout.ScaledH
			if i == 0 {
				c.Disc(x, y, w/2, gfx.Black)
				continue
			}
			q := s.Pts[i-1]
			c.Line(float64(ox)+q[0]*sw, float64(oy)+q[1]*v.cur.layout.ScaledH, x, y, w, gfx.Black)
		}
	}
	for _, n := range v.notes {
		for _, s := range n.Strokes {
			draw(s)
		}
	}
	if v.stroking {
		draw(v.stroke)
	}
	if v.sel.active {
		for _, r := range v.rangeRects(v.sel.start, v.sel.end) {
			c.Invert(v.toScreen(r).Intersect(win))
		}
	}
	// outside the page window stays white (letterboxing, overlap of bars)
	segs := len(v.cur.layout.Segments)
	if s := v.cur.layout.Segments[v.seg]; s.OverlapPrev > 0 && v.dy == 0 {
		// ticks mark where the previous part ended: everything below is new
		y := int(s.OverlapPrev)
		c.Fill(image.Rect(0, y, 26, y+4), gfx.Black)
		c.Fill(image.Rect(a.w-26, y, a.w, y+4), gfx.Black)
	}
	for _, an := range v.anns {
		if an.Kind == "bookmark" && an.Page == v.page {
			for i := 0; i < 56; i++ { // folded corner
				c.Fill(image.Rect(a.w-56+i, 0, a.w, i+1).Intersect(image.Rect(a.w-56+i, i, a.w, i+1)), gfx.Black)
			}
			break
		}
	}
	label := fmt.Sprintf("%d / %d", v.page, v.card.PageCount)
	if segs > 1 {
		label += fmt.Sprintf(" · %d/%d", v.seg+1, segs)
	}
	lw := gfx.TextWidth(label, fTiny) + 20
	lr := image.Rect(a.w-lw-8, a.h-38, a.w-8, a.h-6)
	c.Fill(lr, gfx.White)
	c.TextIn(lr, label, fTiny, gfx.Black, gfx.Center)

	a.hit(c.Rect, "reader:page", func() { v.tapPage(a, a.tapX, a.tapY) })
	v.drawNoteMarkers(a, c)
	switch {
	case v.ink:
		v.drawInkBar(a, c)
	case v.sel.active && v.sel.done:
		v.drawSelectionBar(a, c)
	case v.adjust:
		v.drawViewButtons(a, c)
	case v.toolbar:
		v.drawToolbar(a, c)
	}
}

func (v *readerView) matchRects(query string) []core.Rect {
	fq := core.Fold(query)
	if len(fq) == 0 {
		return nil
	}
	text := make([]rune, len(v.cur.chars))
	for i, ch := range v.cur.chars {
		text[i] = unicode.ToLower(ch.R)
	}
	var out []core.Rect
	for _, at := range core.FindAll(text, fq, 50) {
		out = append(out, v.rangeRects(at, at+len(fq)-1)...)
	}
	return out
}

func (v *readerView) drawToolbar(a *App, c gfx.Canvas) {
	top := image.Rect(0, 0, a.w, barH)
	c.Fill(top, gfx.White)
	c.Fill(image.Rect(0, barH-lineW, a.w, barH), gfx.Black)
	a.hit(top, "reader:topbar", func() {})
	a.iconButton(c, image.Rect(20, 16, 20+inkBtn, 16+inkBtn), "reader:back", "back", btnNormal, a.goBack)
	c.TextIn(image.Rect(140, 16, a.w-24, 68), v.card.Title, fBody, gfx.Black, gfx.Left)
	sub := fmt.Sprintf(T("%s · 第 %d / %d 页"), T(core.TypeLabel(v.mode)), v.page, v.card.PageCount)
	if !v.cur.text {
		sub += T(" · 扫描页")
	}
	c.TextIn(image.Rect(140, 66, a.w-24, 108), sub, fTiny, gfx.Dark, gfx.Left)

	// The bottom bar has no words: bookmark, pen (handwriting and typed
	// notes), search, jump, the size of the page (books), turn the screen,
	// the front light.
	bot := image.Rect(0, a.h-barH-20, a.w, a.h)
	c.Fill(bot, gfx.White)
	c.Fill(image.Rect(0, bot.Min.Y, a.w, bot.Min.Y+lineW), gfx.Black)
	a.hit(bot, "reader:bottombar", func() {})
	type tb struct {
		id, icon string
		on       bool
		fn       func()
	}
	items := []tb{
		{"bookmark", "bookmark", v.bookmarkID() != "", func() { v.toggleBookmark(a) }},
		{"ink", "pen", false, func() { v.startInk(a) }},
		{"search", "search", false, func() { v.searchPrompt(a) }},
		{"goto", "goto", false, func() { v.gotoPrompt(a) }},
	}
	if v.mode != core.TypeScore {
		items = append(items, tb{"zoom", "zoom", v.pageView(a).Zoom > core.MinBookZoom, func() { v.startAdjust(a) }})
	}
	items = append(items,
		tb{"rotate", "rotate", false, func() { v.toggleRotation(a) }},
		tb{"light", "light", false, func() { v.toolbar = false; a.openLight() }})
	w := (a.w - 40 - (len(items)-1)*12) / len(items)
	for i, it := range items {
		x := 20 + i*(w+12)
		style := btnNormal
		if it.on {
			style = btnPrimary
		}
		a.iconButton(c, image.Rect(x, bot.Min.Y+22, x+w, bot.Min.Y+22+88), "reader:"+it.id, it.icon, style, it.fn)
	}
}

func (v *readerView) drawSelectionBar(a *App, c gfx.Canvas) {
	bot := image.Rect(0, a.h-barH-20, a.w, a.h)
	c.Fill(bot, gfx.White)
	c.Fill(image.Rect(0, bot.Min.Y, a.w, bot.Min.Y+lineW), gfx.Black)
	a.hit(bot, "reader:selbar", func() {})
	icons := []string{"highlight", "highlight-note", "search", "dict", "close"}
	ids := []string{"highlight", "note", "search", "dict", "cancel"}
	fns := []func(){
		func() { v.highlight(a, "") },
		func() {
			a.prompt("highlight-note", T("为这段高亮写笔记"), "", "", 400, false, func(s string) { v.highlight(a, s) })
		},
		func() {
			q := v.rangeText(v.sel.start, v.sel.end)
			v.sel = selection{}
			v.searchBook(a, q)
		},
		func() {
			q := v.rangeText(v.sel.start, v.sel.end)
			v.sel = selection{}
			a.invalidate()
			a.lookUp(q)
		},
		func() { v.sel = selection{}; a.invalidate() },
	}
	w := (a.w - 40 - (len(icons)-1)*12) / len(icons)
	for i := range icons {
		x := 20 + i*(w+12)
		style := btnNormal
		if i == 0 {
			style = btnPrimary
		}
		a.iconButton(c, image.Rect(x, bot.Min.Y+22, x+w, bot.Min.Y+22+88), "sel:"+ids[i], icons[i], style, fns[i])
	}
}

// ---- taps, long press, selection ----------------------------------------------------------

func (v *readerView) tapPage(a *App, x, y int) {
	if v.cur == nil || v.ink || v.adjust {
		return
	}
	if v.sel.active {
		v.sel = selection{}
		a.invalidate()
		return
	}
	if v.toolbar {
		v.toolbar = false
		a.invalidate()
		return
	}
	nx, ny := v.toPage(x, y)
	for _, an := range v.anns {
		if an.Page != v.page || an.Kind != "highlight" {
			continue
		}
		for _, r := range an.Rects {
			if nx >= r.X && nx <= r.X+r.W && ny >= r.Y && ny <= r.Y+r.H {
				v.openHighlight(a, an)
				return
			}
		}
	}
	switch core.TapZone(v.mode, float64(x)/float64(a.w), float64(y)/float64(a.h)) {
	case "prev":
		v.turn(a, -1)
	case "next":
		v.turn(a, 1)
	default:
		v.toolbar = true
		a.invalidate()
	}
}

func (v *readerView) longPress(a *App, x, y int) {
	if v.cur == nil || v.ink || v.loading {
		return
	}
	if v.adjust {
		a.longFired = false // a long press on a button of the view is a tap on it
		return
	}
	if !v.cur.text {
		// Scanned page: there is no text to select, offer handwriting instead.
		a.longFired = false
		a.dialog("scan-page", T("这一页是扫描图像"), T("扫描页没有文字层，无法选择或高亮文字。可以直接在页面上手写标注，笔迹会单独保存，不会修改 PDF。"), []dialogButton{
			{id: "cancel", label: T("取消")},
			{id: "ink", label: T("手写标注"), primary: true, fn: func() { v.startInk(a) }},
		}, nil)
		return
	}
	i := v.charAt(x, y)
	if i < 0 {
		a.longFired = false
		return
	}
	s, e := v.wordAt(i)
	v.toolbar = false
	v.sel = selection{active: true, anchorS: s, anchorE: e, start: s, end: e}
	a.invalidateWith(hal.RefreshFast)
}

func (v *readerView) selectDrag(a *App, x, y int) {
	if !v.sel.active || v.sel.done || v.cur == nil {
		return
	}
	i := v.charAt(x, y)
	if i < 0 {
		return
	}
	s, e := min(v.sel.anchorS, i), max(v.sel.anchorE, i)
	if s != v.sel.start || e != v.sel.end {
		v.sel.start, v.sel.end = s, e
		a.invalidateWith(hal.RefreshFast)
	}
}

func (v *readerView) selectEnd(a *App) {
	if v.sel.active && !v.sel.done {
		v.sel.done = true
		a.scopeChanged()
		a.invalidate()
	}
}

// reloadAnnotations reads the highlights, notes and bookmarks again. The
// handwriting is not read back: what the view holds is what it last saved.
func (v *readerView) reloadAnnotations(a *App) {
	v.anns, _ = a.env.Lib.BookAnnotations(v.card.ID)
}

func (v *readerView) highlight(a *App, note string) {
	if !v.sel.active {
		return
	}
	text := v.rangeText(v.sel.start, v.sel.end)
	_, err := a.env.Lib.CreateAnnotation(v.card.ID, library.NewAnnotation{Kind: "highlight", Page: v.page, Text: text, Note: note,
		Start: v.sel.start, End: v.sel.end, Rects: v.rangeRects(v.sel.start, v.sel.end)})
	v.sel = selection{}
	if err != nil {
		a.Toast(userMessage(err))
		return
	}
	v.reloadAnnotations(a)
	a.invalidate()
}

func (v *readerView) openHighlight(a *App, an core.Annotation) {
	body := an.Text
	if an.Note != "" {
		body += T("\n\n笔记：") + an.Note
	}
	a.dialog("highlight", fmt.Sprintf(T("%s · 第 %d 页"), T("高亮"), an.Page), body, []dialogButton{
		{id: "edit", label: T("编辑笔记"), fn: func() {
			a.prompt("highlight-edit", T("编辑笔记"), an.Note, "", 400, false, func(s string) {
				if err := a.env.Lib.UpdateAnnotation(v.card.ID, an.ID, s); err != nil {
					a.Toast(userMessage(err))
				}
				v.reloadAnnotations(a)
				a.invalidate()
			})
		}},
		{id: "delete", label: T("删除高亮"), fn: func() {
			if err := a.env.Lib.DeleteAnnotation(v.card.ID, an.ID); err != nil {
				a.Toast(userMessage(err))
			}
			v.reloadAnnotations(a)
			a.invalidate()
		}},
		{id: "close", label: T("关闭")},
	}, nil)
}

func (v *readerView) bookmarkID() string {
	for _, an := range v.anns {
		if an.Kind == "bookmark" && an.Page == v.page {
			return an.ID
		}
	}
	return ""
}

func (v *readerView) toggleBookmark(a *App) {
	var err error
	msg := T("已添加书签")
	if id := v.bookmarkID(); id != "" {
		err, msg = a.env.Lib.DeleteAnnotation(v.card.ID, id), T("已取消书签")
	} else {
		_, err = a.env.Lib.CreateAnnotation(v.card.ID, library.NewAnnotation{Kind: "bookmark", Page: v.page, Segment: v.seg})
	}
	if err != nil {
		msg = userMessage(err)
	}
	v.reloadAnnotations(a)
	v.toolbar = false
	a.Toast(msg)
}

// gotoPrompt opens the line of pages; the bookmarks are marked on it.
func (v *readerView) gotoPrompt(a *App) {
	var marks []int
	for _, an := range v.anns {
		if an.Kind == "bookmark" {
			marks = append(marks, an.Page)
		}
	}
	total := v.card.PageCount
	v.toolbar = false
	a.openJump(jumpSpec{id: "jump", cur: v.page, lo: 1, hi: total, marks: marks, promptI: "goto-page",
		ask:   fmt.Sprintf(T("跳到第几页（1 - %d）"), total),
		label: func(n int) string { return fmt.Sprintf(T("第 %d / %d 页"), n, total) },
		jump:  func(n int) { v.goTo(a, n, 0, "") }})
}

func (v *readerView) searchPrompt(a *App) {
	a.prompt("book-search-input", T("在本书中搜索"), "", T("输入关键词"), 80, false, func(s string) { v.searchBook(a, s) })
}

// searchBook lists the pages of this book that contain the query.
func (v *readerView) searchBook(a *App, query string) {
	q := core.NormalizeQuery(query)
	if q == "" {
		a.invalidate()
		return
	}
	lib, id := a.env.Lib, v.card.ID
	v.toolbar = false
	a.async(func() any { return lib.Search(q, "body", id, 200) }, func(res any) {
		if !v.open {
			return
		}
		r := res.(library.SearchResult)
		page := 0
		const per = 8
		a.openOverlay(&overlay{id: "book-search", onClose: func() {}, draw: func(c gfx.Canvas) {
			box := image.Rect(margin, 100, a.w-margin, min(a.h-100, 100+200+per*112+110))
			a.hit(c.Rect, "book-search:outside", func() { a.closeOverlay("book-search") })
			drawPanel(c, box)
			a.hit(box, "book-search:box", func() {})
			c.TextIn(image.Rect(box.Min.X+32, box.Min.Y+20, box.Max.X-220, box.Min.Y+84), fmt.Sprintf(T("“%s” · %d 页"), q, len(r.Body)), fBody, gfx.Black, gfx.Left)
			a.button(c, image.Rect(box.Max.X-200, box.Min.Y+16, box.Max.X-24, box.Min.Y+88), "book-search:close", T("关闭"), btnNormal, func() { a.closeOverlay("book-search") })
			y := box.Min.Y + 110
			if len(r.Body) == 0 {
				msg := T("这本书里没有找到。")
				if r.Indexing || !v.card.Indexed {
					msg = T("这本书还在建立索引，请稍后再试。")
				} else if !v.card.TextLayer {
					msg = T("这本书是扫描件，没有可搜索的文字。")
				}
				c.Paragraph(box.Min.X+32, y, box.Dx()-64, msg, fBody, gfx.Black, 4)
				return
			}
			for i := page * per; i < len(r.Body) && i < (page+1)*per; i++ {
				h := r.Body[i]
				row := image.Rect(box.Min.X+24, y, box.Max.X-24, y+100)
				outline(c, row, gfx.Black)
				c.TextIn(image.Rect(row.Min.X+16, y, row.Min.X+190, y+100), fmt.Sprintf(T("第 %d 页"), h.Page), fSmall, gfx.Black, gfx.Left)
				c.TextIn(image.Rect(row.Min.X+200, y, row.Max.X-16, y+100), h.Snippet.Before+"【"+h.Snippet.Match+"】"+h.Snippet.After, fSmall, gfx.Dark, gfx.Left)
				a.hit(row, fmt.Sprintf("book-search:hit:%d", h.Page), func() {
					a.closeOverlay("book-search")
					v.goTo(a, h.Page, 0, q)
				})
				y += 112
			}
			pages := (len(r.Body) + per - 1) / per
			if pages > 1 {
				a.pager(c, box.Max.Y-96, "book-search", page, pages, func(d int) {
					page = min(max(0, page+d), pages-1)
					a.invalidate()
				})
			}
		}})
	})
}
