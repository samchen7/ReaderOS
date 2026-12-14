package ui

import (
	"fmt"
	"image"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"

	"readeros/internal/core"
	"readeros/internal/gfx"
	"readeros/internal/hal"
	"readeros/internal/library"
)

// Handwriting. Each time the user writes on a page (from "pen" to "done")
// makes one note: its strokes and, when the text button was used, a typed
// text that belongs to them. The notes written earlier are the page's
// history; the eraser works on this session's note or on the history.

const (
	inkBtn = 88 // side of an icon button in the handwriting bar
	inkGap = 12

	// A stroke becomes a straight line from its first point to the finger
	// when the finger rests for App.lineHold: it rests while it stays within
	// lineSlop pixels. Shorter strokes than lineMin are left alone.
	lineSlop = 18
	lineMin  = 60

	inkFrameGap = 80 * time.Millisecond // between two pictures of a moving line or of erasing
)

// eraserRadius are the three eraser sizes, in pixels.
var eraserRadius = [3]float64{14, 30, 56}

// pacer limits how often something that follows the finger is redrawn.
type pacer struct {
	shown time.Time
	timer bool
}

// pace asks for a fast redraw now, or once gap has passed since the last
// one: the picture is never more than gap behind, and no redraw is queued
// behind another.
func (a *App) pace(p *pacer, gap time.Duration) {
	wait := gap - time.Since(p.shown)
	if wait <= 0 {
		p.shown = time.Now()
		a.invalidateWith(hal.RefreshFast)
		return
	}
	if p.timer {
		return
	}
	p.timer = true
	time.AfterFunc(wait, func() {
		a.Post(func() {
			p.timer = false
			p.shown = time.Now()
			a.invalidateWith(hal.RefreshFast)
		})
	})
}

func cloneNotes(in []library.InkNote) []library.InkNote {
	out := make([]library.InkNote, 0, len(in))
	for _, n := range in {
		if len(n.Strokes) == 0 && n.Text == "" {
			continue
		}
		n.Strokes = append([]library.Stroke(nil), n.Strokes...)
		out = append(out, n)
	}
	return out
}

