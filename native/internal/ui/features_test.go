package ui

import (
	"image"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"readeros/internal/core"
	"readeros/internal/hal"
	"readeros/internal/pinyin"
)

// wait runs the UI for a while: timers fire and their results are handled.
func (h *harness) wait(d time.Duration) {
	h.t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		h.app.Step()
		time.Sleep(2 * time.Millisecond)
	}
	h.settle()
}

// ---- brightness -----------------------------------------------------------------------------

// slowLight is a hardware service whose frontlight call takes a while, as
// the real one does, and that notes how it is used.
type slowLight struct {
	Hardware
	mu                             sync.Mutex
	active, most, calls, snapshots int
}

func (s *slowLight) SetFrontlight(level int) error {
	s.mu.Lock()
	s.active++
	s.calls++
	s.most = max(s.most, s.active)
	s.mu.Unlock()
	time.Sleep(40 * time.Millisecond)
	err := s.Hardware.SetFrontlight(level)
	s.mu.Lock()
	s.active--
	s.mu.Unlock()
	return err
}

func (s *slowLight) Snapshot() (hal.Snapshot, error) {
	s.mu.Lock()
	s.snapshots++
	s.mu.Unlock()
	return s.Hardware.Snapshot()
}

// TestBrightnessBurst: tapping "+" faster than the hardware and the panel
// can follow must not queue work: one hardware call at a time, the last
// level wins, and the bar is redrawn a few times, not once per tap.
func TestBrightnessBurst(t *testing.T) {
	slow := &slowLight{}
	h := newHarness(t, hopts{env: func(e *Env) { slow.Hardware = e.HW; e.HW = slow }})
	h.tap("tab:settings")
	h.tap("brightness:set:1")
	h.wait(flFrameGap + 50*time.Millisecond)
	r, ok := h.rect("brightness:up")
	h.want(ok, "brightness control missing")
	x, y := (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2
	slow.mu.Lock()
	slow.calls, slow.most, slow.snapshots = 0, 0, 0
	slow.mu.Unlock()
	from := len(h.disp.Updates())
	began := time.Now()
	const taps = 10
	for i := 0; i < taps; i++ {
		h.touch(hal.TouchDown, x, y)
		h.touch(hal.TouchUp, x, y)
		h.app.Step()
		time.Sleep(8 * time.Millisecond)
	}
	burst := time.Since(began)
	h.want(h.app.hw.Frontlight == 1+taps, "the bar must follow every tap at once: %d", h.app.hw.Frontlight)
	during := h.modes(from)
	h.wait(flFrameGap + 200*time.Millisecond)
	h.want(h.sim.State().Frontlight == 1+taps, "the last level must reach the hardware: %d", h.sim.State().Frontlight)
	slow.mu.Lock()
	calls, most, snaps := slow.calls, slow.most, slow.snapshots
	slow.mu.Unlock()
	h.want(most == 1, "hardware calls must not overlap: %d at once", most)
	h.want(calls < taps, "levels that were overtaken must be skipped: %d calls for %d taps", calls, taps)
	// the periodic reading of the hardware state may fall into the burst
	h.want(snaps <= 2, "no hardware snapshot per tap: %d", snaps)
	allowed := int(burst/flFrameGap) + 2
	h.want(len(during) <= allowed, "%d panel updates during a burst of %v, at most %d expected: %v", len(during), burst, allowed, during)
	for _, m := range during {
		h.want(m == hal.RefreshFast, "the bar must be shown with the fast update while tapping: %v", during)
	}
}

// ---- the jump panel ---------------------------------------------------------------------------

// linePos is the screen position of a number on the jump panel's line.
func (h *harness) linePos(n, lo, hi int) (int, int) {
	h.t.Helper()
	r, ok := h.rect("jump:line")
	if !ok {
		h.t.Fatal("no jump line on screen")
	}
	x0, x1 := r.Min.X+40, r.Max.X-40
	return x0 + (x1-x0)*(n-lo)/(hi-lo), (r.Min.Y + r.Max.Y) / 2
}

func TestJumpPanel(t *testing.T) {
	h := newHarness(t, hopts{})
	h.openBook("Lighthouse")
	total := h.app.rd.card.PageCount
	h.openToolbar()
	h.tap("reader:bookmark")
	h.openToolbar()
	h.tap("reader:goto")
	h.want(h.state().Overlay == "jump" && h.has("jump:field") && h.has("jump:line"), "the jump panel has a line and a field: %+v", h.state())
	h.shot("jump")

	// a tap on the line chooses; nothing moves before "go"
	x, y := h.linePos(7, 1, total)
	h.tapXY(x, y)
	h.want(h.state().Page == 1 && h.state().Overlay == "jump", "choosing must not turn the page: %+v", h.state())
	h.tap("jump:go")
	h.want(h.state().Page == 7 && h.state().Overlay == "", "tap on the line, then go: %+v", h.state())

	// a drag moves the knob; the arrows and the page keys move it by one
	h.openToolbar()
	h.tap("reader:goto")
	x0, y0 := h.linePos(7, 1, total)
	x1, _ := h.linePos(10, 1, total)
	from := len(h.disp.Updates())
	h.touch(hal.TouchDown, x0, y0)
	for i := 1; i <= 4; i++ {
		h.app.Step()
		time.Sleep(75 * time.Millisecond)
		h.touch(hal.TouchMove, x0+(x1-x0)*i/4, y0+3)
	}
	h.app.Step()
	h.want(h.app.dragFn != nil, "the line must follow the finger")
	h.touch(hal.TouchUp, x1, y0)
	h.settle()
	fast := 0
	for _, m := range h.modes(from) {
		if m == hal.RefreshFast {
			fast++
		}
	}
	h.want(fast >= 1 && h.state().Page == 7, "dragging shows the knob with fast updates and turns nothing: %v %+v", h.modes(from), h.state())
	h.key(hal.KeyNext)
	h.key(hal.KeyNext)
	h.tap("jump:prev")
	h.want(h.state().Page == 7, "keys and arrows move the knob only: %+v", h.state())
	h.tap("jump:go")
	h.want(h.state().Page == 11, "drag to 10, two keys forward, one arrow back: %+v", h.state())

	// leaving the panel leaves the page
	h.openToolbar()
	h.tap("reader:goto")
	h.tap("jump:next")
	h.tap("jump:outside")
	h.want(h.state().Page == 11 && h.state().Overlay == "", "a tap outside closes the panel: %+v", h.state())

	// a score with several pages, each shown in parts: the jump goes to the
	// page that was asked for, at its top
	h.leaveReader()
	h.tap("category:score")
	id := h.bookID("Sonatina")
	h.tap("book:" + id)
	h.tap("detail:read")
	pages := h.app.rd.card.PageCount
	h.want(pages > 1, "the sample score must have several pages: %d", pages)
	h.key(hal.KeyNext)
	h.openToolbar()
	h.jumpTo("reader:goto", "goto-page", "2")
	s := h.state()
	h.want(s.Page == 2 && s.Segment == 0 && !s.Loading, "jump in a score: %+v", s)
	h.openToolbar()
	h.tap("reader:goto")
	x, y = h.linePos(pages, 1, pages)
	h.tapXY(x, y)
	h.tap("jump:go")
	s = h.state()
	h.want(s.Page == pages && s.Segment == 0, "jump to the last page of a score: %+v", s)
	h.openToolbar()
	h.tap("reader:goto")
	x, y = h.linePos(1, 1, pages)
	h.tapXY(x, y)
	h.tap("jump:go")
	h.want(h.state().Page == 1 && h.state().Segment == 0, "jump back to the first page of a score: %+v", h.state())
}

// ---- handwritten notes ------------------------------------------------------------------------

func TestInkNotesWithText(t *testing.T) {
	h := newHarness(t, hopts{})
	id := h.openBook("Lighthouse")
	rd := &h.app.rd
	h.want(inkSummary(3, "") == "手写标注（3 笔）" && inkSummary(3, "ab c\n好") == "4 字：ab c\n好", "summaries: %q %q", inkSummary(3, ""), inkSummary(3, "ab c\n好"))

	// one session: two strokes and a typed text make one note
	h.openToolbar()
	h.tap("reader:ink")
	for _, c := range []string{"ink:done", "ink:undo", "ink:clear", "ink:history", "ink:text", "ink:eraser"} {
		_, on := h.app.Hits()[c]
		h.want(on == (c != "ink:undo" && c != "ink:clear"), "control %s in an empty session: %v", c, on)
	}
	h.drawStroke(image.Pt(300, 500), image.Pt(500, 540), image.Pt(700, 500))
	h.drawStroke(image.Pt(300, 600), image.Pt(700, 640))
	h.tap("ink:text")
	h.typeText("page-note", "margin idea")
	h.tap("page-note:key:submit")
	h.shot("ink-bar")
	h.tap("ink:done")
	h.want(len(rd.notes) == 1 && rd.strokeCount() == 2 && rd.notes[0].Text == "margin idea", "one note with strokes and text: %+v", rd.notes)
	h.want(len(h.annotations(id)) == 0, "a note with strokes is not also a typed note: %+v", h.annotations(id))
	first := rd.notes[0].ID

	// a second session is a second note
	h.openToolbar()
	h.tap("reader:ink")
	h.drawStroke(image.Pt(300, 900), image.Pt(700, 900))
	h.tap("ink:done")
	h.want(len(rd.notes) == 2 && len(rd.notes[1].Strokes) == 1 && rd.notes[1].Text == "", "second note: %+v", rd.notes)
	_, ink := h.lib.BookAnnotations(id)
	h.want(len(ink[1].Strokes) == 3 && len(ink[1].Notes) == 2 && ink[1].Notes[0].N == 2 && ink[1].Notes[1].N == 1, "stored: %+v", ink[1])

	// the mark of the note with text opens it; the text can be changed there
	h.want(h.has("inknote:"+first), "a note with text shows its mark on the page")
	h.shot("ink-note-mark")
	h.tap("inknote:" + first)
	h.want(h.state().Overlay == "ink-note", "tap on the mark: %+v", h.state())
	h.tap("ink-note:edit")
	h.typeText("ink-note-edit", " two")
	h.tap("ink-note-edit:key:submit")
	h.want(rd.notes[0].Text == "margin idea two", "edited from the page: %q", rd.notes[0].Text)

	// history: both notes, newest first; text can be added, a note deleted
	h.openToolbar()
	h.tap("reader:ink")
	h.tap("ink:history")
	h.want(h.state().Overlay == "history" && h.has("history:edit:1") && !h.has("history:edit:2"), "history lists two notes: %+v", h.state())
	h.shot("ink-history")
	h.tap("history:edit:0")
	h.typeText("history-text", "underline")
	h.tap("history-text:key:submit")
	h.want(rd.notes[1].Text == "underline", "text added from the history: %+v", rd.notes)
	h.tap("history:delete:1")
	h.tap("history-delete:cancel")
	h.want(len(rd.notes) == 2, "cancelled delete")
	h.tap("history:delete:1")
	h.tap("history-delete:ok")
	h.want(len(rd.notes) == 1 && rd.notes[0].Text == "underline" && rd.strokeCount() == 1, "the older note is deleted with its strokes: %+v", rd.notes)
	h.tap("history:close")
	h.tap("ink:done")

	// the notes tab: one line for the note, counted by its text
	h.leaveReader()
	h.tap("tab:notes")
	nv := &h.app.notes
	h.want(len(nv.items) == 1 && nv.items[0].Kind == "ink" && nv.items[0].Note == "underline" && nv.items[0].StrokeCount == 1, "notes list: %+v", nv.items)
	h.want(noteSummary(nv.items[0]) == "9 字：underline", "line in the list: %q", noteSummary(nv.items[0]))
	h.tap("note:" + nv.items[0].ID)
	h.tap("note-item:edit")
	h.typeText("note-edit", "d")
	h.tap("note-edit:key:submit")
	h.want(len(nv.items) == 1 && nv.items[0].Note == "underlined", "edited from the list: %+v", nv.items)
	h.tap("note:" + nv.items[0].ID)
	h.want(h.has("note-item:redraw"), "a handwritten note offers to change its strokes")
	h.tap("note-item:redraw")
	h.want(h.state().View == "reader" && h.state().Ink && h.state().Page == 1, "change the strokes: the page opens with the pen: %+v", h.state())
	h.tap("ink:done")

	// all of it survives a restart
	h.leaveReader()
	h.stop()
	h2 := newHarness(t, hopts{dir: h.dir})
	h2.openBook("Lighthouse")
	n := h2.app.rd.notes
	h2.want(len(n) == 1 && n[0].Text == "underlined" && len(n[0].Strokes) == 1, "after a restart: %+v", n)
}

func TestEraser(t *testing.T) {
	h := newHarness(t, hopts{})
	h.openBook("Lighthouse")
	rd := &h.app.rd
	h.openToolbar()
	h.tap("reader:ink")
	h.drawStroke(image.Pt(200, 600), image.Pt(1000, 600)) // a straight line: two points
	h.tap("ink:done")
	h.openToolbar()
	h.tap("reader:ink")
	h.drawStroke(image.Pt(200, 900), image.Pt(1000, 900))
	h.want(len(rd.notes) == 2 && len(rd.notes[0].Strokes) == 1 && len(rd.notes[1].Strokes) == 1, "an earlier note and this one: %+v", rd.notes)

	h.tap("ink:eraser")
	h.want(rd.eraser && !rd.eraseOld && h.has("ink:erase-new") && h.has("ink:erase-old") && h.has("ink:size-0") && h.has("ink:size-2"), "the eraser shows its choices")
	h.shot("ink-eraser")
	gap := image.Rect(580, 880, 620, 920)
	h.want(h.darkPixels(gap) > 100, "the line is drawn: %d", h.darkPixels(gap))

	// middle size, this session's note: the line is cut in two, the ends stay
	h.tapXY(600, 900)
	h.want(len(rd.notes[1].Strokes) == 2 && len(rd.notes[0].Strokes) == 1, "cut through this note's line only: %+v", rd.notes)
	a, b := rd.notes[1].Strokes[0], rd.notes[1].Strokes[1]
	ax, _ := rd.toPage(200, 900)
	bx, _ := rd.toPage(1000, 900)
	near := func(v, w float64) bool { return v-w < 0.002 && w-v < 0.002 }
	h.want(near(a.Pts[0][0], ax) && near(b.Pts[len(b.Pts)-1][0], bx) && a.Pts[len(a.Pts)-1][0] < b.Pts[0][0], "both ends of the line are kept: %v %v", a.Pts, b.Pts)
	h.want(h.darkPixels(gap) == 0, "the erased part is gone from the screen: %d", h.darkPixels(gap))

	// the earlier note is not touched until the eraser is pointed at it
	h.tapXY(600, 600)
	h.want(len(rd.notes[0].Strokes) == 1, "the eraser must leave the earlier note alone")
	h.tap("ink:erase-old")
	h.tapXY(600, 600)
	h.want(len(rd.notes[0].Strokes) == 2 && len(rd.notes[1].Strokes) == 2, "now the earlier note is cut: %+v", rd.notes)

	// sizes: 34 pixels beside the line only the large one reaches
	h.tap("ink:size-0")
	h.tapXY(300, 634)
	h.want(len(rd.notes[0].Strokes) == 2, "the small eraser must not reach that far")
	h.tap("ink:size-2")
	h.tapXY(300, 634)
	h.want(len(rd.notes[0].Strokes) == 3, "the large eraser reaches it: %+v", rd.notes[0].Strokes)

	// dragging the eraser along a line takes it away
	h.touch(hal.TouchDown, 620, 600)
	for x := 680; x <= 1040; x += 60 {
		h.touch(hal.TouchMove, x, 600)
	}
	h.touch(hal.TouchUp, 1040, 600)
	h.wait(inkFrameGap + 40*time.Millisecond)
	h.want(len(rd.notes[0].Strokes) == 2, "the right part of the line is erased: %+v", rd.notes[0].Strokes)

	// erasing never draws
	h.want(rd.strokeCount() == 4, "the eraser must not add strokes: %d", rd.strokeCount())
	h.tap("ink:eraser")
	h.want(!rd.eraser && !h.has("ink:size-0"), "the eraser is put away")
	h.tap("ink:done")
	_, ink := h.lib.BookAnnotations(rd.card.ID)
	h.want(len(ink[1].Strokes) == 4 && len(ink[1].Notes) == 2 && ink[1].Notes[0].N == 2, "stored after erasing: %+v", ink[1])

	// a note whose strokes are all erased is gone
	h.openToolbar()
	h.tap("reader:ink")
	h.tap("ink:eraser")
	h.want(rd.eraseOld, "nothing written in this session: the eraser starts on the earlier notes")
	h.tap("ink:size-2")
	h.touch(hal.TouchDown, 180, 900)
	for x := 220; x <= 1040; x += 40 {
		h.touch(hal.TouchMove, x, 900)
	}
	h.touch(hal.TouchUp, 1040, 900)
	h.wait(inkFrameGap + 40*time.Millisecond)
	h.tap("ink:done")
	h.want(len(rd.notes) == 1 && rd.strokeCount() == 2, "the erased note is dropped: %+v", rd.notes)
}

func TestHeldStrokeBecomesLine(t *testing.T) {
	h := newHarness(t, hopts{})
	h.openBook("Lighthouse")
	rd := &h.app.rd
	h.want(h.app.lineHold == 3*time.Second, "the finger has to rest for three seconds: %v", h.app.lineHold)
	h.app.lineHold = 120 * time.Millisecond
	h.openToolbar()
	h.tap("reader:ink")

	// a wobbly stroke, then the finger rests: a line from the start to the finger
	h.touch(hal.TouchDown, 300, 500)
	for _, p := range []image.Point{{400, 560}, {500, 470}, {600, 540}, {700, 500}} {
		h.touch(hal.TouchMove, p.X, p.Y)
	}
	h.app.Step()
	h.want(rd.stroking && !rd.line && len(rd.stroke.Pts) == 5, "while moving it is a free stroke: %+v", rd.stroke.Pts)
	h.touch(hal.TouchMove, 705, 503) // the finger is never quite still
	h.wait(300 * time.Millisecond)
	h.want(rd.stroking && rd.line && len(rd.stroke.Pts) == 2, "after the rest it is a line: %v %+v", rd.line, rd.stroke.Pts)
	// the finger moves on without lifting: the line follows it from the start
	h.touch(hal.TouchMove, 800, 800)
	h.wait(inkFrameGap + 40*time.Millisecond)
	h.want(rd.stroking && len(rd.stroke.Pts) == 2, "still one line")
	h.shot("ink-line")
	h.touch(hal.TouchUp, 800, 800)
	h.settle()
	sx, sy := rd.toPage(300, 500)
	ex, ey := rd.toPage(800, 800)
	near := func(v, w float64) bool { return v-w < 0.002 && w-v < 0.002 }
	st := rd.notes[len(rd.notes)-1].Strokes
	h.want(len(st) == 1 && len(st[0].Pts) == 2 && near(st[0].Pts[0][0], sx) && near(st[0].Pts[0][1], sy) && near(st[0].Pts[1][0], ex) && near(st[0].Pts[1][1], ey),
		"the stored stroke is the line from the start to where the finger lifted: %+v", st)
	// the wobble is gone from the screen: nothing dark far off the line
	h.want(h.darkPixels(image.Rect(470, 440, 530, 490)) == 0, "the free stroke must be replaced on the screen")

	// lifting in time keeps the free stroke
	h.drawStroke(image.Pt(300, 1000), image.Pt(400, 1060), image.Pt(500, 970), image.Pt(600, 1040))
	h.wait(300 * time.Millisecond)
	st = rd.notes[len(rd.notes)-1].Strokes
	h.want(len(st) == 2 && len(st[1].Pts) == 4, "a stroke that was not held stays as drawn: %+v", st)

	// a short mark is not turned into a line, however long the finger rests
	h.touch(hal.TouchDown, 300, 1200)
	h.touch(hal.TouchMove, 320, 1210)
	h.touch(hal.TouchMove, 330, 1205)
	h.wait(300 * time.Millisecond)
	h.want(rd.stroking && !rd.line && len(rd.stroke.Pts) == 3, "short strokes are left alone: %+v", rd.stroke.Pts)
	h.touch(hal.TouchUp, 330, 1205)
	h.settle()
	h.tap("ink:done")
}

// ---- Go ---------------------------------------------------------------------------------------

func TestGoRecords(t *testing.T) {
	h := newHarness(t, hopts{extras: true})
	small, big, gbk := h.bookID("Lesson game"), h.bookID("示范对局"), h.bookID("友谊赛")
	h.want(h.card(small).Type == core.TypeGo && h.card(small).PageCount == 30 && h.card(big).PageCount == 61, "game records in the library: %+v %+v", h.card(small).Book, h.card(big).Book)
	h.want(h.card(gbk).Title == "友谊赛第一局" && h.card(gbk).Author == "春季友谊赛", "a record in GBK is read: %+v", h.card(gbk).Book)
	h.want(!h.has("book:"+small), "game records are not listed with the books")
	h.tap("category:go")
	h.want(h.state().LibraryCount == 3 && h.has("book:"+small) && !h.has("folder:up"), "the Go category is a list: %+v", h.state())
	h.shot("go-library")

	// a record has a page like every book (the search leads to it), without
	// what the list of folders has no use for
	h.tap("tab:search")
	h.tap("search:field")
	h.typeText("search-input", "Lesson")
	h.tap("search-input:key:submit")
	h.tap("search:row:0")
	h.want(h.state().View == "detail" && !h.has("detail:notes") && !h.has("detail:section") && !h.has("detail:cover") && h.has("detail:delete"), "the page of a game record: %+v", h.state())
	h.shot("go-detail")
	h.tap("detail:back")
	h.tap("tab:library")

	// from the list a record opens on its board at once
	h.tap("book:" + small)
	gv := &h.app.gv
	s := h.state()
	h.want(s.View == "reader" && gv.open && !h.app.rd.open && !h.app.cb.open && s.Page == 1 && !s.Loading, "a game record opens on the empty board: %+v", s)
	h.want(gv.board.Size == 9 && h.darkOnBoard(gv) == 0, "empty board")
	h.shot("go-start")
	for _, id := range []string{"go:first", "go:back10", "go:prev"} {
		h.want(!h.has(id), "%s must be off at the start", id)
	}

	// stepping: keys, the buttons, a swipe, a tap on either half of the board
	from := len(h.disp.Updates())
	h.key(hal.KeyNext)
	h.want(gv.step == 1 && gv.board.LastX == 4 && gv.board.LastY == 4 && h.state().Page == 2, "first move: %+v", gv.board)
	h.want(len(h.modes(from)) >= 1 && h.modes(from)[0] == hal.RefreshFast, "a step is shown with the fast update: %v", h.modes(from))
	h.tap("go:next")
	h.swipe(true)
	r, _ := h.rect("go:board-next")
	h.tapXY(r.Max.X-60, r.Min.Y+200)
	h.want(gv.step == 4, "four steps forward: %d", gv.step)
	r, _ = h.rect("go:board-prev")
	h.tapXY(r.Min.X+60, r.Min.Y+200)
	h.swipe(false)
	h.key(hal.KeyPrev)
	h.tap("go:prev")
	h.key(hal.KeyPrev)
	h.want(gv.step == 0 && strings.Contains(h.state().Toast, "开局"), "back to the start, and no further: %d %+v", gv.step, h.state())

	// jumps
	h.tap("go:forward10")
	h.want(gv.step == 10, "ten forward: %d", gv.step)
	h.jumpTo("go:goto", "goto-move", "21")
	h.want(gv.step == 21 && gv.board.CapturedBy[core.GoBlack] == 1, "move 21 captures a stone: %d %+v", gv.step, gv.board.CapturedBy)
	h.shot("go-capture")
	h.tap("go:back10")
	h.want(gv.step == 11, "ten back: %d", gv.step)
	h.tap("go:last")
	h.want(gv.step == 29 && !h.has("go:next") && !h.has("go:last") && gv.board.LastPass, "the last step: %d", gv.step)
	h.key(hal.KeyNext)
	h.want(gv.step == 29 && strings.Contains(h.state().Toast, "最后一手"), "no step after the last: %+v", h.state())
	h.shot("go-end")

	// the numbers of the moves
	h.tap("go:goto")
	x, y := h.linePos(18, 0, 29)
	h.tapXY(x, y)
	h.tap("jump:go")
	h.want(gv.step == 18, "jump with the line: %d", gv.step)
	h.tap("go:numbers")
	h.want(gv.numbers && h.app.settings.GoNumbers, "numbers on")
	h.shot("go-numbers")

	// the position is kept
	h.leaveReader()
	h.want(h.card(small).State.Page == 19, "the step is stored: %+v", h.card(small).State)
	h.want(h.state().View == "library" && h.has("book:"+small), "back from the board is the list: %+v", h.state())
	h.shot("go-library-read")
	h.tap("book:" + small)
	h.want(gv.step == 18 && gv.numbers, "the game continues where it was left: %d", gv.step)
	h.tap("go:first")
	h.want(gv.step == 0, "from the first move: %d", gv.step)
	h.tap("go:numbers")
	h.leaveReader()

	// the large board, with setup stones, a comment and a variation that is not shown
	h.tap("book:" + big)
	h.want(gv.board.Size == 19 && gv.step == 0 && h.darkOnBoard(gv) == 2, "handicap stones are on the board before the first move: %d", h.darkOnBoard(gv))
	h.shot("go-19-start")
	h.tap("go:last")
	h.shot("go-19-end")
	h.jumpTo("go:goto", "goto-move", "23")
	h.want(gv.game.Nodes[23].Variations == 1, "the sample has a variation at step 23")
	h.shot("go-19-variation")

	// landscape: the board on the left, everything else beside it
	h.leaveReader()
	h.tap("tab:settings")
	h.tap("display:rotate")
	h.tap("tab:library")
	h.tap("book:" + big)
	h.want(h.state().Width == 1680 && gv.step == 23, "landscape: %+v", h.state())
	for id, r := range h.app.Hits() {
		h.want(r[0] >= 0 && r[1] >= 0 && r[2] <= 1680 && r[3] <= 1264, "landscape: %s is off screen: %v", id, r)
	}
	h.key(hal.KeyNext)
	h.want(gv.step == 24, "step in landscape")
	h.shot("go-landscape")
	h.leaveReader()
	h.tap("tab:settings")
	h.tap("display:rotate")

	// a record that cannot be read does not take the reader down
	h.tap("tab:library")
	h.allowErr = true
	path, _ := h.lib.FilePath(gbk)
	h.want(os.WriteFile(path, []byte("(;GM[1]SZ[9];B[zz])"), 0o644) == nil, "overwrite the record")
	h.tap("book:" + gbk)
	h.want(h.state().View != "reader" && strings.Contains(h.state().Toast, "无法读取棋谱"), "a broken record: %+v", h.state())
}

// darkOnBoard counts the stones of the position that is shown.
func (h *harness) darkOnBoard(v *goView) int {
	n := 0
	for _, c := range v.board.Cells {
		if c != core.GoEmpty {
			n++
		}
	}
	return n
}

// The keyboard types Chinese by pinyin: candidates above the keys, the
// first one on the space key, the rest of a run of letters stays for the
// next choice, and what was never chosen is kept as letters.
func TestChineseKeyboard(t *testing.T) {
	h := newHarness(t, hopts{})
	h.tap("tab:search")
	h.tap("search:field")
	ov := "search-input"
	h.want(h.has(ov+":key:chinese") && !h.app.settings.KeyboardChinese && h.has(ov+":key:,"), "the keyboard starts with Latin letters")
	before, _ := h.rect(ov + ":key:q")
	h.tap(ov + ":key:chinese")
	after, _ := h.rect(ov + ":key:q")
	h.want(h.app.settings.KeyboardChinese && h.has(ov+":key:，") && !h.has(ov+":cand:0") && after.Min.Y == before.Min.Y && after.Dy() == before.Dy(),
		"Chinese mode: its own punctuation, the keys stay where they were (%v, %v)", before, after)

	// the symbols of either mode keep clear of the delete key
	for _, last := range []string{"~", "~"} {
		h.tap(ov + ":key:mode")
		key, _ := h.rect(ov + ":key:" + last)
		del, _ := h.rect(ov + ":key:backspace")
		h.want(!key.Empty() && key.Max.X < del.Min.X && key.Min.Y == del.Min.Y, "symbol %q at %v, delete at %v", last, key, del)
		h.tap(ov + ":key:mode")
		h.tap(ov + ":key:chinese")
	}
	// a word of the table, taken with the space key
	word := pinyin.Candidates("weiqi", 1)[0].Text
	h.typeText(ov, "weiqi")
	h.want(h.has(ov+":cand:0"), "candidates are offered while pinyin is typed")
	h.tap(ov + ":key:space")
	h.want(!h.has(ov+":cand:0"), "the space key takes the first candidate and the letters are used up")
	// no word for the whole run: one character after the other
	h.typeText(ov, "nihao")
	h.tap(ov + ":cand:0")
	h.want(h.has(ov+":cand:0"), "the rest of the letters stays to be chosen")
	h.tap(ov + ":cand:0")
	h.want(!h.has(ov+":cand:0"), "all letters used")
	// punctuation, and the delete key: first the letters in waiting, then the text
	h.tap(ov + ":key:，")
	h.typeText(ov, "zh")
	h.tap(ov + ":key:backspace")
	h.tap(ov + ":key:backspace")
	h.tap(ov + ":key:backspace") // the comma
	// more candidates than fit: the arrows turn their pages
	h.typeText(ov, "shi")
	h.want(h.has(ov+":cand:next") && !h.has(ov+":cand:prev"), "the first page of candidates has only the way on")
	h.tap(ov + ":cand:next")
	h.want(h.has(ov+":cand:prev"), "the second page has a way back")
	h.tap(ov + ":cand:prev")
	h.want(!h.has(ov+":cand:prev"), "back on the first page")
	h.tap(ov + ":cand:next")
	h.tap(ov + ":cand:0")
	h.tap(ov + ":key:submit")
	typed := h.app.srch.query
	name := []rune(typed)
	h.want(len(name) > 0, "Chinese text was typed into the field")
	shi := pinyin.Candidates("shi", 240)
	last, found := string(name[len(name)-1]), false
	for _, cd := range shi[1:] {
		found = found || cd.Text == last
	}
	h.want(strings.HasPrefix(typed, word+"你好") && len(name) == len([]rune(word))+3 && found && last != shi[0].Text, "typed %q (word %q)", typed, word)

	// the mode is remembered; pinyin that was never chosen stays as letters
	h.app.srch.query = "" // an empty field for the next words
	h.tap("tab:search")
	h.tap("search:field")
	h.want(h.has("search-input:key:。"), "the next keyboard opens in Chinese mode")
	h.typeText("search-input", "lighthouse")
	h.tap("search-input:key:submit")
	h.want(h.app.srch.query == "lighthouse" && len(h.app.srch.rows) > 0, "searched for %q: %d rows", h.app.srch.query, len(h.app.srch.rows))
	h.tap("search:field")
	h.tap("search-input:key:chinese")
	h.want(!h.app.settings.KeyboardChinese && h.has("search-input:key:."), "back to Latin letters")

	// numbers and passwords have no Chinese mode
	h.tap("search-input:key:hide")
	h.app.settings.KeyboardChinese = true
	h.tap("tab:library")
	h.tap("category:book")
	h.openBook("纸上的光")
	h.openToolbar()
	h.tap("reader:goto")
	h.tap("jump:field")
	h.want(h.state().Overlay == "goto-page" && !h.has("goto-page:key:chinese") && !h.has("goto-page:cand:0"), "the number keyboard: %+v", h.state())
}

// The power key, pressed as fast and as often as one likes: the interface
// and the SoC never come apart. The interface is awake only while no suspend
// is under way, the SoC is not stopped before the panel has the sleep
// screen, and it is never asked to stop twice.
func TestPowerKeyHammering(t *testing.T) {
	h := newHarness(t, hopts{})
	consistent := func(what string) {
		t.Helper()
		h.want(h.app.asleep || !h.app.suspending, "%s: the interface is awake while the SoC is being suspended", what)
	}
	again := func() { h.app.wokeAt = time.Time{} } // as if the last wake was long ago

	// pressed again while the sleep screen is still being drawn: awake, nothing was suspended
	h.app.sleepHold = 300 * time.Millisecond
	h.key(hal.KeyPower)
	h.want(h.app.asleep, "asleep")
	h.key(hal.KeyPower)
	h.want(!h.app.asleep && h.sim.State().Suspends == 0, "a second press during the hold wakes: %+v", h.state())
	time.Sleep(400 * time.Millisecond) // the hold of that sleep runs out: it must not suspend a woken device
	h.settle()
	h.want(h.sim.State().Suspends == 0 && !h.app.suspending, "the cancelled sleep suspended the device")

	// pressed while the SoC is on its way down: the interface waits for it
	h.app.sleepHold = 20 * time.Millisecond
	again()
	h.key(hal.KeyPower)
	h.waitSuspended(1)
	for i := 0; i < 5; i++ {
		h.key(hal.KeyPower)
		h.want(h.app.asleep && h.sim.State().Suspends == 1, "press %d while suspending: %+v, %d suspends", i, h.state(), h.sim.State().Suspends)
	}
	h.sim.Wake() // the kernel resumes
	h.waitAwake()
	consistent("after the resume")
	h.want(h.sim.State().Suspends == 1 && h.state().View == "library", "one suspend, back in the library: %+v", h.state())

	// hammering: any mix of presses, holds and resumes
	for i := 0; i < 40; i++ {
		if i%3 == 0 {
			again()
		}
		h.key(hal.KeyPower)
		consistent("press")
		switch i % 4 {
		case 1:
			time.Sleep(25 * time.Millisecond)
			h.settle()
		case 3:
			h.sim.Wake()
			h.settle()
		}
		consistent("step")
	}
	// whatever that left: the kernel resuming, or one more press, brings the interface back
	h.settle()
	if h.app.asleep {
		time.Sleep(40 * time.Millisecond) // a hold that may still be running
		h.settle()
		if h.app.suspending {
			h.waitSuspended(h.sim.State().Suspends)
			h.sim.Wake()
		} else {
			h.key(hal.KeyPower)
		}
		h.waitAwake()
	}
	consistent("at the end")
	h.tap("tab:settings")
	h.want(h.state().View == "settings", "the interface answers after the hammering: %+v", h.state())
	n := h.sim.State().Suspends
	time.Sleep(60 * time.Millisecond)
	h.settle()
	h.want(h.sim.State().Suspends == n && !h.app.asleep && !h.app.suspending, "a suspend arrived after the interface woke up")
}

// A suspend call that never returns must not leave the interface dark: the
// power key brings it back, and a later sleep does not stack a second call.
func TestSuspendCallThatHangs(t *testing.T) {
	h := newHarness(t, hopts{})
	h.allowErr = true // the hanging call is reported in the log
	h.key(hal.KeyPower)
	h.waitSuspended(1) // the simulated SoC stays in this call until it is woken
	h.key(hal.KeyPower)
	h.want(h.app.asleep, "the interface waits for the SoC first")
	for deadline := time.Now().Add(6 * time.Second); h.app.asleep && time.Now().Before(deadline); { // ...and gives up after a few seconds
		h.app.Step()
		time.Sleep(5 * time.Millisecond)
	}
	h.want(!h.app.asleep && h.app.suspending && h.app.nav.View == "library", "awake, the old call still out: asleep %v, suspending %v", h.app.asleep, h.app.suspending)
	h.app.wokeAt = time.Time{}
	h.key(hal.KeyPower)
	time.Sleep(60 * time.Millisecond)
	h.settle()
	h.want(h.app.asleep && h.sim.State().Suspends == 1, "a later sleep shows the sleep screen without a second suspend")
	h.sim.Wake() // the old call returns: the SoC runs, so the interface wakes
	h.waitAwake()
	h.want(!h.app.suspending, "the call returned")
}
