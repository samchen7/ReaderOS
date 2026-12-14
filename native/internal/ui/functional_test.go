package ui

import (
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"readeros/internal/core"
	"readeros/internal/hal"
	"readeros/internal/library"
	"readeros/internal/lock"
)

func (h *harness) want(cond bool, format string, args ...any) {
	h.t.Helper()
	if !cond {
		h.shot("fail-" + strings.ReplaceAll(h.t.Name(), "/", "_"))
		h.t.Fatalf(format, args...)
	}
}

func (h *harness) leaveReader() {
	h.t.Helper()
	h.key(hal.KeyHome)
	if h.state().View == "reader" {
		h.key(hal.KeyHome)
	}
	if h.state().View == "library" { // opened from the list of a folder: no page of the book in between
		return
	}
	h.want(h.state().View == "detail", "home key did not leave the reader: %+v", h.state())
	h.tap("detail:back")
}

// pageNote types a note for the page: pen, text, the keyboard, done.
func (h *harness) pageNote(text string) {
	h.t.Helper()
	h.openToolbar()
	h.tap("reader:ink")
	h.tap("ink:text")
	h.typeText("page-note", text)
	h.tap("page-note:key:submit")
	h.tap("ink:done")
}

// jumpTo opens the jump panel from the control id and types a number into
// its field.
func (h *harness) jumpTo(control, prompt, number string) {
	h.t.Helper()
	h.tap(control)
	h.want(h.state().Overlay == "jump", "jump panel: %+v", h.state())
	h.tap("jump:field")
	h.typeText(prompt, number)
	h.tap(prompt + ":key:submit")
}

func (h *harness) annotations(id string) []core.Annotation {
	list, _ := h.lib.BookAnnotations(id)
	return list
}

// ---- library --------------------------------------------------------------------------------

func TestLibraryCategories(t *testing.T) {
	h := newHarness(t, hopts{})
	s := h.state()
	h.want(s.Mode == "readeros" && s.View == "library", "boot must land in the library: %+v", s)
	book, score := h.bookID("纸上的光"), h.bookID("Sonatina")
	h.want(h.has("book:"+book) && !h.has("book:"+score), "default category must show books only")
	h.tap("category:score")
	h.want(!h.has("book:"+book) && h.has("book:"+score) && h.has("book:"+h.bookID("C大调")), "score category must show both scores only")
	h.want(!h.has("category:all"), "there is no shelf of everything")
	h.tap("category:book")

	// The folder decides the category: a file dragged into Scores on a
	// computer is a score, dragged back out it is a book again. Nothing on
	// the device changes the type.
	h.tap("book:" + book)
	h.want(!h.has("detail:type"), "the type is not chosen on the device any more")
	h.tap("detail:back")
	books := filepath.Join(h.dir, "Books")
	name := "纸上的光 - 林默.pdf"
	if err := os.Rename(filepath.Join(books, name), filepath.Join(books, "Scores", name)); err != nil {
		t.Fatal(err)
	}
	h.tap("library:rescan")
	h.tap("category:score")
	h.want(h.has("book:"+book), "a file moved into Scores must appear under scores")
	h.want(h.card(book).Type == "score" && h.card(book).File == "Scores/"+name, "record after the move: %+v", h.card(book).Book)
	if err := os.Rename(filepath.Join(books, "Scores", name), filepath.Join(books, name)); err != nil {
		t.Fatal(err)
	}
	h.tap("library:rescan")
	h.want(!h.has("book:"+book) && h.card(book).Type == "book", "a file moved back must leave the scores")

	// the chosen category survives a restart
	h.stop()
	h2 := newHarness(t, hopts{dir: h.dir})
	h2.want(h2.app.settings.Category == "score" && h2.has("book:"+score), "category was not restored after restart")
}

func TestLibraryPicksUpCopiedAndBrokenFiles(t *testing.T) {
	h := newHarness(t, hopts{empty: true})
	h.want(h.state().LibraryCount == 0, "library should start empty")
	books := h.lib.BooksDir()
	src := filepath.Join(repoRoot(t), "fixtures", "books", "The Lighthouse Ledger - Mara Quill.pdf")
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	// a file copied over USB or SSH, a damaged PDF, a half-copied file and junk
	_ = os.WriteFile(filepath.Join(books, "The Lighthouse Ledger - Mara Quill.pdf"), data, 0o644)
	_ = os.WriteFile(filepath.Join(books, "broken.pdf"), []byte("%PDF-1.4\nthis is not a pdf at all"), 0o644)
	_ = os.WriteFile(filepath.Join(books, "truncated.pdf"), data[:len(data)/3], 0o644)
	_ = os.WriteFile(filepath.Join(books, "._resource.pdf"), []byte("junk"), 0o644)
	_ = os.WriteFile(filepath.Join(books, "notes.txt"), []byte("not a book"), 0o644)
	h.allowErr = true // the scanner reports the damaged files
	h.tap("library:rescan")
	h.lib.WaitIndexed()
	h.settle()
	id := h.bookID("Lighthouse")
	h.want(h.has("book:"+id), "copied PDF did not appear in the library")
	for _, c := range h.lib.List() {
		h.want(!strings.Contains(c.Title, "resource") && !strings.Contains(c.Title, "notes"), "junk file listed as a book: %s", c.Title)
	}
	h.want(h.app.Metrics.Recovered == 0, "damaged PDFs must not crash the UI")
	h.openBook("Lighthouse")
	h.want(h.state().Page == 1, "copied book did not open")
	h.leaveReader()

	// without tapping refresh: the directory watcher finds a new file by itself
	more, _ := os.ReadFile(filepath.Join(repoRoot(t), "fixtures", "books", "纸上的光 - 林默.pdf"))
	_ = os.WriteFile(filepath.Join(books, "纸上的光 - 林默.pdf"), more, 0o644)
	h.app.Post(func() { h.app.checkLibrary("test-poll") })
	h.settle()
	h.lib.WaitIndexed()
	h.settle()
	h.want(h.has("book:"+h.bookID("纸上的光")), "new file was not picked up by the directory check")

	// a removed file disappears, its reading data stays on disk
	_ = os.Remove(filepath.Join(books, "纸上的光 - 林默.pdf"))
	h.tap("library:rescan")
	h.settle()
	for _, c := range h.lib.List() {
		h.want(!strings.Contains(c.Title, "纸上的光"), "removed file still listed")
	}
}

// ---- reading --------------------------------------------------------------------------------

func TestOpenPDFAndTurnPages(t *testing.T) {
	h := newHarness(t, hopts{})
	id := h.openBook("Lighthouse")
	s := h.state()
	h.want(s.Page == 1 && s.Segments == 1 && s.Rotation == 0, "book must open on page 1, whole page, portrait: %+v", s)
	h.want(strings.Contains(h.pageText(), "The Lighthouse Ledger"), "page text missing")
	h.want(h.darkPixels(image.Rect(0, 0, s.Width, s.Height)) > 2000, "the page was not drawn")

	h.tapXY(s.Width*9/10, s.Height/2) // right edge
	h.want(h.state().Page == 2, "tap on the right must turn forward")
	h.tapXY(s.Width/10, s.Height/2) // left edge
	h.want(h.state().Page == 1, "tap on the left must turn back")
	h.key(hal.KeyNext)
	h.key(hal.KeyNext)
	h.want(h.state().Page == 3, "next key: page %d", h.state().Page)
	h.key(hal.KeyPrev)
	h.want(h.state().Page == 2, "prev key: page %d", h.state().Page)
	h.swipe(true)
	h.want(h.state().Page == 3, "swipe left: page %d", h.state().Page)
	h.swipe(false)
	h.want(h.state().Page == 2, "swipe right: page %d", h.state().Page)

	// edges
	h.key(hal.KeyPrev)
	h.key(hal.KeyPrev)
	h.want(h.state().Page == 1 && strings.Contains(h.state().Toast, "第一页"), "first page edge: %+v", h.state())
	h.tapXY(s.Width/2, s.Height/2)
	h.want(h.state().Toolbar, "tap in the middle must open the toolbar")
	h.jumpTo("reader:goto", "goto-page", "13")
	h.want(h.state().Page == 13 && h.state().Overlay == "", "goto page: %+v", h.state())
	h.key(hal.KeyNext)
	h.want(h.state().Page == 13 && strings.Contains(h.state().Toast, "最后一页"), "last page edge: %+v", h.state())
	h.openToolbar()
	h.jumpTo("reader:goto", "goto-page", "4")
	h.want(h.state().Page == 4, "goto page 4: %+v", h.state())
	// a number outside the book moves nothing: the knob goes to that end and waits
	h.openToolbar()
	h.jumpTo("reader:goto", "goto-page", "99")
	h.want(h.state().Page == 4 && h.state().Overlay == "jump", "out of range page must not jump: %+v", h.state())
	h.tap("jump:cancel")
	h.want(h.state().Page == 4 && h.state().Overlay == "", "cancel: %+v", h.state())

	// progress is stored and shown again
	h.leaveReader()
	card, _ := h.lib.Card(id)
	h.want(card.State.Page == 4 && card.State.Percent > 0, "progress not saved: %+v", card.State)
	h.tap("book:" + id)
	h.tap("detail:read")
	h.want(h.state().Page == 4, "reading must continue on page 4, got %d", h.state().Page)
	h.key(hal.KeyHome)
	h.tap("detail:restart")
	h.want(h.state().Page == 1, "restart must open page 1")
}