// textLen counts the characters of a typed note; blanks do not count.
func textLen(s string) int {
	n := 0
	for _, r := range s {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

// inkSummary is the line a handwritten note gets in a list: how many strokes
// it has, or, once it has text, how long the text is and the text.
func inkSummary(strokes int, text string) string {
	if text == "" {
		return fmt.Sprintf(T("手写标注（%d 笔）"), strokes)
	}
	return fmt.Sprintf(T("%d 字：%s"), textLen(text), text)
}

// strokeCount is the number of handwritten strokes on the page.
func (v *readerView) strokeCount() int {
	n := 0
	for _, note := range v.notes {
		n += len(note.Strokes)
	}
	return n
}

func (v *readerView) noteIndex(id string) int {
	for i, n := range v.notes {
		if n.ID == id {
			return i
		}
	}
	return -1
}

// sessionNote is the note this writing session adds to; the first stroke or
// text of a session creates it.
func (v *readerView) sessionNote() *library.InkNote {
	if v.session < 0 || v.session >= len(v.notes) {
		now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		v.notes = append(v.notes, library.InkNote{ID: library.NewInkNoteID(), CreatedAt: now, UpdatedAt: now})
		v.session = len(v.notes) - 1
	}
	return &v.notes[v.session]
}

func (v *readerView) sessionStrokes() int {
	if v.session < 0 || v.session >= len(v.notes) {
		return 0
	}
	return len(v.notes[v.session].Strokes)
}

func (v *readerView) startInk(a *App) {
	v.toolbar, v.ink, v.eraser, v.session = false, true, false, -1
	a.invalidate()
}

func (v *readerView) endInk(a *App) {
	v.endSession(a)
	v.ink, v.eraser = false, false
	a.invalidate()
}

// endSession closes the writing session of the page. A note that got text
// but no stroke is a plain note of the page and is stored as one.
func (v *readerView) endSession(a *App) {
	i := v.session
	v.session = -1
	if i < 0 || i >= len(v.notes) {
		return
	}
	n := v.notes[i]
	if len(n.Strokes) > 0 || n.Text == "" {
		return
	}
	v.notes = append(v.notes[:i], v.notes[i+1:]...)
	v.saveInk(a)
	if _, err := a.env.Lib.CreateAnnotation(v.card.ID, library.NewAnnotation{Kind: "note", Page: v.page, Note: n.Text}); err != nil {
		a.Toast(userMessage(err))
		return
	}
	v.reloadAnnotations(a)
	a.Toast(T("笔记已保存"))
}

// saveInk stores the notes of the page. Notes that are empty now are
// dropped, except the one that is being written.
func (v *readerView) saveInk(a *App) {
	kept, session := v.notes[:0], -1
	for i, n := range v.notes {
		if len(n.Strokes) == 0 && n.Text == "" && i != v.session {
			continue
		}
		if i == v.session {
			session = len(kept)
		}
		kept = append(kept, n)
	}
	v.notes, v.session = kept, session
	lib, id, page := a.env.Lib, v.card.ID, v.page
	notes := cloneNotes(v.notes)
	if len(notes) == 0 {
		delete(v.inkNotes, page)
	} else {
		v.inkNotes[page] = notes
	}
	a.bg("handwriting", func() error { return lib.SetInkNotes(id, page, notes) })
}

// ---- the bar ----------------------------------------------------------------------------

func (v *readerView) inkBarH() int {
	if v.eraser {
		return barH + 104
	}
	return barH
}

func (v *readerView) drawInkBar(a *App, c gfx.Canvas) {
	top := image.Rect(0, 0, a.w, v.inkBarH())
	c.Fill(top, gfx.White)
	c.Fill(image.Rect(0, top.Max.Y-lineW, a.w, top.Max.Y), gfx.Black)
	a.hit(top, "reader:inkbar", func() {})
	x, y := 20, (barH-inkBtn)/2
	btn := func(id, icon string, style btnStyle, fn func()) {
		a.iconButton(c, image.Rect(x, y, x+inkBtn, y+inkBtn), id, icon, style, fn)
		x += inkBtn + inkGap
	}
	on := func(active bool) btnStyle {
		if active {
			return btnPrimary
		}
		return btnNormal
	}
	able := func(ok bool) btnStyle {
		if ok {
			return btnNormal
		}
		return btnDisabled
	}
	btn("ink:done", "check", btnPrimary, func() { v.endInk(a) })
	btn("ink:undo", "undo", able(v.sessionStrokes() > 0), func() {
		n := v.sessionNote()
		n.Strokes = n.Strokes[:len(n.Strokes)-1]
		v.saveInk(a)
		a.invalidate()
	})
	btn("ink:clear", "trash", able(len(v.notes) > 0), func() {
		a.confirm("ink-clear", T("清除本页手写？"), T("这一页的全部笔迹将被删除。"), T("清除"), func() {
			v.notes, v.session = nil, -1
			v.saveInk(a)
			a.invalidate()
		})
	})
	x = a.w - 20 - 3*inkBtn - 2*inkGap
	btn("ink:history", "history", btnNormal, func() { v.openHistory(a) })
	btn("ink:text", "text", on(v.session >= 0 && v.session < len(v.notes) && v.notes[v.session].Text != ""), func() { v.editText(a) })
	btn("ink:eraser", "eraser", on(v.eraser), func() {
		v.eraser = !v.eraser
		// what is there to erase: this session's strokes, or else the earlier ones
		v.eraseOld = v.sessionStrokes() == 0
		a.invalidate()
	})
	if !v.eraser {
		return
	}
	// second row: what the eraser works on, and its size
	x, y = 20, barH+4
	for _, o := range []struct {
		id, label string
		old       bool
	}{{"ink:erase-new", T("本次笔记"), false}, {"ink:erase-old", T("历史笔记"), true}} {
		w := gfx.TextWidth(o.label, fSmall) + 56
		a.button(c, image.Rect(x, y, x+w, y+inkBtn), o.id, o.label, on(v.eraseOld == o.old), func() {
			v.eraseOld = o.old
			a.invalidate()
		})
		x += w + inkGap
	}
	x = a.w - 20 - 3*inkBtn - 2*inkGap
	for i, icon := range []string{"dot-s", "dot-m", "dot-l"} {
		btn(fmt.Sprintf("ink:size-%d", i), icon, on(v.eraseSize == i), func() {
			v.eraseSize = i
			a.invalidate()
		})
	}
}

// editText types the text of this session's note.
func (v *readerView) editText(a *App) {
	initial := ""
	if v.session >= 0 && v.session < len(v.notes) {
		initial = v.notes[v.session].Text
	}
	a.prompt("page-note", fmt.Sprintf(T("第 %d 页的笔记"), v.page), initial, T("写点什么"), 400, false, func(s string) {
		v.sessionNote().Text = strings.TrimSpace(s)
		v.saveInk(a)
		a.invalidate()
	})
}

// ---- notes with text on the page ----------------------------------------------------------

// noteMarker is where the small text sign of a note is drawn: beside the
// upper right end of its strokes.
func (v *readerView) noteMarker(n library.InkNote, slot int) image.Rectangle {
	win := v.window()
	const side = 40
	at := image.Pt(win.Max.X-side-12, win.Min.Y+12+slot*(side+10))
	if len(n.Strokes) > 0 {
		maxX, minY := 0.0, 1.0
		for _, s := range n.Strokes {
			for _, p := range s.Pts {
				maxX, minY = math.Max(maxX, p[0]), math.Min(minY, p[1])
			}
		}
		ox, oy, sw, sh := v.origin()
		at = image.Pt(ox+int(maxX*sw)+8, oy+int(minY*sh)-side/2)
	}
	at.X = min(max(at.X, win.Min.X+4), win.Max.X-side-4)
	at.Y = min(max(at.Y, win.Min.Y+4), win.Max.Y-side-4)
	return image.Rect(at.X, at.Y, at.X+side, at.Y+side)
}

// drawNoteMarkers marks the handwritten notes that have text; outside the
// handwriting mode a tap on a mark opens the note.
func (v *readerView) drawNoteMarkers(a *App, c gfx.Canvas) {
	slot := 0
	for _, n := range v.notes {
		if n.Text == "" {
			continue
		}
		r := v.noteMarker(n, slot)
		if len(n.Strokes) == 0 {
			slot++
		}
		c.RoundFill(r, 10, gfx.Black)
		drawIcon(c, r.Inset(8), "text", gfx.White)
		if !v.ink {
			id := n.ID
			a.hit(r.Inset(-20), "inknote:"+id, func() { v.openInkNote(a, id) })
		}
	}
}

func (v *readerView) setNoteText(a *App, id, text string) {
	if i := v.noteIndex(id); i >= 0 {
		v.notes[i].Text = strings.TrimSpace(text)
		v.saveInk(a)
		a.invalidate()
	}
}

func (v *readerView) deleteNote(a *App, id string) {
	i := v.noteIndex(id)
	if i < 0 {
		return
	}
	v.notes = append(v.notes[:i], v.notes[i+1:]...)
	switch {
	case v.session == i:
		v.session = -1
	case v.session > i:
		v.session--
	}
	v.saveInk(a)
	a.invalidate()
}

func (v *readerView) openInkNote(a *App, id string) {
	i := v.noteIndex(id)
	if i < 0 {
		return
	}
	n := v.notes[i]
	a.dialog("ink-note", fmt.Sprintf(T("%s · 第 %d 页"), T("手写"), v.page), n.Text, []dialogButton{
		{id: "edit", label: T("编辑笔记"), fn: func() {
			a.prompt("ink-note-edit", T("编辑笔记"), n.Text, "", 400, false, func(s string) { v.setNoteText(a, id, s) })
		}},
		{id: "delete", label: T("删除"), fn: func() {
			a.confirm("ink-note-delete", T("删除这条手写标注？"), T("笔迹和文字都会删除，无法恢复。"), T("删除"), func() { v.deleteNote(a, id) })
		}},
		{id: "close", label: T("关闭")},
	}, nil)
}

// ---- history --------------------------------------------------------------------------------

type historyRow struct {
	at, summary string
	session     bool
	edit, del   func()
}

// historyRows lists what was noted on this page, newest first: the
// handwritten notes and the typed notes of the page.
func (v *readerView) historyRows(a *App) []historyRow {
	var rows []historyRow
	for i, n := range v.notes {
		if len(n.Strokes) == 0 && n.Text == "" {
			continue
		}
		id := n.ID
		rows = append(rows, historyRow{at: n.CreatedAt, summary: inkSummary(len(n.Strokes), n.Text), session: i == v.session,
			edit: func() {
				a.prompt("history-text", T("编辑笔记"), n.Text, T("写点什么"), 400, false, func(s string) { v.setNoteText(a, id, s) })
			},
			del: func() {
				a.confirm("history-delete", T("删除这条手写标注？"), T("笔迹和文字都会删除，无法恢复。"), T("删除"), func() { v.deleteNote(a, id) })
			}})
	}
	for _, an := range v.anns {
		if an.Kind != "note" || an.Page != v.page {
			continue
		}
		rows = append(rows, historyRow{at: an.CreatedAt, summary: fmt.Sprintf(T("%d 字：%s"), textLen(an.Note), an.Note),
			edit: func() {
				a.prompt("history-text", T("编辑笔记"), an.Note, T("写点什么"), 400, false, func(s string) {
					if err := a.env.Lib.UpdateAnnotation(v.card.ID, an.ID, s); err != nil {
						a.Toast(userMessage(err))
					}
					v.reloadAnnotations(a)
					a.invalidate()
				})
			},
			del: func() {
				a.confirm("history-delete", T("删除这条笔记？"), T("删除后无法恢复。"), T("删除"), func() {
					if err := a.env.Lib.DeleteAnnotation(v.card.ID, an.ID); err != nil {
						a.Toast(userMessage(err))
					}
					v.reloadAnnotations(a)
					a.invalidate()
				})
			}})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].session != rows[j].session {
			return rows[i].session
		}
		return rows[i].at > rows[j].at
	})
	return rows
}

