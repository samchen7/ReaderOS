package ui

import "testing"

func TestSmokeScreens(t *testing.T) {
	h := newHarness(t, hopts{})
	h.shot("01-library")
	h.tap("category:score")
	h.shot("02-scores")
	h.tap("category:book")
	h.shot("03-books")
	id := h.bookID("纸上的光")
	h.tap("book:" + id)
	h.shot("04-detail")
	h.tap("detail:read")
	h.shot("05-reader")
	h.tapXY(632, 840)
	h.shot("06-toolbar")
	h.tap("reader:back")
	h.tap("detail:back")
	h.tap("tab:search")
	h.shot("07-search")
	h.tap("search:field")
	h.shot("08-keyboard")
	h.typeText("search-input", "light")
	h.tap("search-input:key:submit")
	h.shot("09-results")
	h.tap("tab:notes")
	h.shot("10-notes")
	h.tap("tab:settings")
	h.tap("wifi:scan")
	h.shot("11-settings")
	h.enterRecovery()
	h.shot("13-recovery")
	h.tap("recovery:return")
	if s := h.state(); s.View != "library" || s.Mode != "readeros" {
		t.Fatalf("state %+v", s)
	}
}
