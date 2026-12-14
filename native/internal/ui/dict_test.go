package ui

import (
	"bytes"
	"image"
	"path/filepath"
	"strings"
	"testing"

	"readeros/internal/dict"
	"readeros/internal/hal"
)

func withDict(t *testing.T) hopts {
	dir := filepath.Join(repoRoot(t), "fixtures", "dictionaries")
	return hopts{env: func(e *Env) { e.Dict = dict.NewSet(dir) }}
}

func TestDictionaryOnSearchPage(t *testing.T) {
	h := newHarness(t, withDict(t))
	h.tap("tab:search")
	h.tap("search:field")
	h.typeText("search-input", "lighthouse")
	h.tap("search-input:key:submit")
	sv := &h.app.srch
	h.want(len(sv.rows) > 2 && sv.rows[0].head == "词典 · lighthouse", "the dictionary must come first: %v", heads(sv.rows))
	h.want(strings.Contains(sv.rows[0].body, "灯塔"), "row body: %q", sv.rows[0].body)
	h.want(strings.HasPrefix(sv.rows[1].head, "书名"), "then the books: %v", heads(sv.rows))
	h.shot("dict-search")

	// the article opens as a card, closes with its button and by a tap beside it
	h.tap("search:row:0")
	h.want(h.state().Overlay == "dict" && !h.has("dict:next"), "short article: %+v", h.state())
	h.shot("dict-card")
	h.tap("dict:close")
	h.want(h.state().Overlay == "", "close button")
	h.tap("search:row:0")
	h.tapXY(632, 110) // above the card
	h.want(h.state().Overlay == "", "tap beside the card")

	// only the dictionary: the word and the words that begin with it
	h.tap("search:field")
	for i := 0; i < len("lighthouse"); i++ {
		h.tap("search-input:key:backspace")
	}
	h.typeText("search-input", "rea")
	h.tap("search-input:key:submit")
	h.tap("scope:dict")
	h.want(strings.Join(heads(sv.rows), ",") == "词典 · read,词典 · reader", "prefix rows: %v", heads(sv.rows))
	h.tap("scope:title")
	h.want(!strings.Contains(strings.Join(heads(sv.rows), ","), "词典"), "a title search has no dictionary rows: %v", heads(sv.rows))

	// a long article has pages; the page keys turn them
	h.tap("scope:dict")
	h.tap("search:field")
	for i := 0; i < 3; i++ {
		h.tap("search-input:key:backspace")
	}
	h.typeText("search-input", "examples")
	h.tap("search-input:key:submit")
	h.want(len(sv.rows) == 1 && sv.rows[0].head == "词典 · examples", "inflected form: %v", heads(sv.rows))
	h.tap("search:row:0")
	h.want(h.has("dict:next"), "a long article needs its pager")
	first := h.disp.Screen()
	h.key(hal.KeyNext)
	h.want(h.state().Overlay == "dict" && !sameImage(first, h.disp.Screen()), "the page key must turn the article")
	h.shot("dict-page-2")
	h.key(hal.KeyPrev)
	h.want(sameImage(first, h.disp.Screen()), "and back")
	h.tap("dict:next")
	h.want(!sameImage(first, h.disp.Screen()), "the button turns it too")
	h.tap("dict:close")

	// Chinese through the pinyin keyboard
	h.tap("search:field")
	for i := 0; i < len("examples"); i++ {
		h.tap("search-input:key:backspace")
	}
	if !h.app.settings.KeyboardChinese {
		h.tap("search-input:key:chinese")
	}
	h.typeText("search-input", "xue")
	h.tap("search-input:cand:0")
	h.tap("search-input:key:submit")
	h.want(sv.query == "学" && strings.Join(heads(sv.rows), ",") == "词典 · 学,词典 · 学习", "Chinese lookup: %q %v", sv.query, heads(sv.rows))
	h.tap("search:row:0")
	h.want(h.state().Overlay == "dict", "Chinese article")
	h.shot("dict-chinese")
}

func TestDictionaryFromSelection(t *testing.T) {
	h := newHarness(t, withDict(t))
	h.openBook("Lighthouse")
	h.key(hal.KeyNext)
	h.selectText("harbour", "harbour")
	h.want(h.has("sel:dict"), "the selection bar has no dictionary button: %v", keys(h.app.Hits()))
	h.shot("dict-selection-bar")
	h.tap("sel:dict")
	h.waitOverlay("dict")
	h.want(!h.state().Selecting, "the selection must be gone")
	h.shot("dict-from-book")
	h.tap("dict:close")
	h.want(h.state().View == "reader" && h.state().Overlay == "", "back on the page: %+v", h.state())

	// a word no dictionary knows: a message, no sheet
	h.selectText("Tuesday", "Tuesday")
	h.tap("sel:dict")
	h.settle()
	deadline := 200
	for h.app.toast == "" && deadline > 0 {
		h.app.Step()
		deadline--
	}
	h.want(h.state().Overlay == "" && strings.Contains(h.app.toast, "Tuesday"), "unknown word: overlay %q toast %q", h.state().Overlay, h.app.toast)
}

func TestNoDictionary(t *testing.T) {
	empty := t.TempDir()
	h := newHarness(t, hopts{env: func(e *Env) { e.Dict = dict.NewSet(empty) }})
	h.tap("tab:search")
	h.tap("search:field")
	h.typeText("search-input", "light")
	h.tap("search-input:key:submit")
	sv := &h.app.srch
	for _, r := range sv.rows {
		h.want(!strings.HasPrefix(r.head, "词典"), "row %q without a dictionary", r.head)
	}
	h.tap("scope:dict")
	h.want(sv.noDict && len(sv.rows) == 0, "the page must say that there is no dictionary")
	h.shot("dict-none")
	h.tap("tab:library")
	h.openBook("Lighthouse")
	h.key(hal.KeyNext)
	h.selectText("harbour", "harbour")
	h.tap("sel:dict")
	h.waitOverlay("no-dictionary")
	h.tap("no-dictionary:ok")

	// without a dictionary folder at all (recovery, tests) nothing breaks
	h2 := newHarness(t, hopts{})
	h2.app.lookUp("light")
	h2.waitOverlay("no-dictionary")
}

func sameImage(a, b *image.Gray) bool { return a.Rect == b.Rect && bytes.Equal(a.Pix, b.Pix) }