// openHistory shows the notes of this page; each can get its text changed
// or be deleted.
func (v *readerView) openHistory(a *App) {
	page := 0
	const rowH, per = 124, 6
	a.openOverlay(&overlay{id: "history", onClose: func() {}, draw: func(c gfx.Canvas) {
		rows := v.historyRows(a)
		pages := max(1, (len(rows)+per-1)/per)
		page = min(page, pages-1)
		shown := min(per, max(1, len(rows)))
		bw := min(a.w-2*margin, 1100)
		bh := 36 + 70 + 16 + shown*rowH + 24
		if pages > 1 {
			bh += 96
		}
		x0, y0 := (a.w-bw)/2, max(20, (a.h-bh)/2)
		box := image.Rect(x0, y0, x0+bw, y0+bh)
		a.hit(c.Rect, "history:outside", func() { a.closeOverlay("history") })
		drawPanel(c, box)
		a.hit(box, "history:box", func() {})
		c.TextIn(image.Rect(x0+48, y0+36, box.Max.X-150, y0+106), fmt.Sprintf(T("第 %d 页的笔记"), v.page), fTitle-8, gfx.Black, gfx.Left)
		a.iconButton(c, image.Rect(box.Max.X-48-80, y0+30, box.Max.X-48, y0+110), "history:close", "close", btnFlat, func() { a.closeOverlay("history") })
		y := y0 + 36 + 70 + 16
		if len(rows) == 0 {
			c.TextIn(image.Rect(x0+48, y, box.Max.X-48, y+rowH-12), T("这一页还没有笔记。"), fBody, gfx.Dark, gfx.Left)
			return
		}
		for i := page * per; i < len(rows) && i < (page+1)*per; i++ {
			row := rows[i]
			r := image.Rect(x0+48, y, box.Max.X-48, y+rowH-12)
			outline(c, r, gfx.Black)
			when := core.FormatTime(row.at)
			if row.session {
				when = T("本次笔记")
			}
			textW := r.Dx() - 40 - 2*inkBtn - inkGap - 20
			c.TextIn(image.Rect(r.Min.X+20, r.Min.Y+8, r.Min.X+20+textW, r.Min.Y+50), when, fTiny, gfx.Dark, gfx.Left)
			c.TextIn(image.Rect(r.Min.X+20, r.Min.Y+50, r.Min.X+20+textW, r.Max.Y-8), gfx.Ellipsize(row.summary, fSmall, textW), fSmall, gfx.Black, gfx.Left)
			by := r.Min.Y + (r.Dy()-inkBtn)/2
			a.iconButton(c, image.Rect(r.Max.X-12-2*inkBtn-inkGap, by, r.Max.X-12-inkBtn-inkGap, by+inkBtn), fmt.Sprintf("history:edit:%d", i), "text", btnNormal, row.edit)
			a.iconButton(c, image.Rect(r.Max.X-12-inkBtn, by, r.Max.X-12, by+inkBtn), fmt.Sprintf("history:delete:%d", i), "trash", btnNormal, row.del)
			y += rowH
		}
		if pages > 1 {
			py := box.Max.Y - 24 - 76
			a.iconButton(c, image.Rect(x0+48, py, x0+48+160, py+76), "history:prev", "back", btnNormal, func() { page = max(0, page-1); a.invalidate() })
			a.iconButton(c, image.Rect(box.Max.X-48-160, py, box.Max.X-48, py+76), "history:next", "forward", btnNormal, func() { page = min(pages-1, page+1); a.invalidate() })
			c.TextIn(image.Rect(x0+220, py, box.Max.X-220, py+76), fmt.Sprintf("%d / %d", page+1, pages), fSmall, gfx.Black, gfx.Center)
		}
	}})
}

