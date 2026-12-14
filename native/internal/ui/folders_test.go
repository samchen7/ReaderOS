package ui

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"readeros/internal/core"
	"readeros/internal/hal"
	"readeros/internal/library"
	"readeros/internal/lock"
)

func (h *harness) card(id string) library.Card {
	h.t.Helper()
	c, err := h.lib.Card(id)
	if err != nil {
		h.t.Fatalf("no record for %s: %v", id, err)
	}
	return c
}

// ---- deleting a book from its detail page ---------------------------------------------------

func TestDeleteBookFromItsPage(t *testing.T) {
	h := newHarness(t, hopts{})
	id := h.bookID("纸上的光")
	file := filepath.Join(h.dir, "Books", "纸上的光 - 林默.pdf")
	orig, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.lib.CreateAnnotation(id, library.NewAnnotation{Kind: "note", Page: 2, Note: "keep me"}); err != nil {
		t.Fatal(err)
	}

	h.tap("book:" + id)
	h.tap("detail:delete")
	h.want(h.state().Overlay == "book-delete", "deleting must ask first: %+v", h.state())
	h.shot("delete-dialog")
	h.tap("book-delete:cancel")
	_, err = os.Stat(file)
	h.want(err == nil && h.state().View == "detail" && !h.card(id).Missing, "a cancelled delete removed something")

	h.tap("detail:delete")
	h.tap("book-delete:ok")
	s := h.state()
	h.want(s.View == "library" && strings.Contains(s.Toast, "已删除"), "after the delete: %+v", s)
	_, err = os.Stat(file)
	h.want(os.IsNotExist(err), "the file is still on the device: %v", err)
	h.want(!h.has("book:"+id) && len(h.lib.List()) == 4, "the deleted book is still listed")
	for _, name := range []string{"The Lighthouse Ledger - Mara Quill.pdf", "旧年历（影印版）.pdf", "Scores/Sonatina in G - Piano Score.pdf"} {
		_, err := os.Stat(filepath.Join(h.dir, "Books", filepath.FromSlash(name)))
		h.want(err == nil, "the delete touched another file: %s", name)
	}
	h.tap("library:rescan")
	h.want(!h.has("book:"+id), "a rescan brought the deleted book back")

	// Notes are kept: the same file put back gets them again.
	if err := os.WriteFile(file, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	h.tap("library:rescan")
	h.want(h.has("book:"+id), "the book did not come back with its file")
	notes := h.annotations(id)
	h.want(len(notes) == 1 && notes[0].Note == "keep me", "notes after putting the file back: %+v", notes)
}

// With a passcode lock, deleting a book asks for the passcode.
func TestDeletingABookNeedsThePasscode(t *testing.T) {
	file := filepath.Join(t.TempDir(), "lock.json")
	h := newHarness(t, hopts{env: func(e *Env) { e.LockFile = file }})
	if err := lock.Set(file, "4821"); err != nil {
		t.Fatal(err)
	}
	id := h.bookID("纸上的光")
	pdf := filepath.Join(h.dir, "Books", "纸上的光 - 林默.pdf")
	h.tap("book:" + id)
	h.tap("detail:delete")
	h.tap("book-delete:ok")
	h.want(h.state().Overlay == "passcode", "the passcode must be asked for: %+v", h.state())
	h.shot("delete-passcode")
	h.typePasscode("passcode", "0000")
	_, err := os.Stat(pdf)
	h.want(err == nil && h.state().Overlay == "passcode" && lock.LoadAttempts(file).Fails == 1, "a wrong passcode must not delete: %+v", h.state())
	h.tap("passcode:cancel")
	_, err = os.Stat(pdf)
	h.want(err == nil && h.state().View == "detail" && h.state().Overlay == "", "cancelled at the passcode: %+v", h.state())

	h.tap("detail:delete")
	h.tap("book-delete:ok")
	h.typePasscode("passcode", "4821")
	_, err = os.Stat(pdf)
	h.want(os.IsNotExist(err) && h.state().View == "library" && strings.Contains(h.state().Toast, "已删除"), "deleted with the passcode: %+v (%v)", h.state(), err)
	h.want(lock.LoadAttempts(file).Fails == 0, "the right passcode clears the count of wrong ones")
}

// ---- the gallery and the covers made from it ------------------------------------------------

func TestGalleryAndCovers(t *testing.T) {
	h := newHarness(t, hopts{extras: true})
	gal := filepath.Join(h.dir, "Books", "Gallery")
	byFile, byTitle, none := h.bookID("纸上的光"), h.bookID("Lighthouse"), h.bookID("旧年历")
	// a picture named like a book is its cover by itself
	h.want(h.card(byFile).Cover.Kind == "file", "a picture named like the file must become the cover: %+v", h.card(byFile).Cover)
	h.want(h.card(byTitle).Cover.Kind == "file", "a picture named like the title must become the cover: %+v", h.card(byTitle).Cover)
	h.want(h.card(none).Cover.Kind == "default", "a book without a picture keeps its drawn cover: %+v", h.card(none).Cover)
	img := h.lib.CoverImage(byFile)
	h.want(img != nil && img.Rect.Dx() == library.CoverW && img.Rect.Dy() == library.CoverH, "stored cover picture: %v", img)
	for _, c := range h.lib.List() {
		h.want(!strings.HasPrefix(c.File, "Gallery/"), "a picture of the gallery is listed as a book: %s", c.File)
	}

	// the gallery page of the settings shows the pictures; one more comes from a computer
	other, _ := os.ReadFile(filepath.Join(repoRoot(t), "fixtures", "covers", "The Lighthouse Ledger.jpg"))
	if err := os.WriteFile(filepath.Join(gal, "sea.jpg"), other, 0o644); err != nil {
		t.Fatal(err)
	}
	h.lib.Scan("test")
	h.tap("tab:settings")
	h.tap("settings:gallery")
	for _, name := range []string{"纸上的光 - 林默.png", "The Lighthouse Ledger.jpg", "sea.jpg"} {
		h.want(h.has("gallery:"+name), "picture %s is not in the gallery: %v", name, keys(h.app.Hits()))
	}
	h.shot("gallery")
	area := h.app.contentRect()
	for id, r := range h.app.Hits() {
		h.want(strings.HasPrefix(id, "tab:") || (r[1] >= area.Min.Y && r[3] <= area.Max.Y && r[0] >= 0 && r[2] <= 1264), "gallery: %s is outside the content area: %v", id, r)
	}

	// a cover is chosen from the gallery on the page of the book
	h.tap("tab:library")
	h.tap("book:" + none)
	h.tap("detail:cover")
	h.tap("cover:gallery")
	h.want(h.app.det.picking && h.has("picker:sea.jpg") && !h.has("detail:read"), "the gallery to choose from: %v", keys(h.app.Hits()))
	h.shot("cover-picker")
	h.key(hal.KeyHome) // back: the page of the book, not the library
	h.want(h.state().View == "detail" && !h.app.det.picking && h.has("detail:read"), "back from choosing: %+v", h.state())
	h.tap("detail:cover")
	h.tap("cover:gallery")
	h.tap("picker:sea.jpg")
	h.settle()
	h.want(h.card(none).Cover.Kind == "file" && h.lib.CoverImage(none) != nil && h.state().View == "detail" && !h.app.det.picking, "cover from the gallery: %+v", h.card(none).Cover)
	h.shot("cover-chosen")

	// removing the picture from the gallery: the file goes, the cover stays
	h.key(hal.KeyHome)
	h.tap("tab:settings")
	h.want(h.app.set.group == setGallery, "the settings page is remembered")
	h.tap("gallery:sea.jpg")
	h.want(h.state().Overlay == "viewer" && h.app.viewer != nil && h.app.viewer.img != nil, "a tap on a picture shows it: %+v", h.state())
	h.tap("viewer:delete")
	h.want(h.state().Overlay == "picture", "deleting a picture asks first: %+v", h.state())
	h.shot("gallery-delete")
	h.tap("picture:cancel")
	_, err := os.Stat(filepath.Join(gal, "sea.jpg"))
	h.want(err == nil && h.state().Overlay == "viewer", "cancel removed the picture: %v %+v", err, h.state())
	// remove deletes the picture on the screen and goes back to the gallery
	remove := func() {
		h.t.Helper()
		h.tap("viewer:delete")
		h.tap("picture:delete")
		h.settle()
		if h.state().Overlay == "viewer" { // the next picture is shown
			h.tap("viewer:back")
		}
	}
	remove()
	_, err = os.Stat(filepath.Join(gal, "sea.jpg"))
	h.want(os.IsNotExist(err) && !h.has("gallery:sea.jpg") && h.has("gallery:The Lighthouse Ledger.jpg"), "picture removed: %v %v", err, keys(h.app.Hits()))
	h.tap("gallery:纸上的光 - 林默.png") // the one a book got by its name, too
	remove()
	h.lib.Scan("test")
	for _, id := range []string{none, byFile} {
		c := h.card(id)
		h.want(c.Cover.Kind == "file" && h.lib.CoverImage(id) != nil, "the cover must outlive its picture: %+v", c.Cover)
	}
	ents, _ := os.ReadDir(filepath.Join(h.dir, "Books"))
	h.want(len(ents) >= 6, "removing pictures touched other files: %d entries", len(ents))

	// another cover: the copy of the picture goes
	copyOf := filepath.Join(h.dir, "data", "books", none, "cover.png")
	_, err = os.Stat(copyOf)
	h.want(err == nil, "the book has no copy of its cover picture: %v", err)
	h.tap("tab:library")
	h.tap("book:" + none)
	h.tap("detail:cover")
	h.tap("cover:style-1")
	_, err = os.Stat(copyOf)
	h.want(h.card(none).Cover.Kind == "default" && h.lib.CoverImage(none) == nil && os.IsNotExist(err), "after choosing a style: %+v %v", h.card(none).Cover, err)
	h.key(hal.KeyHome)

	// a new picture for a book that chose something else on the device is
	// applied once, and a broken one is reported once and shown as such
	h.allowErr = true
	_ = os.WriteFile(filepath.Join(gal, "旧年历（影印版）.png"), []byte("not a picture"), 0o644)
	h.lib.Scan("test")
	h.want(h.card(none).Cover.Kind == "default" && len(h.log.errors) == 1, "broken picture: %+v %v", h.card(none).Cover, h.log.errors)
	h.lib.Scan("test")
	h.want(len(h.log.errors) == 1, "a broken picture is tried again with every scan: %v", h.log.errors)
	h.tap("tab:settings")
	h.want(h.has("gallery:旧年历（影印版）.png"), "a broken picture can still be removed in the gallery")
	h.tap("gallery:旧年历（影印版）.png")
	h.want(h.state().Overlay == "viewer" && h.app.viewer != nil && h.app.viewer.img == nil, "a broken picture opens as one that cannot be read: %+v", h.state())
	remove()
	h.want(!h.has("gallery:旧年历（影印版）.png"), "the broken picture is removed: %v", keys(h.app.Hits()))
	_ = os.WriteFile(filepath.Join(gal, "旧年历（影印版）.jpg"), other, 0o644)
	h.lib.Scan("test")
	h.settle()
	h.want(h.card(none).Cover.Kind == "file", "a picture put there for the book later: %+v", h.card(none).Cover)

	// after a restart everything is as it was, the cover without its picture too
	h.stop()
	h2 := newHarness(t, hopts{dir: h.dir})
	h2.want(h2.card(byFile).Cover.Kind == "file" && h2.lib.CoverImage(byFile) != nil, "cover after the restart: %+v", h2.card(byFile).Cover)
	h2.want(len(h2.lib.Gallery()) == 2, "gallery after the restart: %+v", h2.lib.Gallery())
}

func TestGalleryPages(t *testing.T) {
	h := newHarness(t, hopts{extras: true})
	gal := filepath.Join(h.dir, "Books", "Gallery")
	pic, _ := os.ReadFile(filepath.Join(repoRoot(t), "fixtures", "covers", "The Lighthouse Ledger.jpg"))
	for i := 0; i < 11; i++ {
		// different files: each ends in its own byte after the picture data
		if err := os.WriteFile(filepath.Join(gal, fmt.Sprintf("pic-%02d.jpg", i)), append(append([]byte{}, pic...), byte(i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h.lib.Scan("test")
	h.want(len(h.lib.Gallery()) == 13, "gallery: %d", len(h.lib.Gallery()))
	h.tap("tab:settings")
	h.tap("settings:gallery")
	g := &h.app.set.gallery
	h.want(g.per == 8 && g.pages() == 2 && h.has("gallery:next") && !h.has("gallery:prev"), "first page: %+v %v", *g, keys(h.app.Hits()))
	h.shot("gallery-page-1")
	h.tap("gallery:next")
	h.want(g.page == 1 && h.has("gallery:prev") && !h.has("gallery:next"), "second page: %+v", *g)
	h.key(hal.KeyPrev)
	h.want(g.page == 0, "the page keys turn the pages of the gallery: %+v", *g)
	h.tap("display:rotate")
	h.tap("settings:gallery")
	area := h.app.contentRect()
	n := 0
	for id, r := range h.app.Hits() {
		if strings.HasPrefix(id, "gallery:") {
			n++
			h.want(r[1] >= area.Min.Y && r[3] <= area.Max.Y && r[0] >= 0 && r[2] <= 1680, "landscape: %s is outside the content area: %v", id, r)
		}
	}
	h.want(n >= 4, "landscape shows %d controls of the gallery", n)
	h.shot("gallery-landscape")
	h.tap("display:rotate")
}

// ---- copybooks ------------------------------------------------------------------------------

func TestCopybook(t *testing.T) {
	h := newHarness(t, hopts{extras: true})
	tall, wide := h.bookID("兰亭序"), h.bookID("Pangram")
	h.want(h.card(tall).Type == "copybook" && h.card(wide).Type == "copybook", "pictures in Copybooks must be copybooks")
	h.want(h.card(tall).Cover.Kind == "page" && h.lib.CoverImage(tall) != nil, "a copybook shows its first page as its cover: %+v", h.card(tall).Cover)
	h.want(!h.has("book:"+tall), "copybooks are not listed with the books")
	h.tap("category:copybook")
	h.want(h.has("book:"+tall) && h.has("book:"+wide) && h.state().LibraryCount == 2, "copybook category: %+v", h.state())
	h.shot("copybook-library")

	h.tap("book:" + tall)
	h.want(!h.has("detail:notes") && h.has("detail:delete") && h.has("detail:cover"), "detail page of a copybook")
	h.shot("copybook-detail")
	h.tap("detail:read")
	s := h.state()
	h.want(s.View == "reader" && !s.Loading && s.Zoom == 100 && s.Page == 1 && s.Toolbar, "first opening shows the page and the buttons: %+v", s)
	h.want(h.app.cb.open && !h.app.rd.open, "a copybook is shown by the copybook view")
	h.shot("copybook-buttons")
	for _, id := range []string{"copy:zoom-in", "copy:rotate", "copy:back", "copy:toggle"} {
		h.want(h.has(id), "control %s missing", id)
	}
	// the whole page is visible: nothing to move to, nothing to make smaller; one page: nowhere to go
	for _, id := range []string{"copy:zoom-out", "copy:left", "copy:right", "copy:up", "copy:down", "copy:fit", "copy:goto"} {
		h.want(!h.has(id), "control %s must be off at 100%%", id)
	}

	// Enlarging: the screen is a window onto the page, never more than a
	// screen is rendered. A picture is enlarged by 5% a step.
	from := len(h.disp.Updates())
	for i := 0; i < 4; i++ {
		h.tap("copy:zoom-in")
	}
	f := h.app.cb.frame
	h.want(h.state().Zoom == 120 && f.img.Rect.Dx() == 1264 && f.img.Rect.Dy() == 1680 && f.g.sw > 1264 && f.g.sh > 1680, "at 120%%: %+v, picture %v", f.g, f.img.Rect)
	h.want(h.has("copy:start-left") && h.has("copy:end-right") && h.has("copy:end-top") && h.has("copy:end-bottom") && !h.has("copy:order"), "a picture has buttons to its edges; a sheet has no reading order: %v", keys(h.app.Hits()))
	for _, m := range h.modes(from) {
		h.want(m == hal.RefreshFull, "a new enlargement redraws the page cleanly, got %v", h.modes(from))
	}
	// each button lies at the edge it moves towards
	hits := h.app.Hits()
	h.want(hits["copy:up"][1] < 60 && hits["copy:down"][3] > 1680-60 && hits["copy:left"][0] < 60 && hits["copy:right"][2] > 1264-60, "arrows at the four edges: %v", hits)
	h.want(hits["copy:zoom-out"][0] < 60 && hits["copy:zoom-out"][3] > 1680-60 && hits["copy:zoom-in"][2] > 1264-60 && hits["copy:zoom-in"][3] > 1680-60, "smaller and larger in the bottom corners: %v", hits)
	h.want(hits["copy:toggle"][2] > 1264-60 && hits["copy:toggle"][1] < 60 && hits["copy:back"][0] < 60 && hits["copy:back"][1] < 60, "hide top right, back top left: %v", hits)
	for id, r := range hits {
		for id2, r2 := range hits {
			if id < id2 {
				h.want(r[2] <= r2[0] || r2[2] <= r[0] || r[3] <= r2[1] || r2[3] <= r[1], "buttons %s and %s overlap: %v %v", id, id2, r, r2)
			}
		}
	}
	for i := 0; i < 12 && h.has("copy:zoom-in"); i++ {
		h.tap("copy:zoom-in")
	}
	f = h.app.cb.frame
	h.want(h.state().Zoom == 160 && !h.has("copy:zoom-in") && len(f.img.Pix) == 1264*1680, "largest enlargement of a picture: %+v, %d bytes", h.state(), len(f.img.Pix))
	h.tap("copy:fit")
	h.want(h.state().Zoom == 100, "whole page: %+v", h.state())
	for i := 0; i < 4; i++ {
		h.tap("copy:zoom-in")
	}

	// The arrows place the window; they stop at the edges of the page.
	for i := 0; i < 20 && h.has("copy:left"); i++ {
		h.tap("copy:left")
	}
	for i := 0; i < 20 && h.has("copy:up"); i++ {
		h.tap("copy:up")
	}
	g := h.app.cb.frame.g
	h.want(g.src.Min == image.Pt(0, 0) && !h.has("copy:left") && !h.has("copy:up") && h.has("copy:right") && h.has("copy:down"), "top left corner: %+v", g)
	from = len(h.disp.Updates())
	h.tap("copy:right")
	h.tap("copy:down")
	g = h.app.cb.frame.g
	h.want(g.src.Min == image.Pt(1264/8, 1680/8), "one step right and one down: %+v", g)
	h.want(len(h.modes(from)) == 2 && h.modes(from)[0] == hal.RefreshPartial, "moving the window is a page-turn refresh: %v", h.modes(from))
	h.want(h.darkPixels(image.Rect(0, 200, 1264, 1400)) > 20000, "the enlarged page is not on the screen")
	h.shot("copybook-120")
	at := g.src.Min

	// Hidden: nothing but the page, and only the top right corner answers.
	h.tap("copy:toggle")
	h.want(!h.state().Toolbar && len(h.app.Hits()) == 1 && h.has("copy:toggle"), "hidden: %v", keys(h.app.Hits()))
	h.shot("copybook-hidden")
	hidden := h.app.Frame()
	h.want(sameGray(hidden.SubImage(image.Rect(0, 0, 1264, 1680)).(*image.Gray), h.app.cb.frame.img), "with the buttons hidden the screen is the page and nothing else")
	turns := h.app.Metrics.PageTurns
	h.tapXY(632, 800)
	h.tapXY(60, 800)
	h.tapXY(1200, 1600)
	h.swipe(true)
	h.swipe(false)
	h.want(!h.state().Toolbar && h.app.cb.frame.g.src.Min == at && h.app.Metrics.PageTurns == turns, "a hand on the page must do nothing: %+v", h.state())
	h.key(hal.KeyNext) // a picture: the window moves on down the page
	h.want(h.app.cb.frame.g.src.Min.Y > at.Y && h.app.cb.frame.g.src.Min.X == at.X, "page key on a picture moves down: %v from %v", h.app.cb.frame.g.src.Min, at)
	h.key(hal.KeyPrev)
	h.key(hal.KeyPrev)
	h.want(h.app.cb.frame.g.src.Min.Y == 0 && strings.Contains(h.state().Toast, "开头"), "back to the top, then no further: %v %+v", h.app.cb.frame.g.src.Min, h.state())
	at = h.app.cb.frame.g.src.Min
	h.tapXY(1200, 60) // the corner
	h.want(h.state().Toolbar && h.has("copy:back") && h.has("copy:down"), "the corner brings the buttons back: %v", keys(h.app.Hits()))

	// Landscape: the same place on the page, a new window, the buttons at the new edges.
	h.tap("copy:rotate")
	s = h.state()
	f = h.app.cb.frame
	h.want(s.Rotation == landscapeDeg && f.vw == 1680 && f.vh == 1264 && f.img.Rect.Dx() == min(f.g.sw, 1680) && s.Zoom == 120 && s.Toolbar, "landscape: %+v %+v", s, f.g)
	hits = h.app.Hits()
	for id, r := range hits {
		h.want(r[0] >= 0 && r[2] <= 1680 && r[1] >= 0 && r[3] <= 1264, "control %s is off screen in landscape: %v", id, r)
	}
	h.want(hits["copy:down"][3] > 1264-60 && hits["copy:zoom-in"][2] > 1680-60, "buttons at the edges in landscape: %v", hits)
	h.shot("copybook-landscape")
	h.tap("copy:rotate")

	// Leaving and coming back, also after a restart: page, enlargement and
	// place are as they were left, and the buttons stay away.
	at = h.app.cb.frame.g.src.Min
	h.tap("copy:back")
	h.want(h.state().View == "detail", "back from the copybook: %+v", h.state())
	h.stop()
	h2 := newHarness(t, hopts{dir: h.dir})
	h2.want(h2.app.settings.Category == "copybook" && h2.has("book:"+tall), "category after the restart")
	h2.tap("book:" + tall)
	h2.tap("detail:read")
	s = h2.state()
	h2.want(s.Zoom == 120 && !s.Toolbar && h2.app.cb.frame.g.src.Min == at, "view after the restart: %+v at %v, want %v", s, h2.app.cb.frame.g.src.Min, at)
	h2.key(hal.KeyHome) // the key leaves the copybook, buttons or not
	h2.want(h2.state().View == "detail", "home key: %+v", h2.state())
}

// Drawings (素描) are a shelf of their own after the game records; they are
// shown as copybooks are: pictures and PDF books, enlarged in 5% steps.
func TestDrawings(t *testing.T) {
	h := newHarness(t, hopts{noScan: true})
	dir := filepath.Join(h.dir, "Books", "06_素描")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pic, _ := os.ReadFile(filepath.Join(repoRoot(t), "fixtures", "copybooks", "Pangram practice sheet.jpg"))
	pdf, _ := os.ReadFile(filepath.Join(repoRoot(t), "fixtures", "books", "旧年历（影印版）.pdf"))
	if err := os.WriteFile(filepath.Join(dir, "静物.jpg"), pic, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "素描教程.pdf"), pdf, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(h.dir, "Books", "旧年历（影印版）.pdf")) // the same file: it would be the same book
	h.tap("library:rescan")
	h.lib.WaitIndexed()
	h.settle()
	_, err := os.Stat(filepath.Join(h.dir, "Books", "Drawings"))
	h.want(os.IsNotExist(err), "no second folder of drawings next to the user's: %v", err)
	still, book := h.bookID("静物"), h.bookID("素描教程")
	h.want(h.card(still).Type == "drawing" && h.card(book).Type == "drawing" && h.card(book).PageCount > 1, "drawings: %+v %+v", h.card(still).Book, h.card(book).Book)
	hits := h.app.Hits()
	h.want(hits["category:drawing"][0] > hits["category:go"][0], "the shelf of drawings comes after the game records: %v", hits)
	h.tap("category:drawing")
	h.want(h.has("book:"+still) && h.has("book:"+book) && h.state().LibraryCount == 2, "drawing shelf: %+v", h.state())
	h.shot("drawing-library")

	// a PDF of drawings is a book: it is read page by page like one
	h.tap("book:" + book)
	h.want(h.has("detail:notes"), "a book of drawings has notes like any book")
	h.shot("drawing-detail")
	h.tap("detail:read")
	h.want(h.app.nav.View == core.ViewReader && !h.app.cb.open, "a book of drawings opens in the reader: %+v", h.state())
	h.shot("drawing-book")
	page := h.state().Page
	h.key(hal.KeyNext)
	h.want(h.state().Page == page+1, "the page keys turn the pages: %+v", h.state())
	h.app.goBack()
	h.settle()
	h.tap("detail:back")
	h.tap("book:" + still)
	h.tap("detail:read")
	h.want(h.app.cb.open && h.app.cb.picture && h.state().Zoom == 100, "a picture: %+v", h.state())
}

// A picture that is a long scroll fills the screen with its short side and
// is read along its length, right to left unless turned.
func TestCopybookScroll(t *testing.T) {
	h := newHarness(t, hopts{noScan: true})
	img := image.NewGray(image.Rect(0, 0, 3000, 400))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	for x := 40; x < 3000; x += 120 { // columns of "characters"
		for y := 40; y < 360; y++ {
			for d := 0; d < 30; d++ {
				img.Pix[y*3000+x+d] = 0
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.dir, "Books", "Copybooks", "手卷.png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	h.tap("library:rescan")
	h.lib.WaitIndexed()
	h.settle()
	id := h.bookID("手卷")
	h.want(h.card(id).Type == "copybook", "a picture in Copybooks: %+v", h.card(id).Book)
	h.tap("category:copybook")
	h.tap("book:" + id)
	h.tap("detail:read")
	s := h.state()
	f := h.app.cb.frame
	h.want(s.Zoom == 100 && f.g.sh == 1680 && f.g.sw > 12000 && f.g.src.Max.X == f.g.sw, "a scroll fills the height and opens at its right end: %+v %+v", s, f.g)
	h.want(h.has("copy:order") && h.has("copy:start-left") && !h.has("copy:end-right") && !h.has("copy:end-top") && !h.has("copy:fit"), "buttons of a scroll: %v", keys(h.app.Hits()))
	h.shot("copybook-scroll")

	// the page keys read on: right to left, most of a screen at a time
	at := f.g.src.Min.X
	h.key(hal.KeyNext)
	h.want(h.app.cb.frame.g.src.Min.X == at-1264*3/4, "next: one screen to the left: %d from %d", h.app.cb.frame.g.src.Min.X, at)
	h.key(hal.KeyPrev)
	h.want(h.app.cb.frame.g.src.Min.X == at, "back: %d", h.app.cb.frame.g.src.Min.X)
	h.key(hal.KeyPrev)
	h.want(strings.Contains(h.state().Toast, "开头"), "at the beginning: %+v", h.state())

	// straight to the other end
	h.tap("copy:start-left")
	h.want(h.app.cb.frame.g.src.Min.X == 0 && !h.has("copy:start-left") && h.has("copy:end-right"), "left end: %+v", h.app.cb.frame.g)
	h.key(hal.KeyNext)
	h.want(strings.Contains(h.state().Toast, "结尾"), "at the end: %+v", h.state())

	// the other reading order: from the left end the page keys go right
	h.tap("copy:order")
	h.key(hal.KeyNext)
	h.want(h.app.cb.frame.g.src.Min.X == 1264*3/4, "left to right: %+v", h.app.cb.frame.g)

	// 5% steps, up to 160%
	h.tap("copy:zoom-in")
	h.want(h.state().Zoom == 105 && h.has("copy:fit") && h.has("copy:end-top"), "105%%: %+v", h.state())
	for i := 0; i < 20 && h.has("copy:zoom-in"); i++ {
		h.tap("copy:zoom-in")
	}
	h.want(h.state().Zoom == 160, "largest: %+v", h.state())
	h.tap("copy:fit")

	// landscape: the height of the screen again
	h.tap("copy:rotate")
	f = h.app.cb.frame
	h.want(f.vh == 1264 && f.g.sh == 1264, "landscape fills the height: %+v", f.g)
	hits := h.app.Hits()
	for id, r := range hits {
		h.want(r[0] >= 0 && r[2] <= 1680 && r[1] >= 0 && r[3] <= 1264, "control %s is off screen in landscape: %v", id, r)
		for id2, r2 := range hits {
			if id < id2 {
				h.want(r[2] <= r2[0] || r2[2] <= r[0] || r[3] <= r2[1] || r2[3] <= r[1], "buttons %s and %s overlap: %v %v", id, id2, r, r2)
			}
		}
	}
	h.shot("copybook-scroll-landscape")
	h.tap("copy:rotate")

	// the order is kept
	h.tap("copy:back")
	h.tap("detail:read")
	h.want(h.app.cb.order == core.OrderLTR, "the reading order is kept")
}

func sameGray(a, b *image.Gray) bool {
	if a.Rect.Size() != b.Rect.Size() {
		return false
	}
	for y := 0; y < a.Rect.Dy(); y++ {
		for x := 0; x < a.Rect.Dx(); x++ {
			if a.GrayAt(a.Rect.Min.X+x, a.Rect.Min.Y+y) != b.GrayAt(b.Rect.Min.X+x, b.Rect.Min.Y+y) {
				return false
			}
		}
	}
	return true
}

func TestCopybookPDFAndPages(t *testing.T) {
	h := newHarness(t, hopts{noScan: true})
	// A PDF dragged into Copybooks is a copybook too, with all its pages.
	pdf, _ := os.ReadFile(filepath.Join(repoRoot(t), "fixtures", "books", "旧年历（影印版）.pdf"))
	if err := os.WriteFile(filepath.Join(h.dir, "Books", "Copybooks", "临帖.pdf"), pdf, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(h.dir, "Books", "旧年历（影印版）.pdf"))
	h.tap("library:rescan")
	h.lib.WaitIndexed()
	h.settle()
	id := h.bookID("临帖")
	c := h.card(id)
	h.want(c.Type == "copybook" && c.PageCount > 1, "PDF copybook: %+v", c.Book)
	h.tap("category:copybook")
	h.tap("book:" + id)
	h.tap("detail:read")
	h.want(h.state().Page == 1 && h.state().Zoom == 100 && h.has("copy:goto"), "opened: %+v", h.state())
	// the page keys turn the pages; the window stays where it is on the page
	for i := 0; i < 4; i++ {
		h.tap("copy:zoom-in")
	}
	h.tap("copy:right")
	h.tap("copy:down")
	at := h.app.cb.frame.g.src.Min
	h.key(hal.KeyNext)
	h.want(h.state().Page == 2 && h.app.cb.frame.g.src.Min == at && h.state().Toolbar, "next page, same window: %+v at %v", h.state(), h.app.cb.frame.g.src.Min)
	h.jumpTo("copy:goto", "goto-page", "1")
	h.want(h.state().Page == 1 && h.app.cb.frame.g.src.Min == at, "go to page 1: %+v", h.state())
	h.jumpTo("copy:goto", "goto-page", "999")
	h.want(h.state().Page == 1 && h.state().Overlay == "jump", "page out of range: %+v", h.state())
	h.tap("jump:cancel")
	h.tap("copy:toggle")
	h.key(hal.KeyPrev)
	h.want(strings.Contains(h.state().Toast, "第一页"), "before the first page: %+v", h.state())
	// sleeping and waking keeps the copybook open
	h.key(hal.KeyNext)
	h.key(hal.KeyPower)
	h.want(h.state().Asleep, "asleep")
	h.resume()
	h.waitAwake()
	s := h.state()
	h.want(!s.Asleep && s.View == "reader" && s.Page == 2 && !s.Toolbar, "after waking: %+v", s)
	h.key(hal.KeyHome)
	h.want(h.state().View == "detail" && h.card(id).State.Page == 2, "page stored: %+v %+v", h.state(), h.card(id).State)
	h.tap("detail:restart")
	h.want(h.state().Page == 1 && h.state().Zoom == 120, "from the first page: %+v", h.state())
	h.key(hal.KeyHome)
}

// ---- the pages of the settings --------------------------------------------------------------

func TestSettingsPages(t *testing.T) {
	h := newHarness(t, hopts{env: func(e *Env) { e.LockFile = filepath.Join(t.TempDir(), "lock.json") }})
	h.tap("tab:settings")
	pages := map[string][]string{
		setDisplay: {"brightness:down", "brightness:up", "brightness:set:24", "display:rotate", "display:language", "display:clean"},
		setNetwork: {"wifi:toggle", "wifi:scan", "usb:network", "usb:storage"},
		setDevice:  {"power:sleep", "system:shutdown", "lock:change"},
		setGallery: {},
	}
	check := func(where string) {
		for group, ids := range pages {
			h.tap("settings:" + group)
			h.want(h.app.set.group == group, "page %s not opened", group)
			h.shot("settings-" + group + "-" + where)
			hits := h.app.Hits()
			for _, id := range ids {
				_, ok := hits[id]
				h.want(ok, "%s: control %s is not on the %s page", where, id, group)
			}
			for other, ids := range pages { // one page at a time
				if other == group {
					continue
				}
				for _, id := range ids {
					_, ok := hits[id]
					h.want(!ok, "%s: control %s of the %s page shows on the %s page", where, id, other, group)
				}
			}
			// nothing on the device leads to the recovery tools or exports files
			for _, gone := range []string{"system:recovery", "notes:export"} {
				_, ok := hits[gone]
				h.want(!ok, "%s: %s must not be offered", where, gone)
			}
			area := h.app.contentRect()
			for id, r := range hits {
				if strings.HasPrefix(id, "tab:") {
					continue
				}
				h.want(r[1] >= area.Min.Y && r[3] <= area.Max.Y && r[0] >= 0 && r[2] <= h.state().Width, "%s: control %s is outside the content area: %v", where, id, r)
			}
		}
	}
	check("portrait")
	// with the list of networks open, everything still fits
	h.tap("settings:" + setNetwork)
	h.tap("wifi:scan")
	area := h.app.contentRect()
	for id, r := range h.app.Hits() {
		h.want(strings.HasPrefix(id, "tab:") || r[3] <= area.Max.Y, "network list: %s is under the tab bar: %v", id, r)
	}
	h.tap("settings:" + setDisplay)
	h.tap("display:rotate")
	check("landscape")
	h.tap("settings:" + setNetwork)
	h.tap("wifi:scan")
	area = h.app.contentRect()
	for id, r := range h.app.Hits() {
		h.want(strings.HasPrefix(id, "tab:") || r[3] <= area.Max.Y, "network list in landscape: %s is under the tab bar: %v", id, r)
	}
	// the page that was open is shown again when coming back from another tab
	h.tap("tab:library")
	h.tap("tab:settings")
	h.want(h.app.set.group == setNetwork, "the settings page is not remembered: %s", h.app.set.group)
	h.tap("settings:" + setDisplay)
	h.tap("display:rotate")
}

// writeOrdered puts a w x h picture with a stored reading order into
// Copybooks.
func writeOrdered(h *harness, name string, w, ht int, order string) {
	h.t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, ht))
	for i := range img.Pix {
		img.Pix[i] = byte(i % 251)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		h.t.Fatal(err)
	}
	b, ok := core.WithPictureOrder(buf.Bytes(), order)
	if !ok {
		h.t.Fatal("order not stored")
	}
	if err := os.WriteFile(filepath.Join(h.dir, "Books", "Copybooks", name), b, 0o644); err != nil {
		h.t.Fatal(err)
	}
}

// A picture that carries its reading order (chosen on the Mac) fills the
// screen across that order, opens where it starts, and the page keys move
// along it until the end.
func TestCopybookStoredOrder(t *testing.T) {
	h := newHarness(t, hopts{noScan: true})
	writeOrdered(h, "倒读.png", 600, 900, core.OrderBTT) // not long, but ordered
	writeOrdered(h, "横读.png", 900, 600, core.OrderLTR)
	h.tap("library:rescan")
	h.lib.WaitIndexed()
	h.settle()
	h.tap("category:copybook")

	// bottom to top: the width fills the screen, it opens at the bottom
	up := h.bookID("倒读")
	h.tap("book:" + up)
	h.tap("detail:read")
	f := h.app.cb.frame
	h.want(f.g.sw == 1264 && f.g.sh == 1896 && f.g.src.Max.Y == f.g.sh, "opens at the bottom, width filled: %+v", f.g)
	h.want(!h.has("copy:order") && !h.has("copy:fit"), "the order is shown, not a button: %v", keys(h.app.Hits()))
	h.shot("copybook-order-btt")
	h.key(hal.KeyPrev)
	h.want(strings.Contains(h.state().Toast, "开头"), "the bottom is the beginning: %+v", h.state())
	h.key(hal.KeyNext)
	h.want(h.app.cb.frame.g.src.Min.Y == 0, "next goes up (to the top, the rest is less than a step): %+v", h.app.cb.frame.g)
	h.key(hal.KeyNext)
	h.want(strings.Contains(h.state().Toast, "结尾"), "the top is the end: %+v", h.state())
	h.tap("copy:back")
	h.tap("detail:back")

	// left to right: the height fills the screen, it opens at the left
	side := h.bookID("横读")
	h.tap("book:" + side)
	h.tap("detail:read")
	f = h.app.cb.frame
	h.want(f.g.sh == 1680 && f.g.sw == 2520 && f.g.src.Min.X == 0, "opens at the left, height filled: %+v", f.g)
	h.key(hal.KeyNext)
	h.want(h.app.cb.frame.g.src.Min.X == 1264*3/4, "next goes right: %+v", h.app.cb.frame.g)
	h.tap("copy:back")

	// the order changed on the Mac: the picture opens at its new start
	writeOrdered(h, "横读.png", 900, 600, core.OrderRTL)
	h.tap("detail:read")
	f = h.app.cb.frame
	h.want(h.app.cb.order == core.OrderRTL && f.g.src.Max.X == f.g.sw, "the new order starts at the right: %+v", f.g)
	h.key(hal.KeyNext)
	h.want(h.app.cb.frame.g.src.Max.X == f.g.sw-1264*3/4, "next goes left: %+v", h.app.cb.frame.g)
}