func TestScoreThreeOverlappingParts(t *testing.T) {
	h := newHarness(t, hopts{})
	h.tap("category:score")
	id := h.openBook("Sonatina")
	s := h.state()
	h.want(s.Rotation == landscapeDeg && s.Width == 1680 && s.Height == 1264, "a score must open in landscape: %+v", s)
	h.want(s.Segments == 3 && s.Segment == 0 && s.Page == 1, "a score page must have three parts: %+v", s)
	h.shot("score-part-1")
	// as in a book, a tap in the middle near the top opens the toolbar
	h.tapXY(s.Width/2, 60)
	h.want(h.state().Toolbar && h.has("reader:back"), "a tap at the top of a score must open the toolbar: %+v", h.state())
	h.tapXY(s.Width/2, s.Height/2)
	h.want(!h.state().Toolbar && h.state().Page == 1 && h.state().Segment == 0, "the next tap closes it again: %+v", h.state())

	// the three windows cover the page from top to bottom and overlap
	segs := h.app.rd.cur.layout.Segments
	h.want(segs[0].TopFrac == 0 && segs[2].BottomFrac > 0.999, "parts must span the whole page: %+v", segs)
	for i := 1; i < 3; i++ {
		h.want(segs[i].TopFrac < segs[i-1].BottomFrac, "part %d does not overlap part %d", i+1, i)
		h.want(segs[i].OverlapPrev > 0.08*float64(s.Height), "overlap of part %d too small: %v", i+1, segs[i].OverlapPrev)
	}
	// the overlap band of part 2 shows the same pixels as the end of part 1
	img := h.app.rd.cur.img
	rowOf := func(seg int, screenY int) []uint8 {
		y := int(segs[seg].Top) + screenY
		return img.Pix[y*img.Stride : y*img.Stride+img.Rect.Dx()]
	}
	a, b := rowOf(0, s.Height-100), rowOf(1, int(segs[1].OverlapPrev)-100)
	h.want(string(a) == string(b), "overlap rows differ between part 1 and part 2")

	// stepping: part 1 -> 2 -> 3 -> next page part 1, and back to part 3
	h.key(hal.KeyNext)
	h.want(h.state().Page == 1 && h.state().Segment == 1, "next: %+v", h.state())
	h.shot("score-part-2")
	h.tapXY(s.Width*9/10, s.Height*9/10) // bottom right
	h.want(h.state().Page == 1 && h.state().Segment == 2, "tap next: %+v", h.state())
	h.key(hal.KeyNext)
	h.want(h.state().Page == 2 && h.state().Segment == 0, "after the last part comes the next page: %+v", h.state())
	h.key(hal.KeyPrev)
	h.want(h.state().Page == 1 && h.state().Segment == 2, "back from page 2 must show the last part: %+v", h.state())
	h.tapXY(s.Width/10, s.Height/10) // top left
	h.want(h.state().Segment == 1, "tap prev: %+v", h.state())

	// toolbar in the middle; portrait shows the whole page; landscape again
	h.tapXY(s.Width/2, s.Height/2)
	h.want(h.state().Toolbar, "tap in the centre must open the toolbar")
	h.tap("reader:rotate")
	h.want(h.state().Rotation == 0 && h.state().Segments == 1, "portrait score: %+v", h.state())
	h.openToolbar()
	h.tap("reader:rotate")
	h.want(h.state().Rotation == landscapeDeg && h.state().Segments == 3, "landscape again: %+v", h.state())

	// position (page and part) is kept; the library returns to portrait
	h.key(hal.KeyNext)
	pos := h.state()
	h.key(hal.KeyHome)
	h.want(h.state().View == "detail" && h.state().Rotation == 0 && h.state().Width == 1264, "leaving a score must restore portrait: %+v", h.state())
	card, _ := h.lib.Card(id)
	h.want(card.State.Page == pos.Page && card.State.Segment == pos.Segment, "score position not saved: %+v vs %+v", card.State, pos)
	h.tap("detail:read")
	h.want(h.state().Page == pos.Page && h.state().Segment == pos.Segment && h.state().Rotation == landscapeDeg, "score position not restored: %+v", h.state())
	h.key(hal.KeyHome)
	h.want(h.app.settings.Rotation == 0, "the score rotation must not change the user's preference")
}

func TestBookmarkNoteAndToolbar(t *testing.T) {
	h := newHarness(t, hopts{})
	id := h.openBook("Lighthouse")
	h.key(hal.KeyNext)
	h.tapXY(632, 840)
	h.shot("reader-toolbar")
	h.tap("reader:bookmark")
	h.want(strings.Contains(h.state().Toast, "已添加书签") && !h.state().Toolbar, "bookmark toast: %+v", h.state())
	corner := image.Rect(1264-40, 0, 1264, 30)
	h.want(h.darkPixels(corner) > 100, "bookmark corner not drawn")
	h.pageNote("Check the lamp")
	h.want(strings.Contains(h.state().Toast, "笔记已保存"), "note toast: %+v", h.state())
	anns := h.annotations(id)
	var bm, note int
	for _, a := range anns {
		switch a.Kind {
		case "bookmark":
			bm++
			h.want(a.Page == 2, "bookmark page %d", a.Page)
		case "note":
			note++
			h.want(a.Note == "Check the lamp" && a.Page == 2, "note stored as %+v", a)
		}
	}
	h.want(bm == 1 && note == 1, "expected one bookmark and one note, got %d and %d", bm, note)

	// keyboard: shift, symbols, backspace, cancel keeps nothing
	h.openToolbar()
	h.tap("reader:ink")
	h.tap("ink:text")
	h.tap("page-note:key:shift")
	h.tap("page-note:key:A")
	h.tap("page-note:key:b")
	h.tap("page-note:key:backspace")
	h.tap("page-note:key:mode")
	h.tap("page-note:key:7")
	h.tap("page-note:key:hide")
	h.tap("ink:done")
	h.want(h.state().Overlay == "" && len(h.annotations(id)) == 2, "closing the keyboard must not save a note")

	// removing the bookmark
	h.openToolbar()
	h.tap("reader:bookmark")
	h.want(strings.Contains(h.state().Toast, "已取消书签"), "unbookmark toast: %+v", h.state())
	h.tapXY(632, 1200)
	h.settle()
	h.want(h.darkPixels(corner) < 20, "bookmark corner still drawn")

	// counts on the detail page
	h.leaveReader()
	card, _ := h.lib.Card(id)
	h.want(card.Counts.Notes == 1 && card.Counts.Bookmarks == 0, "counts: %+v", card.Counts)
}

func TestSelectHighlightAndNote(t *testing.T) {
	h := newHarness(t, hopts{})
	id := h.openBook("Lighthouse")
	h.key(hal.KeyNext)
	before := h.disp.Screen()
	h.selectText("lighthouse stood", "forty")
	s := h.state()
	h.want(s.Selecting && h.has("sel:highlight"), "selection bar missing: %+v", s)
	h.shot("selection")
	sel := h.app.rd.rangeText(h.app.rd.sel.start, h.app.rd.sel.end)
	h.want(strings.HasPrefix(sel, "lighthouse stood") && strings.HasSuffix(sel, "forty"), "selected text %q", sel)
	h.tap("sel:highlight")
	anns := h.annotations(id)
	h.want(len(anns) == 1 && anns[0].Kind == "highlight" && anns[0].Text == sel && len(anns[0].Rects) == 2, "highlight stored as %+v", anns)
	h.want(!h.state().Selecting, "selection must end after highlighting")

	// the highlight is visible: the band behind the text became grey
	after := h.disp.Screen()
	p, _ := h.textPos("lighthouse stood")
	changed := 0
	for y := p.Y - 12; y < p.Y+12; y++ {
		for x := p.X; x < p.X+200; x++ {
			if before.GrayAt(x, y).Y != after.GrayAt(x, y).Y {
				changed++
			}
		}
	}
	h.want(changed > 500, "highlight not visible on the panel (%d pixels changed)", changed)
	h.shot("highlighted")

	// second highlight with a note, typed on the keyboard
	h.selectText("Mara arrived", "Tuesday")
	h.tap("sel:note")
	h.typeText("highlight-note", "first day")
	h.tap("highlight-note:key:submit")
	anns = h.annotations(id)
	h.want(len(anns) == 2, "two highlights expected, got %d", len(anns))
	var noted core.Annotation
	for _, a := range anns {
		if a.Note != "" {
			noted = a
		}
	}
	h.want(noted.Note == "first day" && strings.HasPrefix(noted.Text, "Mara arrived"), "noted highlight: %+v", noted)

	// tapping a highlight opens it; edit and delete
	h.tapXY(p.X+40, p.Y)
	h.want(h.state().Overlay == "highlight", "tap on a highlight must open it: %+v", h.state())
	h.tap("highlight:edit")
	h.typeText("highlight-edit", "lamp")
	h.tap("highlight-edit:key:submit")
	found := false
	for _, a := range h.annotations(id) {
		if a.Text == sel && a.Note == "lamp" {
			found = true
		}
	}
	h.want(found, "edited note not stored: %+v", h.annotations(id))
	h.tapXY(p.X+40, p.Y)
	h.tap("highlight:delete")
	h.want(len(h.annotations(id)) == 1, "highlight not deleted")

	// cancel and tap elsewhere both drop a selection without saving
	h.selectText("Mara arrived", "Tuesday")
	h.tap("sel:cancel")
	h.want(!h.state().Selecting && len(h.annotations(id)) == 1, "cancel must not save")

	// selected Chinese text can be searched in the book (no Chinese keyboard needed)
	h.leaveReader()
	h.openBook("纸上的光")
	h.key(hal.KeyNext)
	h.selectText("电子墨水屏", "屏")
	q := h.app.rd.rangeText(h.app.rd.sel.start, h.app.rd.sel.end)
	h.want(strings.Contains(q, "电子墨水屏"), "Chinese selection %q", q)
	h.tap("sel:search")
	h.want(h.state().Overlay == "book-search" && h.has("book-search:hit:2"), "search for selected text: %+v", h.state())
	h.tap("book-search:close")
}