// ---- pen and eraser -----------------------------------------------------------------------------

func (v *readerView) inkBegin(a *App, x, y int) bool {
	if v.cur == nil || y < v.inkBarH() || !image.Pt(x, y).In(v.window()) {
		return false
	}
	if v.eraser {
		v.erasing, v.erased = true, false
		v.erase(a, x, y)
		return true
	}
	nx, ny := v.toPage(x, y)
	v.stroking, v.line = true, false
	v.stroke = library.Stroke{W: inkWidth, Pts: [][2]float64{{nx, ny}}}
	v.restX, v.restY, v.restAt = x, y, time.Now()
	v.watchRest(a)
	return true
}

// watchRest turns the stroke into a straight line once the finger has
// rested for App.lineHold. One timer follows the stroke: it is set again
// for the time that is left whenever the finger has moved on meanwhile.
func (v *readerView) watchRest(a *App) {
	v.restSeq++
	seq := v.restSeq
	var check func()
	check = func() {
		if !v.stroking || v.line || seq != v.restSeq {
			return
		}
		wait := a.lineHold - time.Since(v.restAt)
		if wait <= 0 {
			if v.snapLine(a) {
				return
			}
			v.restAt, wait = time.Now(), a.lineHold
		}
		time.AfterFunc(wait, func() { a.Post(check) })
	}
	time.AfterFunc(a.lineHold, func() { a.Post(check) })
}

