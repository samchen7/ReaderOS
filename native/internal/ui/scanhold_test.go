package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// While a computer sends files it asks the folder check to wait: a scan
// with every batch that lands reads files and rewrites the index while the
// storage is busy with the next batch (the device froze in such a sync on
// 2026-12-08). The files are found once the hold is over.
func TestTheFolderCheckWaitsWhileFilesAreSent(t *testing.T) {
	h := newHarness(t, hopts{empty: true})
	books := h.lib.BooksDir()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "fixtures", "books", "The Lighthouse Ledger - Mara Quill.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	check := func() {
		h.app.Post(func() { h.app.checkLibrary("test-poll") })
		h.settle()
		h.lib.WaitIndexed()
		h.settle()
	}
	// the test steps the UI loop itself, so it may look at the app in between
	held := func() time.Duration { return h.app.ScansHeld() }
	hold := func(d time.Duration) {
		h.app.Post(func() { h.app.HoldScans(d) })
		h.settle()
	}

	hold(time.Minute)
	_ = os.WriteFile(filepath.Join(books, "The Lighthouse Ledger - Mara Quill.pdf"), data, 0o644)
	check()
	h.want(h.state().LibraryCount == 0, "the folder was scanned although scans are held")
	h.want(held() > 50*time.Second, "the hold is %v", held())

	// nobody renews it, or it is ended: the next check finds the file
	hold(0)
	h.want(held() == 0, "the hold did not end")
	check()
	h.want(h.has("book:"+h.bookID("Lighthouse")), "the file that arrived during the hold was not found after it")

	// a rescan that is asked for (the end of a sync, 刷新) does not wait and ends the hold
	more, _ := os.ReadFile(filepath.Join(repoRoot(t), "fixtures", "books", "纸上的光 - 林默.pdf"))
	hold(time.Hour)
	h.want(held() <= maxScanHold && held() > maxScanHold-time.Minute, "a hold is at most %v, got %v", maxScanHold, held())
	_ = os.WriteFile(filepath.Join(books, "纸上的光 - 林默.pdf"), more, 0o644)
	h.app.Post(func() { h.app.Rescan("ctl") })
	h.settle()
	h.lib.WaitIndexed()
	h.settle()
	h.want(h.has("book:"+h.bookID("纸上的光")), "a rescan that was asked for waited for the hold")
	h.want(held() == 0, "the rescan left the hold in place")
}