func TestScannedPageHandwriting(t *testing.T) {
	h := newHarness(t, hopts{})
	id := h.openBook("旧年历")
	h.want(!h.app.rd.cur.text, "the scanned fixture must have no text layer")
	h.longPress(600, 800)
	h.release(600, 800)
	h.want(h.state().Overlay == "scan-page", "long press on a scanned page must explain and offer handwriting: %+v", h.state())
	h.shot("scan-page-dialog")
	h.tap("scan-page:ink")
	h.want(h.state().Ink, "handwriting mode not active")

	win := h.app.rd.window()
	win.Min.Y, win.Max.Y = 200, 1500 // below the handwriting bar
	base := h.darkPixels(win)
	from := len(h.disp.Updates())
	h.drawStroke(image.Pt(300, 500), image.Pt(380, 560), image.Pt(460, 620), image.Pt(560, 700), image.Pt(700, 760))
	fast := 0
	for _, m := range h.modes(from) {
		if m == hal.RefreshFast {
			fast++
		}
	}
	h.want(fast >= 4, "handwriting must use fast partial refreshes while drawing, got %v", h.modes(from))
	h.drawStroke(image.Pt(300, 900), image.Pt(500, 900), image.Pt(700, 900))
	h.drawStroke(image.Pt(300, 1000), image.Pt(700, 1100))
	h.want(h.app.rd.strokeCount() == 3, "three strokes expected, got %d", h.app.rd.strokeCount())
	three := h.darkPixels(win)
	h.want(three > base+1500, "strokes not visible: %d -> %d", base, three)
	h.shot("ink")

	// page turns with the keys still work while writing; touch does not turn
	h.tapXY(1200, 800)
	h.want(h.state().Page == 1, "a touch in handwriting mode must not turn the page")
	h.tap("ink:undo") // removes the dot the tap above left
	h.want(h.app.rd.strokeCount() == 3, "undo of the stray dot: %d", h.app.rd.strokeCount())
	h.tap("ink:undo")
	h.want(h.app.rd.strokeCount() == 2 && h.darkPixels(win) < three, "undo did not remove the last stroke")
	h.key(hal.KeyNext)
	h.want(h.state().Page == 2 && h.app.rd.strokeCount() == 0, "next page while writing: %+v", h.state())
	h.drawStroke(image.Pt(400, 400), image.Pt(600, 600))
	h.key(hal.KeyPrev)
	h.want(h.state().Page == 1 && h.app.rd.strokeCount() == 2, "strokes of page 1 must come back: %d", h.app.rd.strokeCount())
	h.tap("ink:done")
	h.want(!h.state().Ink, "handwriting mode must end")

	// stored apart from the PDF, per page
	_, ink := h.lib.BookAnnotations(id)
	h.want(len(ink) == 2 && len(ink[1].Strokes) == 2 && len(ink[2].Strokes) == 1, "stored ink: %v", ink)
	pdfPath, _ := h.lib.FilePath(id)
	orig, _ := os.ReadFile(filepath.Join(repoRoot(t), "fixtures", "books", "旧年历（影印版）.pdf"))
	now, _ := os.ReadFile(pdfPath)
	h.want(string(orig) == string(now), "the PDF file was modified")

	// survives closing the book and a restart of the UI
	h.leaveReader()
	h.stop()
	h2 := newHarness(t, hopts{dir: h.dir})
	h2.openBook("旧年历")
	h2.want(h2.app.rd.strokeCount() == 2, "ink lost after restart: %d strokes", h2.app.rd.strokeCount())
	h2.want(h2.darkPixels(win) > base+800, "restored ink not drawn")

	// clear the page
	h2.openToolbar()
	h2.tap("reader:ink")
	h2.tap("ink:clear")
	h2.tap("ink-clear:ok")
	h2.want(h2.app.rd.strokeCount() == 0, "clear did not remove the strokes")
	h2.tap("ink:done")
	_, ink = h2.lib.BookAnnotations(id)
	h2.want(len(ink) == 1 && ink[2] != nil, "page 1 ink must be gone, page 2 kept: %v", ink)

	// handwriting also works on a page with text
	h2.leaveReader()
	h2.openBook("Lighthouse")
	h2.openToolbar()
	h2.tap("reader:ink")
	h2.drawStroke(image.Pt(200, 300), image.Pt(900, 320))
	h2.tap("ink:done")
	_, ink = h2.lib.BookAnnotations(h2.bookID("Lighthouse"))
	h2.want(len(ink[1].Strokes) == 1, "ink on a text page not stored")
}

// ---- search ---------------------------------------------------------------------------------

func TestSearch(t *testing.T) {
	h := newHarness(t, hopts{})
	id := h.openBook("Lighthouse")
	h.key(hal.KeyNext)
	h.openToolbar()
	h.tap("reader:bookmark")
	h.pageNote("storm warning")

	// in-book search from the toolbar
	h.openToolbar()
	h.tap("reader:search")
	h.typeText("book-search-input", "keeper")
	h.tap("book-search-input:key:submit")
	h.want(h.state().Overlay == "book-search", "in-book results missing: %+v", h.state())
	h.shot("book-search")
	var hitPage string
	for hid := range h.app.Hits() {
		if strings.HasPrefix(hid, "book-search:hit:") && hid != "book-search:hit:2" {
			hitPage = hid
		}
	}
	h.want(h.has("book-search:hit:2"), "page 2 contains 'Keeper' and must be listed: %v", h.app.Hits())
	if hitPage == "" {
		hitPage = "book-search:hit:2"
	}
	h.tap(hitPage)
	h.want(h.state().Overlay == "" && "book-search:hit:"+itoa(h.state().Page) == hitPage, "jump to the hit page: %+v", h.state())
	h.want(strings.Contains(strings.ToLower(h.pageText()), "keeper"), "hit page does not contain the word")
	h.want(len(h.app.rd.matchRects("keeper")) > 0, "search focus is not marked on the page")

	// nothing found
	h.openToolbar()
	h.tap("reader:search")
	h.typeText("book-search-input", "zzzqqq")
	h.tap("book-search-input:key:submit")
	h.want(h.state().Overlay == "book-search" && !strings.Contains(strings.Join(keys(h.app.Hits()), " "), "book-search:hit:"), "empty search must say so")
	h.tap("book-search:close")
	h.leaveReader()

	// global search: titles, body, notes, bookmarks
	h.tap("tab:search")
	h.tap("search:field")
	h.typeText("search-input", "lighthouse")
	h.tap("search-input:key:submit")
	sv := &h.app.srch
	h.want(len(sv.rows) > 2, "global search rows: %d", len(sv.rows))
	h.want(strings.HasPrefix(sv.rows[0].head, "书名 · The Lighthouse Ledger"), "title match must come first: %q", sv.rows[0].head)
	h.shot("search-results")
	h.tap("scope:title")
	h.want(len(sv.rows) == 1, "title scope rows: %d", len(sv.rows))
	h.tap("scope:body")
	for _, r := range sv.rows {
		h.want(strings.HasPrefix(r.head, "正文"), "body scope row %q", r.head)
	}
	h.tap("search:row:0")
	s := h.state()
	h.want(s.View == "reader" && s.BookID == id && strings.Contains(strings.ToLower(h.pageText()), "lighthouse"), "body result must open the page: %+v", s)
	// the way back is always the same: reader -> book -> library
	h.leaveReader()
	h.tap("tab:search")
	h.want(h.app.srch.query == "lighthouse" && len(sv.rows) > 0, "the search page must keep the last query")

	h.tap("scope:notes")
	h.tap("search:field")
	for i := 0; i < len("lighthouse"); i++ {
		h.tap("search-input:key:backspace")
	}
	h.typeText("search-input", "storm")
	h.tap("search-input:key:submit")
	h.want(len(sv.rows) == 1 && strings.HasPrefix(sv.rows[0].head, "笔记"), "note search: %+v", heads(sv.rows))
	h.tap("search:row:0")
	h.want(h.state().View == "reader" && h.state().Page == 2, "note result must open page 2: %+v", h.state())
	h.leaveReader()
	h.tap("tab:search")
	h.tap("scope:bookmarks")
	h.tap("search:field")
	for i := 0; i < len("storm"); i++ {
		h.tap("search-input:key:backspace")
	}
	h.typeText("search-input", "2")
	h.tap("search-input:key:submit")
	h.want(len(sv.rows) >= 1 && strings.HasPrefix(sv.rows[0].head, "书签"), "bookmark search: %+v", heads(sv.rows))

	// scanned book: searching inside explains why nothing is found
	h.tap("tab:library")
	h.openBook("旧年历")
	h.openToolbar()
	h.tap("reader:search")
	h.typeText("book-search-input", "year")
	h.tap("book-search-input:key:submit")
	h.want(h.state().Overlay == "book-search", "scanned search overlay: %+v", h.state())
	h.tap("book-search:close")
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func keys(m map[string][4]int) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func heads(rows []searchRow) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.head)
	}
	return out
}

// ---- notes and export ---------------------------------------------------------------------------