// snapLine replaces what was drawn so far by the line from its first point
// to the finger. From then on the line follows the finger until it lifts.
func (v *readerView) snapLine(a *App) bool {
	p0, p1 := v.stroke.Pts[0], v.stroke.Pts[len(v.stroke.Pts)-1]
	_, _, sw, sh := v.origin()
	if math.Hypot((p1[0]-p0[0])*sw, (p1[1]-p0[1])*sh) < lineMin {
		return false
	}
	v.line = true
	v.stroke.Pts = [][2]float64{p0, p1}
	a.invalidateWith(hal.RefreshFast) // the redraw takes the wobbly stroke away
	return true
}

// inkMove draws the new segment straight onto the panel with a fast refresh:
// handwriting must not wait for a full redraw.
func (v *readerView) inkMove(a *App, x, y int) {
	if v.erasing {
		v.erase(a, x, y)
		return
	}
	if !v.stroking {
		return
	}
	nx, ny := v.toPage(x, y)
	if nx < 0 || nx > 1 || ny < 0 || ny > 1 {
		return
	}
	if abs(x-v.restX) > lineSlop || abs(y-v.restY) > lineSlop {
		v.restX, v.restY, v.restAt = x, y, time.Now()
	}
	if v.line {
		v.stroke.Pts[1] = [2]float64{nx, ny}
		a.pace(&v.inkPace, inkFrameGap)
		return
	}
	last := v.stroke.Pts[len(v.stroke.Pts)-1]
	v.stroke.Pts = append(v.stroke.Pts, [2]float64{nx, ny})
	ox, oy, sw, sh := v.origin()
	w := math.Max(2, v.stroke.W*sw)
	r := a.front.Line(float64(ox)+last[0]*sw, float64(oy)+last[1]*sh, float64(x), float64(y), w, gfx.Black)
	if !r.Empty() {
		_ = a.env.Display.Present(a.front.Gray, r, hal.RefreshFast)
		a.shownFast(r)
	}
}

func (v *readerView) inkEnd(a *App) {
	if v.erasing {
		v.erasing = false
		if v.erased {
			v.saveInk(a)
		}
		a.invalidateWith(hal.RefreshFast)
		return
	}
	if !v.stroking {
		return
	}
	v.stroking, v.line = false, false
	n := v.sessionNote()
	n.Strokes = append(n.Strokes, v.stroke)
	v.stroke = library.Stroke{}
	v.saveInk(a)
	a.invalidateWith(hal.RefreshFast)
}

// erase removes what lies under the eraser at a screen position, from this
// session's note or from the earlier ones.
func (v *readerView) erase(a *App, x, y int) {
	ox, oy, sw, sh := v.origin()
	cx, cy, r := float64(x-ox), float64(y-oy), eraserRadius[v.eraseSize]
	changed := false
	for i := range v.notes {
		if (i == v.session) == v.eraseOld {
			continue
		}
		if strokes, ok := eraseStrokes(v.notes[i].Strokes, cx, cy, r, sw, sh); ok {
			v.notes[i].Strokes, changed = strokes, true
		}
	}
	if changed {
		v.erased = true
		a.pace(&v.inkPace, inkFrameGap)
	}
}

