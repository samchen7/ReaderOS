package ui

import (
	"fmt"
	"image"
	"strconv"
	"strings"

	"readeros/internal/gfx"
	"readeros/internal/hal"
)

// jumpSpec describes a jump along a numbered line: the pages of a book, the
// moves of a game.
type jumpSpec struct {
	id      string           // overlay id
	cur     int              // where the reader is now
	lo, hi  int              // the ends of the line
	label   func(int) string // what a position is called, e.g. "第 12 / 80 页"
	ask     string           // the title of the number field's keyboard
	marks   []int            // positions marked above the line (bookmarks)
	jump    func(int)
	promptI string // id of the number keyboard ("" = id + "-number")
}

// openJump shows the line with a knob: a tap or a drag on it chooses a
// position, the arrows move by one, the field beside it takes a typed
// number. Nothing moves in the book until "go" is pressed.
func (a *App) openJump(sp jumpSpec) {
	if sp.hi <= sp.lo {
		return
	}
	if sp.promptI == "" {
		sp.promptI = sp.id + "-number"
	}
	sel := min(max(sp.cur, sp.lo), sp.hi)
	set := func(n int, mode hal.RefreshMode) {
		if n = min(max(n, sp.lo), sp.hi); n != sel {
			sel = n
			a.invalidateWith(mode)
		}
	}
	done := func() {
		a.closeOverlay(sp.id)
		if sel != sp.cur {
			sp.jump(sel)
		}
	}
	a.openOverlay(&overlay{id: sp.id, onClose: func() {}, onKey: func(k hal.Key) bool {
		switch k {
		case hal.KeyNext:
			set(sel+1, hal.RefreshUI)
		case hal.KeyPrev:
			set(sel-1, hal.RefreshUI)
		default:
			return false
		}
		return true
	}, draw: func(c gfx.Canvas) {
		bw, bh := min(a.w-2*margin, 1180), 430
		x0, y0 := (a.w-bw)/2, a.h-bh-margin
		box := image.Rect(x0, y0, x0+bw, y0+bh)
		a.hit(c.Rect, sp.id+":outside", func() { a.closeOverlay(sp.id) })
		drawPanel(c, box)
		a.hit(box, sp.id+":box", func() {})

		// first row: the position in words, and the field that takes a number
		c.TextIn(image.Rect(x0+40, y0+28, box.Max.X-340, y0+108), sp.label(sel), fBody, gfx.Black, gfx.Left)
		field := image.Rect(box.Max.X-300, y0+28, box.Max.X-40, y0+108)
		outline(c, field, gfx.Black)
		c.TextIn(field.Inset(12), strconv.Itoa(sel), fBody, gfx.Black, gfx.Center)
		a.hit(field, sp.id+":field", func() {
			a.prompt(sp.promptI, sp.ask, "", strconv.Itoa(sel), len(strconv.Itoa(sp.hi))+1, true, func(s string) {
				n, err := strconv.Atoi(strings.TrimSpace(s))
				if err != nil {
					return
				}
				if n < sp.lo || n > sp.hi { // out of range: the knob goes to that end and waits
					set(n, hal.RefreshUI)
					return
				}
				sel = n
				done()
			})
		})

		// second row: the line
		lx0, lx1, ly := x0+150, box.Max.X-150, y0+200
		span := sp.hi - sp.lo
		at := func(n int) int { return lx0 + (lx1-lx0)*(n-sp.lo)/span }
		c.Fill(image.Rect(lx0, ly-2, lx1, ly+2), gfx.Black)
		step := 1
		for _, s := range []int{1, 2, 5, 10, 20, 50, 100, 200, 500, 1000, 2000, 5000} {
			if step = s; span/s <= 24 {
				break
			}
		}
		for n := sp.lo; n <= sp.hi; n++ {
			if n != sp.lo && n != sp.hi && n%step != 0 {
				continue
			}
			x := at(n)
			c.Fill(image.Rect(x-1, ly-12, x+1, ly+12), gfx.Black)
		}
		for _, m := range sp.marks {
			if m >= sp.lo && m <= sp.hi {
				x := at(m)
				c.Fill(image.Rect(x-3, ly-34, x+3, ly-20), gfx.Black)
			}
		}
		c.TextIn(image.Rect(lx0-60, ly+22, lx0+60, ly+60), strconv.Itoa(sp.lo), fTiny, gfx.Black, gfx.Center)
		c.TextIn(image.Rect(lx1-60, ly+22, lx1+60, ly+60), strconv.Itoa(sp.hi), fTiny, gfx.Black, gfx.Center)
		kx := float64(at(sel))
		c.Disc(kx, float64(ly), 22, gfx.Black)
		c.Disc(kx, float64(ly), 9, gfx.White)
		a.hitDrag(image.Rect(lx0-40, ly-70, lx1+40, ly+70), sp.id+":line", func(x, _ int, end bool) {
			n := sp.lo + (span*(x-lx0)+(lx1-lx0)/2)/(lx1-lx0)
			mode := hal.RefreshFast
			if end {
				mode = hal.RefreshUI
			}
			set(n, mode)
			if end {
				a.invalidateWith(hal.RefreshUI)
			}
		})
		a.iconButton(c, image.Rect(x0+30, ly-44, x0+118, ly+44), sp.id+":prev", "back", btnNormal, func() { set(sel-1, hal.RefreshUI) })
		a.iconButton(c, image.Rect(box.Max.X-118, ly-44, box.Max.X-30, ly+44), sp.id+":next", "forward", btnNormal, func() { set(sel+1, hal.RefreshUI) })

		// third row
		by := box.Max.Y - 40 - 88
		half := (bw - 80 - 24) / 2
		a.iconButton(c, image.Rect(x0+40, by, x0+40+half, by+88), sp.id+":cancel", "close", btnNormal, func() { a.closeOverlay(sp.id) })
		a.iconButton(c, image.Rect(box.Max.X-40-half, by, box.Max.X-40, by+88), sp.id+":go", "check", btnPrimary, done)
	}})
}