func TestNotesListAndExport(t *testing.T) {
	h := newHarness(t, hopts{})
	id := h.openBook("Lighthouse")
	h.key(hal.KeyNext)
	h.selectText("lighthouse stood", "forty")
	h.tap("sel:note")
	h.typeText("highlight-note", "opening line")
	h.tap("highlight-note:key:submit")
	h.openToolbar()
	h.tap("reader:bookmark")
	h.pageNote("remember this")
	h.openToolbar()
	h.tap("reader:ink")
	h.drawStroke(image.Pt(300, 1300), image.Pt(600, 1350))
	h.tap("ink:done")
	h.leaveReader()

	h.tap("tab:notes")
	nv := &h.app.notes
	h.want(len(nv.items) == 4, "notes list must show highlight, bookmark, note and handwriting: %d", len(nv.items))
	h.shot("notes")
	for filter, want := range map[string]int{"highlight": 1, "note": 2, "bookmark": 1, "ink": 1, "all": 4} {
		h.tap("filter:" + filter)
		h.want(len(nv.items) == want, "filter %s shows %d, want %d", filter, len(nv.items), want)
	}
	h.tap("filter:all")

	// export in all three formats: asked for from a computer ("readeros ctl
	// export-notes"), there is no control for it on the device
	h.want(!h.has("notes:export"), "the notes tab must not offer an export")
	exports := filepath.Join(h.dir, "Exports")
	for _, f := range []string{"txt", "md", "json"} {
		ex, err := h.lib.ExportNotes(f, "")
		h.want(err == nil && ex.ItemCount > 0, "export %s: %+v %v", f, ex, err)
	}
	ents, _ := os.ReadDir(exports)
	got := map[string]string{}
	for _, e := range ents {
		data, _ := os.ReadFile(filepath.Join(exports, e.Name()))
		got[filepath.Ext(e.Name())] = string(data)
	}
	h.want(len(got) == 3, "three export files expected, got %v", ents)
	for ext, text := range got {
		h.want(strings.Contains(text, "The Lighthouse Ledger") && strings.Contains(text, "opening line") && strings.Contains(text, "remember this") && strings.Contains(text, "lighthouse stood"),
			"export %s is incomplete:\n%s", ext, text)
	}
	h.want(strings.Contains(got[".md"], "# ") && strings.Contains(got[".md"], "> "), "markdown structure missing:\n%s", got[".md"])
	var parsed struct {
		Format string
		Books  []struct {
			Title                                     string
			Highlights, Notes, Handwriting, Bookmarks []map[string]any
		}
	}
	h.want(json.Unmarshal([]byte(got[".json"]), &parsed) == nil && parsed.Format == "readeros-notes" && len(parsed.Books) == 1, "JSON export: %s", got[".json"])
	b := parsed.Books[0]
	h.want(len(b.Highlights) == 1 && len(b.Notes) == 1 && len(b.Handwriting) == 1 && len(b.Bookmarks) == 1, "JSON export content: %s", got[".json"])

	// open an entry, jump to its page
	var note core.Annotation
	for _, it := range nv.items {
		if it.Kind == "note" {
			note = it
		}
	}
	h.tap("note:" + note.ID)
	h.want(h.state().Overlay == "note-item", "note dialog: %+v", h.state())
	h.tap("note-item:goto")
	h.want(h.state().View == "reader" && h.state().Page == 2, "jump from a note: %+v", h.state())
	h.leaveReader()
	h.tap("tab:notes")

	// edit and delete
	h.tap("note:" + note.ID)
	h.tap("note-item:edit")
	h.typeText("note-edit", " twice")
	h.tap("note-edit:key:submit")
	ok := false
	for _, a := range h.annotations(id) {
		if a.ID == note.ID && a.Note == "remember this twice" {
			ok = true
		}
	}
	h.want(ok, "edited note not saved: %+v", h.annotations(id))
	h.tap("note:" + note.ID)
	h.tap("note-item:delete")
	h.tap("note-delete:cancel")
	h.want(len(nv.items) == 4, "cancelled delete removed something")
	h.tap("note:" + note.ID)
	h.tap("note-item:delete")
	h.tap("note-delete:ok")
	h.want(len(nv.items) == 3, "note not deleted: %d", len(nv.items))

	// notes of one book from its detail page
	h.tap("tab:library")
	h.tap("book:" + id)
	h.tap("detail:notes")
	h.want(h.state().View == "notes" && len(nv.items) == 3, "book notes: %+v", h.state())

	// an empty list exports nothing and says so
	h.key(hal.KeyHome)
	h.key(hal.KeyHome)
	other := h.bookID("纸上的光")
	h.tap("book:" + other)
	h.tap("detail:notes")
	h.want(len(nv.items) == 0, "other book must have no notes")
}

// ---- settings and hardware -----------------------------------------------------------------------

func TestBrightnessWifiBatteryUSB(t *testing.T) {
	h := newHarness(t, hopts{})
	h.tap("tab:settings")
	start := h.sim.State().Frontlight
	h.tap("brightness:up")
	h.tap("brightness:up")
	h.want(h.sim.State().Frontlight == start+2 && h.app.hw.Frontlight == start+2, "brightness up: %d", h.sim.State().Frontlight)
	h.tap("brightness:down")
	h.want(h.sim.State().Frontlight == start+1, "brightness down: %d", h.sim.State().Frontlight)
	h.tap("brightness:set:24")
	h.want(h.sim.State().Frontlight == 24, "brightness max: %d", h.sim.State().Frontlight)
	h.tap("brightness:up")
	h.want(h.sim.State().Frontlight == 24, "brightness must stop at the maximum")
	h.tap("brightness:set:1")
	h.want(h.sim.State().Frontlight == 1, "tapping the first cell: %d", h.sim.State().Frontlight)
	h.tap("brightness:down")
	h.tap("brightness:down")
	h.want(h.sim.State().Frontlight == 0, "brightness must stop at zero")

	// A reading of the hardware state that was asked for before the level
	// changed must not pull the bar back.
	h.app.refreshHardwareAsync()
	h.app.setBrightness(7)
	h.settle()
	h.want(h.app.hw.Frontlight == 7 && h.sim.State().Frontlight == 7, "a stale reading moved the bar: shown %d, real %d", h.app.hw.Frontlight, h.sim.State().Frontlight)
	h.app.flGen++ // as if a change were on its way
	h.app.flBusy++
	h.app.hw.Frontlight = 9
	h.app.refreshHardwareAsync()
	h.settle()
	h.want(h.app.hw.Frontlight == 9, "a reading taken while a change is on its way must keep the level on the screen, got %d", h.app.hw.Frontlight)
	h.app.flBusy--
	h.app.setBrightness(0)
	h.settle()
	h.want(h.app.hw.Frontlight == 0 && h.sim.State().Frontlight == 0, "back to zero: %d", h.app.hw.Frontlight)

	// Wi-Fi: scan, wrong password, right password, disconnect, radio off
	h.tap("wifi:scan")
	h.want(h.has("wifi:net:ReaderLab-5G") && h.has("wifi:net:Library Guest"), "scan results missing: %v", keys(h.app.Hits()))
	h.tap("wifi:net:ReaderLab-5G")
	h.want(h.state().Overlay == "wifi-password", "a secured network must ask for the password")
	h.typeText("wifi-password", "short")
	h.tap("wifi-password:key:submit")
	h.want(strings.Contains(h.app.set.wifiMsg, "至少 8 位") && h.sim.State().WifiSSID == "" && !h.has("wifi-password:key:chinese"), "short password: %q", h.app.set.wifiMsg)
	h.tap("wifi:net:ReaderLab-5G")
	h.typeText("wifi-password", "wrongpassword")
	h.tap("wifi-password:key:submit")
	h.want(strings.Contains(h.app.set.wifiMsg, "密码错误") && h.app.hw.Wifi.State != "connected", "wrong password: %q %+v", h.app.set.wifiMsg, h.app.hw.Wifi)
	h.tap("wifi:net:ReaderLab-5G")
	h.typeText("wifi-password", "paperwhite")
	h.tap("wifi-password:key:submit")
	h.want(h.app.hw.Wifi.State == "connected" && h.app.hw.Wifi.SSID == "ReaderLab-5G" && h.app.hw.Wifi.IP != "", "connect: %+v (%s)", h.app.hw.Wifi, h.app.set.wifiMsg)
	h.shot("wifi-connected")
	h.tap("wifi:disconnect")
	h.want(h.app.hw.Wifi.State == "disconnected", "disconnect: %+v", h.app.hw.Wifi)
	h.tap("wifi:scan")
	h.tap("wifi:net:ReaderLab-5G") // remembered: no password prompt
	h.want(h.state().Overlay == "" && h.app.hw.Wifi.State == "connected", "known network must reconnect without a password: %+v", h.app.hw.Wifi)
	h.tap("wifi:scan")
	h.tap("wifi:net:Library Guest") // open network
	h.want(h.app.hw.Wifi.SSID == "Library Guest", "open network: %+v", h.app.hw.Wifi)
	h.tap("wifi:toggle")
	h.want(h.app.hw.Wifi.State == "disabled" && !h.sim.State().WifiOn, "radio off: %+v", h.app.hw.Wifi)
	h.tap("wifi:toggle")
	h.want(h.app.hw.Wifi.Enabled, "radio on: %+v", h.app.hw.Wifi)

	// battery: the level shown follows the hardware
	bar := image.Rect(1264-110, 16, 1264-40, 50)
	full := h.darkPixels(bar)
	h.sim.Edit(func(s *hal.SimState) { s.Battery.Percent = 9; s.Battery.Charging = true })
	h.tap("tab:library")
	h.tap("tab:settings")
	h.want(h.app.hw.Battery.Percent == 9 && h.app.hw.Battery.Charging, "battery state: %+v", h.app.hw.Battery)
	h.want(h.darkPixels(bar) < full, "battery icon did not change (%d -> %d)", full, h.darkPixels(bar))

	// USB: storage needs a confirmation because it cuts the USB network
	h.tap("usb:storage")
	h.want(h.state().Overlay == "usb-storage", "USB storage must be confirmed")
	h.tap("usb-storage:cancel")
	h.want(h.sim.State().USBMode != hal.USBStorage, "cancelled switch changed the mode")
	h.tap("usb:storage")
	h.tap("usb-storage:ok")
	h.want(h.sim.State().USBMode == hal.USBStorage && h.app.hw.USB.Mode == hal.USBStorage, "USB storage: %+v", h.app.hw.USB)
	h.tap("usb:network")
	h.want(h.sim.State().USBMode == hal.USBNetwork && h.app.hw.USB.Address != "", "USB network: %+v", h.app.hw.USB)

	// a failing hardware call is reported and does not break the page
	h.allowErr = true
	h.sim.Edit(func(s *hal.SimState) { s.Fail = map[string]string{"frontlight.set": "i2c timeout"} })
	h.tap("brightness:up")
	h.want(h.state().View == "settings" && h.app.Metrics.Recovered == 0, "hardware failure broke the UI: %+v", h.state())
	h.sim.Edit(func(s *hal.SimState) { s.Fail = nil })
	h.tap("brightness:up")
	h.want(h.sim.State().Frontlight == 1, "brightness after the fault cleared: %d", h.sim.State().Frontlight)
}

