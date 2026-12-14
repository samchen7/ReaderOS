package ui

import (
	"fmt"
	"image"
	"strings"
	"time"

	"readeros/internal/dict"
	"readeros/internal/gfx"
	"readeros/internal/hal"
)

// The dictionary: a word that was typed on the search page or selected in a
// book is looked up in the dictionaries of the Dictionaries folder (StarDict
// files, read on the device, no network), and its articles are shown on one
// sheet with pages.

// dictReady reports whether a dictionary folder is known. Whether it holds
// dictionaries is only found out by a lookup, which reads the storage.
func (a *App) dictReady() bool { return a.env.Dict != nil }

// lookUp looks text up and shows what was found.
func (a *App) lookUp(text string) {
	q := dict.Clean(text)
	if q == "" {
		return
	}
	if !a.dictReady() {
		a.noDictionary()
		return
	}
	set := a.env.Dict
	a.dictSeq++
	seq := a.dictSeq
	// The first lookup after a start reads the index of every dictionary;
	// only then is there something to wait for and to say.
	waiting := false
	time.AfterFunc(600*time.Millisecond, func() {
		a.Post(func() {
			if seq == a.dictSeq && a.dictBusy {
				waiting = true
				a.Toast(T("正在查词典…"))
			}
		})
	})
	a.dictBusy = true
	a.async(func() any {
		res := set.Lookup(q)
		if !res.Found() && len(set.Names()) == 0 {
			return nil
		}
		return res
	}, func(v any) {
		if seq != a.dictSeq {
			return
		}
		a.dictBusy = false
		if waiting {
			a.toast = ""
		}
		res, ok := v.(dict.Result)
		switch {
		case !ok:
			a.noDictionary()
		case !res.Found():
			a.Toast(fmt.Sprintf(T("词典里没有“%s”"), gfx.Ellipsize(res.Query, fSmall, 400)))
		default:
			a.showArticle(res)
		}
	})
}

func (a *App) noDictionary() {
	a.message("no-dictionary", T("还没有词典"), T("把 StarDict 格式的词典文件用电脑放进存储里的 Dictionaries 文件夹，这里就能查词。"))
}

// articleLine is one drawn line of the article sheet.
type articleLine struct {
	text string
	head bool // the name of a dictionary
}

const (
	articleLineH = 52
	articleHeadH = 64
)

// The stress marks of phonetic spellings are as wide as a Chinese character
// in the interface font; the plain signs read the same and sit right. Two
// letters that dictionaries use for sounds are not in the font at all: the
// Cyrillic schwa that stands in for the phonetic one, and the r-coloured
// vowel.
var stressMarks = strings.NewReplacer("ˈ", "'", "ˌ", ",", "ә", "ə", "ɝ", "ɜr")

// articleLines wraps the articles for a sheet of the given width.
func articleLines(res dict.Result, width int) []articleLine {
	var out []articleLine
	for _, e := range res.Entries {
		head := e.Dict
		if e.Word != res.Word && !strings.EqualFold(e.Word, res.Word) {
			head = e.Word + " · " + e.Dict
		}
		out = append(out, articleLine{text: head, head: true})
		for _, l := range gfx.Wrap(stressMarks.Replace(e.Text), fBody, width, 0) {
			if l != "" {
				out = append(out, articleLine{text: l})
			}
		}
	}
	return out
}

// articlePages cuts the lines into pages of the given height. The name of a
// dictionary is not left alone at the foot of a page.
func articlePages(lines []articleLine, height int) [][]articleLine {
	var pages [][]articleLine
	var page []articleLine
	used := 0
	for i, l := range lines {
		h := articleLineH
		if l.head {
			h = articleHeadH
		}
		need := h
		if l.head && i+1 < len(lines) {
			need += articleLineH
		}
		if used+need > height && len(page) > 0 {
			pages = append(pages, page)
			page, used = nil, 0
		}
		page = append(page, l)
		used += h
	}
	if len(page) > 0 {
		pages = append(pages, page)
	}
	return pages
}