// pickItem is one line of a list to choose from.
type pickItem struct {
	id, label, sub string
	current        bool
	fn             func()
}

// pickList shows a list that can be longer than the screen: it is turned
// with the page keys or its pager. A tap on a line closes the list and runs
// the line's action.
func (a *App) pickList(id, title string, items []pickItem) {
	page := 0
	const rowH, per = 100, 7
	pages := max(1, (len(items)+per-1)/per)
	turn := func(d int) {
		if p := min(max(0, page+d), pages-1); p != page {
			page = p
			a.invalidate()
		}
	}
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
		rows := min(per, len(items))
		bw := min(a.w-2*margin, 1000)
		bh := 36 + 70 + 16 + rows*rowH + 24
		if pages > 1 {
			bh += 96
		}
		x0, y0 := (a.w-bw)/2, max(20, (a.h-bh)/2)
		box := image.Rect(x0, y0, x0+bw, y0+bh)
		a.hit(c.Rect, id+":outside", func() { a.closeOverlay(id) })
		drawPanel(c, box)
		a.hit(box, id+":box", func() {})
		c.TextIn(image.Rect(x0+48, y0+36, box.Max.X-150, y0+106), title, fTitle-8, gfx.Black, gfx.Left)
		a.iconButton(c, image.Rect(box.Max.X-48-80, y0+30, box.Max.X-48, y0+110), id+":close", "close", btnFlat, func() { a.closeOverlay(id) })
		y := y0 + 36 + 70 + 16
		for i := page * per; i < len(items) && i < (page+1)*per; i++ {
			it := items[i]
			r := image.Rect(x0+48, y, box.Max.X-48, y+rowH-12)
			fg := gfx.Black
			if it.current {
				c.RoundFill(r, radiusFor(r), gfx.Black)
				fg = gfx.White
			} else {
				outline(c, r, gfx.Black)
			}
			c.TextIn(image.Rect(r.Min.X+24, r.Min.Y, r.Max.X-220, r.Max.Y), gfx.Ellipsize(it.label, fBody, r.Dx()-260), fBody, uint8(fg), gfx.Left)
			if it.sub != "" {
				c.TextIn(image.Rect(r.Max.X-210, r.Min.Y, r.Max.X-24, r.Max.Y), it.sub, fSmall, uint8(fg), gfx.Right)
			}
			a.hit(r, id+":"+it.id, func() {
				a.closeOverlay(id)
				if it.fn != nil {
					it.fn()
				}
			})
			y += rowH
		}
		if pages > 1 {
			py := box.Max.Y - 24 - 76
			prev, next := btnNormal, btnNormal
			if page == 0 {
				prev = btnDisabled
			}
			if page >= pages-1 {
				next = btnDisabled
			}
			a.iconButton(c, image.Rect(x0+48, py, x0+48+160, py+76), id+":prev", "back", prev, func() { turn(-1) })
			a.iconButton(c, image.Rect(box.Max.X-48-160, py, box.Max.X-48, py+76), id+":next", "forward", next, func() { turn(1) })
			c.TextIn(image.Rect(x0+220, py, box.Max.X-220, py+76), fmt.Sprintf("%d / %d", page+1, pages), fSmall, gfx.Black, gfx.Center)
		}
	}})
}