// Interface changes use the interface waveform; typing uses fast black and
// white updates and the typed region is shown again with its gray levels
// once the typing has stopped.
func TestRefreshClassesOfTheInterface(t *testing.T) {
	h := newHarness(t, hopts{})
	h.app.settleWait = 30 * time.Millisecond
	h.tap("tab:search")
	from := len(h.disp.Updates())
	h.tap("search:field")
	for _, m := range h.modes(from) {
		h.want(m == hal.RefreshUI, "opening the keyboard must be an interface update, got %v", h.modes(from))
	}
	from = len(h.disp.Updates())
	h.typeText("search-input", "sto")
	ups := h.disp.Updates()[from:]
	h.want(len(ups) == 3, "three keys, three updates: %v", h.modes(from))
	var typed image.Rectangle
	for _, u := range ups {
		h.want(u.Mode == hal.RefreshFast, "typing must use fast updates, got %v", h.modes(from))
		typed = typed.Union(u.Rect)
	}
	// nothing more is typed: the region gets its gray levels back
	from = len(h.disp.Updates())
	deadline := time.Now().Add(3 * time.Second)
	for len(h.disp.Updates()) == from && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		h.app.Step()
	}
	ups = h.disp.Updates()[from:]
	h.want(len(ups) == 1 && ups[0].Mode == hal.RefreshUI && typed.In(ups[0].Rect), "the typed region %v must be shown again as an interface update, got %+v", typed, ups)
	h.want(h.app.settle.Empty(), "nothing left to settle")
	// and only once
	time.Sleep(80 * time.Millisecond)
	h.app.Step()
	h.want(len(h.disp.Updates()) == from+1, "settled more than once: %v", h.modes(from))

	// A frame that redraws the region anyway makes the extra update unnecessary.
	h.typeText("search-input", "r")
	from = len(h.disp.Updates())
	h.tap("search-input:key:submit")
	h.want(h.app.settle.Empty(), "closing the keyboard redraws the typed region")
	time.Sleep(80 * time.Millisecond)
	h.app.Step()
	for _, m := range h.modes(from) {
		h.want(m == hal.RefreshUI, "search results are interface updates, got %v", h.modes(from))
	}
}

func TestRotationAndLandscapeLayout(t *testing.T) {
	h := newHarness(t, hopts{})
	h.tap("tab:settings")
	h.tap("wifi:scan")
	h.tap("display:rotate")
	s := h.state()
	h.want(s.Rotation == landscapeDeg && s.Width == 1680 && s.Height == 1264, "landscape: %+v", s)
	h.shot("settings-landscape")
	// every control stays between the status bar and the tab bar
	area := h.app.contentRect()
	for id, r := range h.app.Hits() {
		if strings.HasPrefix(id, "tab:") {
			continue
		}
		h.want(r[1] >= area.Min.Y && r[3] <= area.Max.Y && r[0] >= 0 && r[2] <= s.Width, "control %s is outside the content area: %v", id, r)
	}
	for _, id := range []string{"brightness:up", "wifi:scan", "usb:network", "display:rotate", "system:shutdown", "power:sleep"} {
		h.want(h.has(id), "control %s missing in landscape", id)
	}
	h.tap("brightness:up") // touch coordinates are rotated correctly
	h.want(h.sim.State().Frontlight == 11, "touch mapping in landscape is wrong: %d", h.sim.State().Frontlight)

	for _, tab := range []string{"library", "search", "notes"} {
		h.tap("tab:" + tab)
		h.want(h.state().View == tab, "tab %s in landscape", tab)
		h.shot("landscape-" + tab)
	}
	h.tap("tab:library")
	h.openBook("Lighthouse")
	h.want(h.state().Segments == 2, "a book in landscape is as wide as the screen and read in two parts: %+v", h.state())
	h.key(hal.KeyNext)
	h.want(h.state().Page == 1 && h.state().Segment == 1, "the lower part of the page comes first: %+v", h.state())
	h.key(hal.KeyNext)
	h.want(h.state().Page == 2 && h.state().Segment == 0, "page turn in landscape: %+v", h.state())
	h.shot("landscape-reader")
	h.tapXY(840, 632)
	h.tap("reader:ink")
	h.tap("ink:text")
	h.shot("landscape-keyboard")
	for id, r := range h.app.Hits() {
		h.want(r[0] >= 0 && r[2] <= 1680 && r[1] >= 0 && r[3] <= 1264, "keyboard control %s is off screen: %v", id, r)
	}
	h.typeText("page-note", "wide")
	h.tap("page-note:key:submit")
	h.leaveReader()

	// the orientation is a saved preference
	h.stop()
	h2 := newHarness(t, hopts{dir: h.dir})
	h2.want(h2.state().Rotation == landscapeDeg && h2.state().Width == 1680, "rotation not restored after restart: %+v", h2.state())
	h2.tap("tab:settings")
	h2.tap("display:rotate")
	h2.want(h2.state().Rotation == 0 && h2.state().Width == 1264, "back to portrait: %+v", h2.state())

	// the refresh interval is fixed: no control for it, and nothing resets
	// the settings as a whole
	_, hasInterval := h2.app.Hits()["display:refresh"]
	h2.want(!hasInterval, "the settings page must not offer a refresh interval")
	h2.tap("settings:" + setDevice)
	_, hasReset := h2.app.Hits()["system:reset"]
	h2.want(!hasReset, "the settings page must not offer a reset of the preferences")
}

func TestSleepWake(t *testing.T) {
	h := newHarness(t, hopts{})
	id := h.openBook("Lighthouse")
	h.key(hal.KeyNext)
	h.key(hal.KeyNext)
	from := len(h.disp.Updates())
	h.key(hal.KeyPower)
	s := h.state()
	h.want(s.Asleep, "power key must put the device to sleep")
	h.shot("sleep")
	ups := h.disp.Updates()[from:]
	h.want(len(ups) >= 1 && ups[len(ups)-1].Mode == hal.RefreshFull, "the sleep screen needs a full refresh: %v", h.modes(from))
	h.want(h.sim.State().Suspends == 0, "the SoC must not stop before the panel has the sleep screen")
	h.waitSuspended(1)
	card, _ := h.lib.Card(id)
	h.want(card.State.Page == 3, "position must be saved before sleeping: %+v", card.State)

	// asleep: touches and page keys do nothing
	h.touch(hal.TouchDown, 1100, 800)
	h.touch(hal.TouchUp, 1100, 800)
	h.in.Inject(hal.InputEvent{Kind: hal.KeyDown, Key: hal.KeyNext})
	h.app.Step()
	h.want(h.app.asleep && h.app.rd.page == 3, "input while asleep must be ignored")

	// the power key wakes the device (the kernel resumes, then the key arrives)
	h.wakeUp()
	s = h.state()
	h.want(!s.Asleep && s.View == "reader" && s.Page == 3, "wake must return to the same page: %+v", s)
	h.want(strings.Contains(h.pageText(), "- 3 -"), "page content after wake")
	h.key(hal.KeyPower) // key bounce right after waking must not sleep again
	h.want(!h.state().Asleep, "the wake key press put the device back to sleep")

	// sleeping from the settings page, waking by the kernel alone (lid, timer)
	h.leaveReader()
	h.tap("tab:settings")
	time.Sleep(1600 * time.Millisecond)
	h.tap("power:sleep")
	h.want(h.app.asleep, "sleep button")
	h.resume()
	h.waitAwake()
	h.want(!h.state().Asleep && h.state().View == "settings", "resume must wake the UI: %+v", h.state())
}

func TestRecoveryEntryAndSystemActions(t *testing.T) {
	var actions []string
	fail := false
	h := newHarness(t, hopts{env: func(e *Env) {
		e.SystemAction = func(a string) error {
			actions = append(actions, a)
			if fail {
				return errors.New("no previous version installed")
			}
			return nil
		}
	}})
	h.tap("tab:settings")
	h.want(!h.has("system:recovery"), "the settings must not offer the recovery mode")
	h.enterRecovery()
	h.want(h.state().Mode == "recovery" && h.has("recovery:rollback") && h.has("recovery:restart-ui") && h.has("recovery:reboot") && h.has("recovery:shutdown"),
		"recovery screen: %+v %v", h.state(), keys(h.app.Hits()))
	h.shot("recovery")
	h.tap("recovery:restart-ui")
	h.tap("confirm-restart-ui:ok")
	h.want(len(actions) == 1 && actions[0] == "restart-ui", "restart-ui action: %v", actions)
	h.tapXY(632, 1500)
	h.tap("recovery:rollback")
	h.tap("confirm-rollback:cancel")
	h.want(len(actions) == 1, "cancelled rollback ran")
	fail = true
	h.allowErr = true
	h.tap("recovery:rollback")
	h.tap("confirm-rollback:ok")
	h.want(h.state().Overlay == "action-failed" && actions[len(actions)-1] == "rollback", "failed rollback must be reported: %+v", h.state())
	h.tap("action-failed:ok")
	// The simulated device keeps running after a power action: the power-off
	// picture is taken down again and the failure is reported.
	h.app.powerOffWait = 20 * time.Millisecond
	h.tap("recovery:reboot")
	h.tap("confirm-reboot:ok")
	h.want(h.sim.State().Reboots == 1, "reboot not requested")
	h.waitOverlay("action-failed")
	h.tap("action-failed:ok")
	h.tap("recovery:shutdown")
	h.tap("confirm-shutdown:ok")
	h.want(h.sim.State().Shutdowns == 1, "shutdown not requested")
	h.waitOverlay("action-failed")
	h.tap("action-failed:ok")
	h.tap("recovery:return")
	h.want(h.state().Mode == "readeros" && h.state().View == "library", "return from recovery: %+v", h.state())
}

// The minimal recovery UI needs neither the library nor the PDF engine nor
// the hardware service: it must come up when everything else is broken.
func TestRecoveryOnlyWithoutLibraryOrHardware(t *testing.T) {
	disp := hal.NewSimDisplay(1264, 1680, 8)
	in := hal.NewSimInput()
	var actions []string
	app := New(Env{Display: disp, Input: in, Version: "test", RecoveryOnly: true, RecoveryReason: "ReaderOS 界面连续启动失败。",
		SystemAction: func(a string) error { actions = append(actions, a); return nil },
		SSHInfo:      func(hal.Snapshot) string { return "SSH：root@192.168.15.244" }})
	app.Start()
	defer app.Stop()
	step := func() {
		for i := 0; i < 20; i++ {
			app.Step()
			time.Sleep(2 * time.Millisecond)
		}
	}
	step()
	s := app.State()
	if s.Mode != "recovery" {
		t.Fatalf("state %+v", s)
	}
	hits := app.Hits()
	if _, ok := hits["recovery:return"]; ok {
		t.Fatal("recovery-only mode must not offer the broken UI")
	}
	tap := func(id string) {
		r, ok := app.Hits()[id]
		if !ok {
			t.Fatalf("no %s in %v", id, keys(app.Hits()))
		}
		time.Sleep(400 * time.Millisecond)
		in.Inject(hal.InputEvent{Kind: hal.TouchDown, X: (r[0] + r[2]) / 2, Y: (r[1] + r[3]) / 2})
		in.Inject(hal.InputEvent{Kind: hal.TouchUp, X: (r[0] + r[2]) / 2, Y: (r[1] + r[3]) / 2})
		step()
	}
	tap("recovery:rollback")
	tap("confirm-rollback:ok")
	if len(actions) != 1 || actions[0] != "rollback" {
		t.Fatalf("actions %v", actions)
	}
	// keys cannot leave recovery
	in.Inject(hal.InputEvent{Kind: hal.KeyDown, Key: hal.KeyHome})
	in.Inject(hal.InputEvent{Kind: hal.KeyDown, Key: hal.KeyNext})
	step()
	if app.State().Mode != "recovery" || app.Metrics.Recovered != 0 {
		t.Fatalf("state %+v", app.State())
	}
	if len(disp.Updates()) == 0 {
		t.Fatal("nothing was drawn")
	}
}