// showArticle opens the sheet with the articles of a lookup.
func (a *App) showArticle(res dict.Result) {
	const id = "dict"
	page := 0
	var pages [][]articleLine
	layoutKey, cardH := 0, 0 // cardH 0 = the sheet takes the screen
	turn := func(dir int) {
		old := page
		page = min(max(0, page+dir), len(pages)-1)
		if page != old {
			a.invalidate()
		}
	}
	a.closeOverlay(id)
	a.openOverlay(&overlay{id: id, onClose: func() {}, onKey: func(k hal.Key) bool {
		switch k {
		case hal.KeyNext:
			turn(1)
		case hal.KeyPrev:
			turn(-1)
		default:
			return false
		}
		return true
	}, draw: func(c gfx.Canvas) {
		// A short article is a card over the page it was asked from; a long
		// one takes the screen and has pages.
		top := 0
		if a.statusBarVisible() {
			top = statusH
		}
		full := image.Rect(margin, top+margin, a.w-margin, a.h-margin)
		const pad = 44
		innerW := full.Dx() - 2*pad
		headH := 88 + 12 + lineW + 20
		if res.Word != res.Query {
			headH += 48
		}
		if key := innerW*10000 + full.Dy(); layoutKey != key {
			layoutKey = key
			lines := articleLines(res, innerW)
			need := 0
			for _, l := range lines {
				if l.head {
					need += articleHeadH
				} else {
					need += articleLineH
				}
			}
			if room := full.Dy() - 2*pad - headH; need <= room {
				pages = [][]articleLine{lines}
				cardH = max(420, 2*pad+headH+need)
			} else {
				pages = articlePages(lines, room-76-24)
				cardH = 0
			}
			page = min(page, max(0, len(pages)-1))
		}
		r := full
		if cardH > 0 {
			y0 := top + (a.h-top-cardH)/2
			r = image.Rect(full.Min.X, y0, full.Max.X, y0+cardH)
		} else {
			c.Fill(image.Rect(0, top+lineW, a.w, a.h), gfx.White)
		}
		a.hit(c.Rect, id+":outside", func() { a.closeOverlay(id) })
		drawPanel(c, r)
		a.hit(r, id+":box", func() {})
		in := r.Inset(pad)
		a.iconButton(c, image.Rect(in.Max.X-88, in.Min.Y, in.Max.X, in.Min.Y+88), id+":close", "close", btnNormal, func() { a.closeOverlay(id) })
		c.TextIn(image.Rect(in.Min.X, in.Min.Y, in.Max.X-112, in.Min.Y+88), gfx.Ellipsize(res.Word, fTitle, in.Dx()-112), fTitle, gfx.Black, gfx.Left)
		y := in.Min.Y + 88 + 12
		if res.Word != res.Query {
			c.TextIn(image.Rect(in.Min.X, y, in.Max.X, y+40), gfx.Ellipsize(fmt.Sprintf(T("查的是“%s”"), res.Query), fSmall, in.Dx()), fSmall, gfx.Dark, gfx.Left)
			y += 48
		}
		c.Fill(image.Rect(in.Min.X, y, in.Max.X, y+lineW), gfx.Black)
		y += lineW + 20
		if len(pages) == 0 {
			return
		}
		for _, l := range pages[page] {
			if l.head {
				c.TextIn(image.Rect(in.Min.X, y+12, in.Max.X, y+articleHeadH), gfx.Ellipsize(l.text, fSmall, in.Dx()), fSmall, gfx.Dark, gfx.Left)
				y += articleHeadH
				continue
			}
			c.Text(in.Min.X, y+fBody, l.text, fBody, gfx.Black)
			y += articleLineH
		}
		if len(pages) > 1 {
			py := in.Max.Y - 76
			prev, next := btnNormal, btnNormal
			if page == 0 {
				prev = btnDisabled
			}
			if page >= len(pages)-1 {
				next = btnDisabled
			}
			a.button(c, image.Rect(in.Min.X, py, in.Min.X+220, py+76), id+":prev", T("上一页"), prev, func() { turn(-1) })
			a.button(c, image.Rect(in.Max.X-220, py, in.Max.X, py+76), id+":next", T("下一页"), next, func() { turn(1) })
			c.TextIn(image.Rect(in.Min.X+240, py, in.Max.X-240, py+76), fmt.Sprintf("%d / %d", page+1, len(pages)), fSmall, gfx.Black, gfx.Center)
		}
	}})
}

// dictRows are the rows of the search page that come from the dictionaries:
// the word itself and, when only the dictionary is searched, the words that
// begin with what was typed.
type dictHit struct {
	res     dict.Result
	suggest []dict.Result
	none    bool // there is no dictionary at all
}

func dictSearch(set *dict.Set, q string, suggest bool) dictHit {
	var h dictHit
	h.res = set.Lookup(q)
	if !h.res.Found() && len(set.Names()) == 0 {
		h.none = true
		return h
	}
	if suggest {
		for _, w := range set.Suggest(q, 24) {
			if strings.EqualFold(w, h.res.Word) {
				continue
			}
			if r := set.Lookup(w); r.Found() {
				h.suggest = append(h.suggest, r)
			}
		}
	}
	return h
}

// firstLines is the beginning of an article on one line.
func firstLines(res dict.Result) string {
	if len(res.Entries) == 0 {
		return ""
	}
	s := strings.Join(strings.Split(stressMarks.Replace(res.Entries[0].Text), "\n"), "  ")
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120])
	}
	return s
}