// eraseStrokes cuts the circle (cx, cy, r), in pixels of a page that is sw
// by sh pixels, out of the strokes. A stroke that is cut through becomes two.
func eraseStrokes(strokes []library.Stroke, cx, cy, r, sw, sh float64) ([]library.Stroke, bool) {
	var out []library.Stroke
	changed := false
	for si, s := range strokes {
		// far away: nothing to do
		hit := false
		pad := r + s.W*sw
		for i, p := range s.Pts {
			x, y := p[0]*sw, p[1]*sh
			if i > 0 {
				q := s.Pts[i-1]
				if segDist(q[0]*sw, q[1]*sh, x, y, cx, cy) <= pad {
					hit = true
					break
				}
			} else if math.Hypot(x-cx, y-cy) <= pad && len(s.Pts) == 1 {
				hit = true
			}
		}
		if !hit {
			if changed {
				out = append(out, s)
			}
			continue
		}
		if !changed {
			out = append(out, strokes[:si]...)
			changed = true
		}
		for _, part := range cutPath(s.Pts, cx, cy, pad, sw, sh) {
			out = append(out, library.Stroke{W: s.W, Pts: part})
		}
	}
	if !changed {
		return strokes, false
	}
	return out, true
}

// segDist is the distance from the point (px, py) to the segment a–b.
func segDist(ax, ay, bx, by, px, py float64) float64 {
	dx, dy := bx-ax, by-ay
	l2 := dx*dx + dy*dy
	if l2 == 0 {
		return math.Hypot(px-ax, py-ay)
	}
	t := math.Min(1, math.Max(0, ((px-ax)*dx+(py-ay)*dy)/l2))
	return math.Hypot(px-ax-t*dx, py-ay-t*dy)
}

// cutPath returns the parts of a path (normalized points) that lie outside
// the circle; the cuts get points of their own on the circle's edge, so
// that a long straight line keeps both of its ends.
func cutPath(pts [][2]float64, cx, cy, r, sw, sh float64) [][][2]float64 {
	inside := func(p [2]float64) bool { return math.Hypot(p[0]*sw-cx, p[1]*sh-cy) <= r }
	if len(pts) == 1 {
		if inside(pts[0]) {
			return nil
		}
		return [][][2]float64{pts}
	}
	var parts [][][2]float64
	var cur [][2]float64
	flush := func() {
		if len(cur) >= 2 {
			parts = append(parts, cur)
		}
		cur = nil
	}
	if !inside(pts[0]) {
		cur = [][2]float64{pts[0]}
	}
	for i := 1; i < len(pts); i++ {
		a, b := pts[i-1], pts[i]
		ax, ay, bx, by := a[0]*sw, a[1]*sh, b[0]*sw, b[1]*sh
		dx, dy := bx-ax, by-ay
		// |a + t·d − c|² = r²
		qa := dx*dx + dy*dy
		qb := 2 * ((ax-cx)*dx + (ay-cy)*dy)
		qc := (ax-cx)*(ax-cx) + (ay-cy)*(ay-cy) - r*r
		t0, t1 := 2.0, -1.0 // no crossing
		if disc := qb*qb - 4*qa*qc; qa > 0 && disc > 0 {
			sq := math.Sqrt(disc)
			t0, t1 = (-qb-sq)/(2*qa), (-qb+sq)/(2*qa)
		}
		at := func(t float64) [2]float64 { return [2]float64{a[0] + (b[0]-a[0])*t, a[1] + (b[1]-a[1])*t} }
		ina, inb := inside(a), inside(b)
		switch {
		case !ina && !inb && t0 > 0 && t1 < 1 && t0 < t1: // passes through
			cur = append(cur, at(t0))
			flush()
			cur = [][2]float64{at(t1), b}
		case !ina && !inb:
			cur = append(cur, b)
		case !ina && inb: // goes in
			if t0 > 0 && t0 <= 1 {
				cur = append(cur, at(t0))
			}
			flush()
		case ina && !inb: // comes out
			if t1 >= 0 && t1 < 1 {
				cur = [][2]float64{at(t1), b}
			} else {
				cur = [][2]float64{b}
			}
		}
	}
	flush()
	return parts
}