// ---- persistence, robustness, e-ink behaviour --------------------------------------------------------

func TestRestartKeepsEverything(t *testing.T) {
	h := newHarness(t, hopts{})
	id := h.openBook("Lighthouse")
	for i := 0; i < 4; i++ {
		h.key(hal.KeyNext)
	}
	h.openToolbar()
	h.tap("reader:bookmark")
	h.selectText("the", "the")
	h.tap("sel:highlight")
	// power is cut while reading: no orderly shutdown of the reader
	h.settle()
	h.stopped = true
	h.app.stopping.Store(true)
	close(h.app.quit)

	h2 := newHarness(t, hopts{dir: h.dir})
	h2.want(h2.state().View == "library" && len(h2.lib.List()) == 5, "restart must show the library: %+v", h2.state())
	card, _ := h2.lib.Card(id)
	h2.want(card.State.Page == 5 && card.Counts.Bookmarks == 1 && card.Counts.Highlights == 1, "data lost by the restart: %+v %+v", card.State, card.Counts)
	stats := h2.lib.Stats()
	h2.want(stats.FilesParsed == 0, "a restart must use the metadata cache instead of parsing %d PDFs again", stats.FilesParsed)
	h2.tap("book:" + id)
	h2.tap("detail:read")
	h2.want(h2.state().Page == 5, "reading position after restart: %+v", h2.state())
}

func TestTouchBounceAndStaleTaps(t *testing.T) {
	h := newHarness(t, hopts{})
	id := h.bookID("纸上的光")
	r, _ := h.rect("book:" + id)
	x, y := (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2
	// a finger bounce: two taps a few milliseconds apart on the same spot
	h.touch(hal.TouchDown, x, y)
	h.touch(hal.TouchUp, x, y)
	h.app.Step()
	h.touch(hal.TouchDown, x+3, y+2)
	h.touch(hal.TouchUp, x+3, y+2)
	h.settle()
	s := h.state()
	h.want(s.View == "detail", "the second tap of a bounce must not act on the new screen: %+v", s)
	h.want(s.Metrics.BounceBlocked+s.Metrics.TapsDropped >= 1, "bounce was not counted: %+v", s.Metrics)

	// taps queued while the screen was busy belong to the old screen
	old := time.Now().Add(-2 * time.Second)
	rr, _ := h.rect("detail:read")
	h.in.Inject(hal.InputEvent{Kind: hal.TouchDown, X: (rr.Min.X + rr.Max.X) / 2, Y: (rr.Min.Y + rr.Max.Y) / 2, Time: old})
	h.in.Inject(hal.InputEvent{Kind: hal.TouchUp, X: (rr.Min.X + rr.Max.X) / 2, Y: (rr.Min.Y + rr.Max.Y) / 2, Time: old})
	h.settle()
	h.want(h.state().View == "detail" && h.state().Metrics.TapsDropped >= 1, "a stale tap was delivered: %+v", h.state())

	// a drag is not a tap
	h.touch(hal.TouchDown, (rr.Min.X+rr.Max.X)/2, (rr.Min.Y+rr.Max.Y)/2)
	h.touch(hal.TouchMove, (rr.Min.X+rr.Max.X)/2+60, (rr.Min.Y+rr.Max.Y)/2+50)
	h.touch(hal.TouchUp, (rr.Min.X+rr.Max.X)/2+60, (rr.Min.Y+rr.Max.Y)/2+50)
	h.settle()
	h.want(h.state().View == "detail", "a drag must not press a button")

	// rapid page keys are all counted, none lost, none doubled
	h.tap("detail:read")
	for i := 0; i < 3; i++ {
		h.in.Inject(hal.InputEvent{Kind: hal.KeyDown, Key: hal.KeyNext})
		h.in.Inject(hal.InputEvent{Kind: hal.KeyUp, Key: hal.KeyNext})
	}
	h.settle()
	p := h.state().Page
	h.want(p >= 2 && p <= 4, "rapid keys: page %d", p)
}

func TestEinkRefreshBehaviour(t *testing.T) {
	h := newHarness(t, hopts{})
	first := h.disp.Updates()
	h.want(len(first) >= 1 && first[0].Mode == hal.RefreshFull && first[0].Rect == image.Rect(0, 0, 1264, 1680), "the first frame must be a full refresh of the whole panel: %+v", first)

	// nothing happens: nothing is refreshed (a new minute on the clock is
	// something happening: look again in that case)
	from := len(h.disp.Updates())
	for try := 0; try < 2; try++ {
		from = len(h.disp.Updates())
		clock := h.app.clock
		for i := 0; i < 50; i++ {
			h.app.Step()
			time.Sleep(2 * time.Millisecond)
		}
		if h.app.clock == clock {
			break
		}
		h.settle()
	}
	h.want(len(h.disp.Updates()) == from, "idle UI refreshed the panel %d times: %+v", len(h.disp.Updates())-from, h.disp.Updates()[from:])

	// a small change refreshes a small area
	from = len(h.disp.Updates())
	h.tap("category:score")
	ups := h.disp.Updates()[from:]
	h.want(len(ups) == 1 && ups[0].Mode != hal.RefreshFull, "category switch: %+v", ups)
	h.want(ups[0].Rect.Min.Y > 60 && ups[0].Rect.Max.Y < 1560, "category switch must not touch status and tab bar: %v", ups[0].Rect)
	h.tap("category:book")

	// page turns: partial refreshes, a full one every sixth turn
	h.openBook("Lighthouse")
	from = len(h.disp.Updates())
	for i := 0; i < 12; i++ {
		h.key(hal.KeyNext)
	}
	var fulls []int
	n := 0
	for _, u := range h.disp.Updates()[from:] {
		n++
		if u.Mode == hal.RefreshFull {
			fulls = append(fulls, n)
		}
	}
	h.want(n == 12, "12 page turns must cause exactly 12 refreshes, got %d", n)
	h.want(len(fulls) == 2 && fulls[0] == 6 && fulls[1] == 12, "full refresh on every sixth turn, got %v", fulls)

	// the toolbar appears with one refresh, not an animation
	from = len(h.disp.Updates())
	h.tapXY(632, 840)
	h.want(len(h.disp.Updates())-from == 1, "toolbar took %d refreshes", len(h.disp.Updates())-from)

	// manual clean-up refresh
	h.leaveReader()
	h.tap("tab:settings")
	from = len(h.disp.Updates())
	h.tap("display:clean")
	ups = h.disp.Updates()[from:]
	h.want(len(ups) == 1 && ups[0].Mode == hal.RefreshFull && ups[0].Rect == image.Rect(0, 0, 1264, 1680), "manual full refresh: %+v", ups)
}

func TestPanicIsContained(t *testing.T) {
	h := newHarness(t, hopts{})
	h.allowErr = true
	h.openBook("Lighthouse")
	h.key(hal.KeyNext)
	h.app.Post(func() { panic("simulated bug in a view") })
	h.settle()
	s := h.state()
	h.want(s.Metrics.Recovered == 1 && s.Mode == "readeros" && s.View == "library", "a panic must fall back to the library: %+v", s)
	h.want(strings.Contains(s.Toast, "内部错误"), "the user must be told: %q", s.Toast)
	// the UI keeps working and the position before the crash was saved
	id := h.bookID("Lighthouse")
	h.tapXY(632, 1300)
	h.tap("book:" + id)
	h.tap("detail:read")
	h.want(h.state().View == "reader" && h.state().Page == 2, "reading after a recovered panic: %+v", h.state())
}

func TestPDFHelperCrashIsRecovered(t *testing.T) {
	h := newHarness(t, hopts{})
	h.openBook("Lighthouse")
	h.key(hal.KeyNext)
	pid := h.app.rd.client.Pid()
	h.want(pid > 0, "renderer process not running")
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
	time.Sleep(50 * time.Millisecond)
	h.openToolbar()
	h.jumpTo("reader:goto", "goto-page", "9")
	s := h.state()
	h.want(s.View == "reader" && s.Page == 9 && strings.Contains(h.pageText(), "- 9 -"), "the renderer must be restarted transparently: %+v", s)
	h.want(h.app.rd.client.Restarts >= 1 && h.app.rd.client.Pid() != pid, "renderer was not restarted")
}

type deadHardware struct{}

var errDead = errors.New("hardware service unavailable")

func (deadHardware) Snapshot() (hal.Snapshot, error)  { return hal.Snapshot{}, errDead }
func (deadHardware) SetFrontlight(int) error          { return errDead }
func (deadHardware) WifiEnable(bool) error            { return errDead }
func (deadHardware) WifiScan() ([]hal.Network, error) { return nil, errDead }
func (deadHardware) WifiConnect(string, string) error { return errDead }
func (deadHardware) WifiDisconnect() error            { return errDead }
func (deadHardware) USBSetMode(string) error          { return errDead }
func (deadHardware) Suspend() error                   { return errDead }
func (deadHardware) Shutdown() error                  { return errDead }
func (deadHardware) Reboot() error                    { return errDead }

// The UI must stay usable for reading when the hardware service is down.
func TestReadingWorksWithoutHardwareService(t *testing.T) {
	h := newHarness(t, hopts{env: func(e *Env) { e.HW = deadHardware{} }})
	h.allowErr = true
	h.want(h.state().View == "library" && h.app.hwErr != "", "library without hardware service: %+v", h.state())
	h.openBook("Lighthouse")
	h.key(hal.KeyNext)
	h.want(h.state().Page == 2, "reading without the hardware service")
	h.leaveReader()
	h.tap("tab:settings")
	h.shot("settings-no-hardware")
	h.enterRecovery()
	h.want(h.state().Mode == "recovery", "recovery must be reachable without the hardware service")
	h.want(h.app.Metrics.Recovered == 0, "no panic expected")
}

var _ = library.CoverStyles

func TestCoverChoice(t *testing.T) {
	h := newHarness(t, hopts{})
	id := h.bookID("纸上的光")
	h.tap("book:" + id)
	before := h.darkPixels(image.Rect(40, 150, 460, 715))
	h.tap("detail:cover")
	h.want(h.state().Overlay == "cover", "cover dialog")
	h.shot("cover-dialog")
	h.tap("cover:style-2")
	card, _ := h.lib.Card(id)
	h.want(card.Cover.Style == 2 && h.darkPixels(image.Rect(40, 150, 460, 715)) != before, "cover style not applied: %+v", card.Cover)
	h.tap("detail:cover")
	h.tap("cover:page")
	h.settle()
	card, _ = h.lib.Card(id)
	h.want(h.lib.CoverImage(id) != nil, "page cover was not stored")
	h.shot("cover-page")
	h.tap("detail:back")
	h.want(h.state().View == "library", "back to the library")
}

// The first boot as the boot interface: only somebody who can read the screen
// keeps ReaderOS; touches that would land on a screen showing something else
// do not confirm.
func TestBootConfirmation(t *testing.T) {
	var actions []string
	env := func(e *Env) {
		e.BootConfirm = true
		e.SystemAction = func(a string) error { actions = append(actions, a); return nil }
	}
	h := newHarness(t, hopts{env: env})
	h.want(h.state().BootConfirm == BootPending && h.state().Overlay == "boot-confirm", "the question must be on the screen: %+v", h.state())
	h.shot("boot-confirm")
	// blind touches: the middle of the screen, the tab bar, the same spot twice; keys
	for _, p := range []image.Point{{632, 840}, {632, 840}, {160, 1620}, {1100, 120}, {632, 400}} {
		h.tapXY(p.X, p.Y)
		time.Sleep(400 * time.Millisecond)
	}
	h.key(hal.KeyNext)
	h.key(hal.KeyHome)
	h.want(h.state().BootConfirm == BootPending && h.state().Overlay == "boot-confirm" && h.state().View == "library", "blind input must not answer: %+v", h.state())
	keep, _ := h.rect("boot-confirm:keep")
	h.tap("boot-confirm:keep")
	h.want(h.state().BootConfirm == BootPending && !h.has("boot-confirm:keep"), "the first button alone must not confirm: %+v", h.state())
	keep2, _ := h.rect("boot-confirm:keep2")
	h.want(!keep.Overlaps(keep2), "the two buttons must be in different places: %v %v", keep, keep2)
	time.Sleep(400 * time.Millisecond)
	h.tap("boot-confirm:keep2")
	h.want(h.state().BootConfirm == BootKept && h.state().Overlay == "" && len(actions) == 0, "confirmed: %+v %v", h.state(), actions)
	h.tap("tab:settings")
	h.want(h.state().View == "settings", "the UI must work after the confirmation")
	h.stop()

	// "back to the device's own system"
	h2 := newHarness(t, hopts{env: env})
	h2.tap("boot-confirm:stock")
	h2.want(h2.state().BootConfirm == BootDeclined && len(actions) == 1 && actions[0] == "stock", "declined: %+v %v", h2.state(), actions)
	h2.stop()
}

// Both page keys held down return the device to its own system, whatever the
// screen shows.
func TestPageKeyChordLeavesToStock(t *testing.T) {
	var actions []string
	h := newHarness(t, hopts{env: func(e *Env) {
		e.SystemAction = func(a string) error { actions = append(actions, a); return nil }
	}})
	h.app.chordHold = 150 * time.Millisecond
	h.want(h.state().BootConfirm == "", "no question without probation")
	// one key held, or both pressed shortly: nothing
	h.in.Inject(hal.InputEvent{Kind: hal.KeyDown, Key: hal.KeyNext})
	h.settle()
	time.Sleep(250 * time.Millisecond)
	h.settle()
	h.in.Inject(hal.InputEvent{Kind: hal.KeyDown, Key: hal.KeyPrev})
	h.settle()
	h.in.Inject(hal.InputEvent{Kind: hal.KeyUp, Key: hal.KeyPrev})
	h.in.Inject(hal.InputEvent{Kind: hal.KeyUp, Key: hal.KeyNext})
	h.settle()
	time.Sleep(250 * time.Millisecond)
	h.settle()
	h.want(len(actions) == 0, "short presses must not leave: %v", actions)
	h.in.Inject(hal.InputEvent{Kind: hal.KeyDown, Key: hal.KeyNext})
	h.in.Inject(hal.InputEvent{Kind: hal.KeyDown, Key: hal.KeyPrev})
	h.settle()
	time.Sleep(300 * time.Millisecond)
	h.settle()
	h.want(len(actions) == 1 && actions[0] == "stock" && h.state().BootConfirm == BootDeclined, "held chord: %v %+v", actions, h.state())
}

// The device goes to sleep by itself when nobody uses it, but not while the
// cable carries the USB network and not before the boot was confirmed.
func TestIdleSleep(t *testing.T) {
	h := newHarness(t, hopts{})
	a := h.app
	now := time.Now()
	h.want(!a.idleSleepDue(now.Add(time.Hour)), "idle sleep must be off without IDLE_SLEEP_MIN")
	a.env.IdleSleep = 10 * time.Minute
	a.hw.USB = hal.USBStatus{Mode: hal.USBStorage}
	h.want(!a.idleSleepDue(a.lastUse.Add(9*time.Minute)), "slept before the idle time was over")
	h.want(a.idleSleepDue(a.lastUse.Add(10*time.Minute)), "did not sleep after the idle time")

	// a touch starts the idle time again
	a.lastUse = now.Add(-30 * time.Minute)
	h.want(a.idleSleepDue(now), "30 idle minutes must be enough")
	h.tapXY(600, 800)
	h.want(!a.idleSleepDue(time.Now()), "a touch must restart the idle time")

	// USB network in use: an SSH session must not be cut off
	a.lastUse = now.Add(-30 * time.Minute)
	a.hw.USB = hal.USBStatus{Mode: hal.USBNetwork, Address: "192.168.15.244", Connected: true}
	h.want(!a.idleSleepDue(now), "slept although a computer is attached over the USB network")
	a.hw.USB = hal.USBStatus{Mode: hal.USBNetwork, Address: "192.168.15.244"}
	h.want(a.idleSleepDue(now), "network mode without a computer on the cable must not keep the device awake")

	// boot confirmation pending: the boot gate is still waiting for the answer
	a.bootConfirm = BootPending
	h.want(!a.idleSleepDue(now), "slept while the boot confirmation was open")
	a.bootConfirm = ""

	// waking up starts the idle time again
	h.key(hal.KeyPower)
	h.want(h.state().Asleep, "the power key must put the device to sleep")
	h.want(!a.idleSleepDue(now), "already asleep")
	h.waitSuspended(1)
	a.lastUse = now.Add(-30 * time.Minute)
	h.wakeUp()
	h.want(!h.state().Asleep, "the power key must wake the device")
	h.want(!a.idleSleepDue(time.Now()), "the device went back to sleep right after waking up")
}

// TestPowerOffPicture: the picture is on the panel, with a full refresh,
// before the hardware is asked to power off; nothing changes it afterwards.
func TestPowerOffPicture(t *testing.T) {
	pic := image.NewGray(image.Rect(0, 0, 1264, 1680))
	for i := range pic.Pix {
		pic.Pix[i] = 0xff
	}
	mark := image.Rect(500, 700, 760, 980)
	for y := mark.Min.Y; y < mark.Max.Y; y++ {
		for x := mark.Min.X; x < mark.Max.X; x++ {
			pic.SetGray(x, y, color.Gray{})
		}
	}
	path := filepath.Join(t.TempDir(), "poweroff.png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, pic); err != nil {
		t.Fatal(err)
	}
	f.Close()

	h := newHarness(t, hopts{env: func(e *Env) { e.PowerOffImage = path }})
	h.allowErr = true // "the device is still running" is logged at the end

	// the sleep screen is the same page with a small padlock at the top
	h.key(hal.KeyPower)
	h.want(h.state().Asleep, "power key must put the device to sleep")
	h.shot("sleep-logo")
	whole, lockBox := image.Rect(0, 0, 1264, 1680), image.Rect(632-30, sleepLockY-30, 632+30, sleepLockY+30)
	inLock := h.darkPixels(lockBox)
	h.want(h.darkPixels(mark) == mark.Dx()*mark.Dy(), "the sleep screen must show the picture: %d dark pixels in the mark", h.darkPixels(mark))
	h.want(inLock > 600 && inLock < 2000 && h.darkPixels(whole) == mark.Dx()*mark.Dy()+inLock,
		"the sleep screen adds a small padlock and nothing else: %d dark pixels in its box, %d on the panel", inLock, h.darkPixels(whole))
	h.resume()
	h.waitAwake()
	h.want(!h.state().Asleep, "wake: %+v", h.state())

	id := h.openBook("Lighthouse")
	h.key(hal.KeyNext)
	h.leaveReader()
	h.tap("tab:settings")
	from := len(h.disp.Updates())
	h.tap("system:shutdown")
	h.tap("shutdown:ok")
	s := h.state()
	h.want(s.PoweringOff && h.sim.State().Shutdowns == 1, "shutdown: %+v, %d requests", s, h.sim.State().Shutdowns)
	ups := h.disp.Updates()[from:]
	h.want(len(ups) >= 1 && ups[len(ups)-1].Mode == hal.RefreshFull, "the power-off picture needs a full refresh: %v", h.modes(from))
	h.shot("poweroff")
	all := image.Rect(0, 0, 1264, 1680)
	h.want(h.darkPixels(mark) == mark.Dx()*mark.Dy() && h.darkPixels(all) == mark.Dx()*mark.Dy(),
		"the panel must show the picture and nothing else: %d dark pixels in the mark, %d in all", h.darkPixels(mark), h.darkPixels(all))
	card, _ := h.lib.Card(id)
	h.want(card.State.Page == 2, "position must be saved before powering off: %+v", card.State)

	// going down: touches and keys change nothing, the power key does not start a sleep
	n, suspends := len(h.disp.Updates()), h.sim.State().Suspends
	h.tapXY(632, 1500)
	h.key(hal.KeyNext)
	h.key(hal.KeyPower)
	s = h.state()
	h.want(s.PoweringOff && !s.Asleep && len(h.disp.Updates()) == n && h.sim.State().Suspends == suspends, "input while powering off must be ignored: %+v", s)

	// a device that is still running after a while gets its screen back
	h.app.powerOffWait = 20 * time.Millisecond
	h.app.endPowerOff(h.app.powerOffSeq)
	h.settle()

	// a shutdown started elsewhere: the system asks for the picture
	h.app.ShowPowerOffPicture()
	h.want(h.state().PoweringOff && h.darkPixels(all) == mark.Dx()*mark.Dy() && h.sim.State().Shutdowns == 1,
		"picture for a shutdown from outside: %+v", h.state())
	h.waitOverlay("action-failed")
	h.tap("action-failed:ok")
	h.tap("system:shutdown")
	h.tap("shutdown:ok")
	h.waitOverlay("action-failed")
	h.tap("action-failed:ok")
	s = h.state()
	h.want(!s.PoweringOff && s.View == "settings" && h.sim.State().Shutdowns == 2, "after a power-off that did not happen: %+v", s)
}

// TestPowerOffPictureMissing: without a usable picture the power-off screen
// is a plain one, and the device still powers off.
func TestPowerOffPictureMissing(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "poweroff.png")
	if err := os.WriteFile(bad, []byte("not a picture"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, hopts{env: func(e *Env) { e.PowerOffImage = bad }})
	h.allowErr = true
	h.tap("tab:settings")
	h.tap("system:shutdown")
	h.tap("shutdown:ok")
	s := h.state()
	h.want(s.PoweringOff && h.sim.State().Shutdowns == 1, "shutdown with a broken picture: %+v", s)
	n := h.darkPixels(image.Rect(0, 0, 1264, 1680))
	h.want(n > 200 && h.darkPixels(image.Rect(0, 0, 1264, 600)) == 0, "plain power-off screen expected: %d dark pixels", n)
	h.app.endPowerOff(h.app.powerOffSeq)
	h.settle()
}

// typePasscode taps the digits on a passcode keypad.
func (h *harness) typePasscode(prefix, digits string) {
	h.t.Helper()
	for _, d := range digits {
		h.tap(prefix + ":" + string(d))
	}
}

// TestScreenLock: with a passcode set, nothing of the library can be seen or
// used after the start and after a wake-up until the passcode was entered.
func TestScreenLock(t *testing.T) {
	file := filepath.Join(t.TempDir(), "system", "lock.json")
	if err := lock.Set(file, "4821"); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, hopts{env: func(e *Env) { e.LockFile = file }})
	s := h.state()
	h.want(s.Locked && h.has("lock:1") && h.has("lock:ok") && !h.has("tab:settings") && !h.has("tab:library"), "locked after the start: %+v %v", s, keys(h.app.Hits()))
	h.shot("lock")
	for id := range h.app.Hits() {
		h.want(strings.HasPrefix(id, "lock:"), "touch region %q on the lock screen", id)
	}
	// page keys, swipes and long presses do nothing
	h.key(hal.KeyNext)
	h.swipe(true)
	h.longPress(600, 600)
	h.release(600, 600)
	h.want(h.state().Locked && h.state().View == "library" && !h.app.rd.open, "input on the lock screen: %+v", h.state())

	// a wrong passcode, a corrected entry, then the right one
	h.typePasscode("lock", "1111")
	h.want(h.state().Locked && h.app.lockMsg == "密码不正确" && h.app.lockEntry == "", "wrong passcode: %q", h.app.lockMsg)
	h.typePasscode("lock", "489")
	h.tap("lock:del")
	h.tap("lock:del")
	h.typePasscode("lock", "821")
	s = h.state()
	h.want(!s.Locked && s.View == "library" && h.has("tab:settings"), "unlocked: %+v", s)
	h.want(lock.LoadAttempts(file).Fails == 0, "a right passcode forgets the wrong ones")

	// asleep and awake again: locked again; the power key still works on the lock screen
	h.key(hal.KeyPower)
	h.want(h.state().Asleep, "sleep")
	h.wakeUp()
	s = h.state()
	h.want(!s.Asleep && s.Locked && !h.has("tab:settings"), "locked after the wake-up: %+v", s)
	time.Sleep(1600 * time.Millisecond) // the wake-up key press is not a sleep request
	h.key(hal.KeyPower)
	h.want(h.state().Asleep, "the power key must work on the lock screen")
	h.wakeUp()

	// five wrong passcodes: entries are refused for a while, also the right one
	for i := 0; i < 5; i++ {
		h.typePasscode("lock", "0000")
	}
	h.want(strings.Contains(h.app.lockMsg, "秒后再试"), "after five wrong passcodes: %q", h.app.lockMsg)
	h.typePasscode("lock", "4821")
	h.want(h.state().Locked && lock.LoadAttempts(file).Fails == 5, "the right passcode during the wait: %+v, %d fails", h.state(), lock.LoadAttempts(file).Fails)
	lock.Succeeded(file) // the wait is over
	h.typePasscode("lock", "4821")
	h.want(!h.state().Locked, "unlock after the wait")

	// settings: change the passcode (current, new, new again)
	h.tap("tab:settings")
	h.want(h.has("lock:change") && h.has("lock:off"), "lock controls in the settings: %v", keys(h.app.Hits()))
	h.shot("settings-lock")
	h.tap("lock:change")
	h.typePasscode("passcode", "0000")
	h.want(h.state().Overlay == "passcode" && lock.LoadAttempts(file).Fails == 1, "a wrong current passcode must not get through")
	h.typePasscode("passcode", "4821")
	h.shot("passcode-new")
	h.typePasscode("passcode", "73")
	h.tap("passcode:ok")
	h.want(h.state().Overlay == "passcode", "a passcode of two digits must be refused")
	h.typePasscode("passcode", "9055")
	h.tap("passcode:ok")
	h.typePasscode("passcode", "739054")
	h.want(h.state().Overlay == "passcode", "a different second entry starts over: %+v", h.state())
	h.typePasscode("passcode", "739055")
	h.tap("passcode:ok")
	h.typePasscode("passcode", "739055")
	h.want(h.state().Overlay == "", "the dialog closes after the second entry: %+v", h.state())
	cfg, err := lock.Load(file)
	h.want(err == nil && cfg != nil && cfg.Digits == 6 && cfg.Check("739055") && !cfg.Check("4821"), "new passcode stored: %+v %v", cfg, err)

	// cancel leaves everything as it is
	h.tap("lock:off")
	h.tap("passcode:cancel")
	h.want(h.state().Overlay == "" && h.app.passcodeSet(), "cancel")
	// switch the lock off
	h.tap("lock:off")
	h.typePasscode("passcode", "739055")
	h.want(!h.app.passcodeSet() && h.has("lock:change") && !h.has("lock:off"), "lock switched off: %v", keys(h.app.Hits()))
	h.key(hal.KeyPower)
	h.wakeUp()
	h.want(!h.state().Locked && !h.state().Asleep, "no lock after the wake-up once it is off: %+v", h.state())

	// set one again from the settings: it takes effect at the next wake-up
	h.tap("lock:change")
	h.typePasscode("passcode", "2580")
	h.tap("passcode:ok")
	h.typePasscode("passcode", "2580")
	h.want(h.app.passcodeSet() && !h.state().Locked, "passcode set from the settings: %+v", h.state())
}

// TestScreenLockDamagedFile: a passcode file that cannot be read is reported
// and does not lock the owner out.
func TestScreenLockDamagedFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "lock.json")
	if err := os.WriteFile(file, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, hopts{env: func(e *Env) { e.LockFile = file }})
	h.allowErr = true
	h.want(!h.state().Locked && len(h.log.errors) == 1, "damaged passcode file: %+v, errors %v", h.state(), h.log.errors)
}

// The interface is started again while the device stays on (the boot gate
// does that twenty seconds after a boot, an update does it): the passcode
// that was typed before is not asked for again. After a sleep, another boot
// or a restart of a locked screen it is.
func TestRestartKeepsAnUnlockedScreen(t *testing.T) {
	tmp := t.TempDir()
	file, mark := filepath.Join(tmp, "system", "lock.json"), filepath.Join(tmp, "unlocked")
	if err := lock.Set(file, "4821"); err != nil {
		t.Fatal(err)
	}
	boot := "boot-1"
	env := func(e *Env) { e.LockFile, e.UnlockedMark, e.BootID = file, mark, boot }

	h := newHarness(t, hopts{env: env})
	h.want(h.state().Locked, "locked after a boot")
	h.stop()
	h = newHarness(t, hopts{dir: h.dir, env: env})
	h.want(h.state().Locked, "a restart of a locked screen is locked")
	h.typePasscode("lock", "4821")
	h.want(!h.state().Locked, "unlocked")
	h.stop()

	h = newHarness(t, hopts{dir: h.dir, env: env})
	h.want(!h.state().Locked && h.has("tab:settings"), "the restart asks for the passcode again: %+v", h.state())
	h.key(hal.KeyPower)
	h.want(h.state().Asleep, "sleep")
	h.stop()

	h = newHarness(t, hopts{dir: h.dir, env: env})
	h.want(h.state().Locked, "a restart of a sleeping device has to come back locked")
	h.typePasscode("lock", "4821")
	h.want(!h.state().Locked, "unlocked again")
	h.stop()

	boot = "boot-2" // the mark of another boot counts for nothing
	h = newHarness(t, hopts{dir: h.dir, env: env})
	h.want(h.state().Locked, "locked after another boot")
	h.stop()
}
