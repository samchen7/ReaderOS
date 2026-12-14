package ui

import (
	"image"
	"math"

	"readeros/internal/gfx"
)

// The icons of the bars that have no room for words. They are drawn, not
// stored: a few lines and circles of one line width, in a square of 48 units
// with the origin in its middle, scaled to the button.

type iconPen struct {
	c      gfx.Canvas
	cx, cy float64
	k      float64 // pixels per unit
	w      float64 // line width in pixels
	ink    uint8
}

func (p iconPen) pt(x, y float64) (float64, float64) { return p.cx + x*p.k, p.cy + y*p.k }

// path draws a line through the points (x0, y0, x1, y1, ...).
func (p iconPen) path(xy ...float64) {
	for i := 2; i+1 < len(xy); i += 2 {
		x0, y0 := p.pt(xy[i-2], xy[i-1])
		x1, y1 := p.pt(xy[i], xy[i+1])
		p.c.Line(x0, y0, x1, y1, p.w, p.ink)
	}
}

// closed is path with a line back to the first point.
func (p iconPen) closed(xy ...float64) {
	p.path(append(xy, xy[0], xy[1])...)
}

// arc draws a part of a circle; angles in degrees, 0 = right, clockwise on
// the screen.
func (p iconPen) arc(x, y, r, from, to float64) {
	n := max(6, int(math.Abs(to-from)/12))
	var xy []float64
	for i := 0; i <= n; i++ {
		a := (from + (to-from)*float64(i)/float64(n)) * math.Pi / 180
		xy = append(xy, x+r*math.Cos(a), y+r*math.Sin(a))
	}
	p.path(xy...)
}

// head draws the two strokes of an arrow head whose tip is at (x, y) and
// which points in the direction deg (0 = right, clockwise on the screen).
func (p iconPen) head(x, y, deg, size float64) {
	for _, side := range []float64{-1, 1} {
		a := (deg + 180 + side*38) * math.Pi / 180
		p.path(x, y, x+size*math.Cos(a), y+size*math.Sin(a))
	}
}

// arcArrow is arc with an arrow head at its end.
func (p iconPen) arcArrow(x, y, r, from, to, size float64) {
	p.arc(x, y, r, from, to)
	turn := 90.0 // the way the arc runs at its end
	if to < from {
		turn = -90
	}
	// the head leans into the curve by a quarter of the angle it spans
	lean := size / r * 45 / math.Pi
	if to < from {
		lean = -lean
	}
	t := to * math.Pi / 180
	p.head(x+r*math.Cos(t), y+r*math.Sin(t), to+turn-lean, size)
}

func (p iconPen) dot(x, y, r float64) {
	px, py := p.pt(x, y)
	p.c.Disc(px, py, r*p.k, p.ink)
}

// drawIcon draws the named icon into the middle of r.
func drawIcon(c gfx.Canvas, r image.Rectangle, name string, ink uint8) {
	size := float64(min(r.Dx(), r.Dy(), 64))
	p := iconPen{c: c, cx: float64(r.Min.X+r.Max.X) / 2, cy: float64(r.Min.Y+r.Max.Y) / 2, k: size / 48, w: math.Max(3, size/13), ink: ink}
	switch name {
	case "back":
		p.path(7, -15, -8, 0, 7, 15)
	case "forward":
		p.path(-7, -15, 8, 0, -7, 15)
	case "first":
		p.path(10, -15, -5, 0, 10, 15)
		p.path(-12, -15, -12, 15)
	case "last":
		p.path(-10, -15, 5, 0, -10, 15)
		p.path(12, -15, 12, 15)
	case "back10":
		p.path(1, -15, -14, 0, 1, 15)
		p.path(15, -15, 0, 0, 15, 15)
	case "forward10":
		p.path(-1, -15, 14, 0, -1, 15)
		p.path(-15, -15, 0, 0, -15, 15)
	case "close":
		p.path(-13, -13, 13, 13)
		p.path(13, -13, -13, 13)
	case "check":
		p.path(-15, 1, -5, 11, 15, -11)
	case "plus":
		p.path(-14, 0, 14, 0)
		p.path(0, -14, 0, 14)
	case "bookmark":
		p.closed(-10, -17, 10, -17, 10, 17, 0, 8, -10, 17)
	case "pen": // a pencil, point at the lower left
		p.closed(-17, 17, -14, 6, 7, -15, 15, -7, -6, 14)
		p.path(-14, 6, -6, 14)
		p.path(2, -10, 10, -2)
	case "search":
		p.arc(-4, -4, 11, 0, 360)
		p.path(5, 5, 16, 16)
	case "dict": // a book with a letter on its cover
		p.closed(-15, -18, 15, -18, 15, 18, -15, 18)
		p.path(-9, -18, -9, 18)
		p.path(-3, 9, 3.5, -9, 10, 9)
		p.path(-0.5, 3, 7.5, 3)
	case "goto": // a pin: the place to go to
		p.arc(0, -6, 12, 150, 390)
		p.path(-10.4, 0, 0, 18, 10.4, 0)
		p.dot(0, -6, 4)
	case "rotate": // the screen upright and on its side, and the turn from one to the other
		p.closed(-20, -4, -4, -4, -4, 20, -20, 20)
		p.closed(2, 8, 20, 8, 20, 20, 2, 20)
		p.arcArrow(-4, -4, 17, -90, 0, 10)
	case "undo":
		p.path(-15, -6, 4, -6)
		p.arc(4, 3, 9, -90, 90)
		p.path(4, 12, -8, 12)
		p.path(-15, -6, -8, -13)
		p.path(-15, -6, -8, 1)
	case "trash":
		p.path(-15, -11, 15, -11)
		p.path(-5, -11, -5, -17, 5, -17, 5, -11)
		p.path(-11, -11, -9, 17, 9, 17, 11, -11)
		p.path(-3, -4, -3, 10)
		p.path(3, -4, 3, 10)
	case "history": // a clock
		p.arc(0, 0, 16, 0, 360)
		p.path(0, -9, 0, 0, 7, 5)
	case "text":
		p.path(-13, -15, 13, -15)
		p.path(0, -15, 0, 16)
		p.path(-13, -15, -13, -10)
		p.path(13, -15, 13, -10)
		p.path(-5, 16, 5, 16)
	case "eraser":
		p.closed(-16, 4, 0, -12, 14, 2, -2, 18)
		p.path(-9, -3, 5, 11)
		p.path(-18, 18, 18, 18)
	case "highlight": // a marker over a line of text
		p.path(-16, 15, 16, 15)
		p.closed(-10, 5, 6, -15, 14, -8, -2, 9)
		p.path(-10, 5, -12, 10, -2, 9)
	case "highlight-note": // the marker with a note's lines beside it
		p.path(-18, 15, 2, 15)
		p.closed(-15, 5, -3, -13, 4, -8, -8, 9)
		p.path(8, -6, 18, -6)
		p.path(8, 3, 18, 3)
		p.path(8, 12, 18, 12)
	case "folder":
		p.closed(-17, -12, -6, -12, -2, -7, 17, -7, 17, 13, -17, 13)
	case "lock":
		p.closed(-13, -3, 13, -3, 13, 17, -13, 17)
		p.path(-8, -3, -8, -9)
		p.arc(0, -9, 8, 180, 360)
		p.path(8, -9, 8, -3)
		p.dot(0, 7, 3)
	case "sections": // a tag
		p.closed(-16, -14, 2, -14, 16, 0, 2, 14, -16, 14)
		p.dot(-8, 0, 3)
	case "more":
		p.dot(-13, 0, 3.2)
		p.dot(0, 0, 3.2)
		p.dot(13, 0, 3.2)
	case "dot-s":
		p.dot(0, 0, 5)
	case "dot-m":
		p.dot(0, 0, 9)
	case "dot-l":
		p.dot(0, 0, 13)
	case "numbers": // a stone with the number of its move
		p.arc(0, 0, 17, 0, 360)
		p.path(-4, -5, 1, -9, 1, 9)
		p.path(-4, 9, 6, 9)
	case "light": // a sun
		p.arc(0, 0, 7, 0, 360)
		for i := 0; i < 8; i++ {
			sn, cs := math.Sincos(float64(i) * math.Pi / 4)
			p.path(12*cs, 12*sn, 18*cs, 18*sn)
		}
	case "zoom": // a small and a large letter
		p.path(-19, 13, -13, -3, -7, 13)
		p.path(-16.5, 7, -9.5, 7)
		p.path(-3, 13, 7, -15, 17, 13)
		p.path(0.5, 4, 13.5, 4)
	case "up":
		p.path(-15, 7, 0, -8, 15, 7)
	case "down":
		p.path(-15, -7, 0, 8, 15, -7)
	}
}

// iconButton is a button that shows an icon instead of a word.
func (a *App) iconButton(c gfx.Canvas, r image.Rectangle, id, icon string, style btnStyle, fn func()) {
	fg := gfx.Black
	switch style {
	case btnPrimary:
		c.RoundFill(r, radiusFor(r), gfx.Black)
		fg = gfx.White
	case btnNormal:
		c.RoundFill(r, radiusFor(r), gfx.White)
		outline(c, r, gfx.Black)
	case btnFlat:
		c.RoundFill(r, radiusFor(r), gfx.White)
	case btnDisabled:
		c.RoundFill(r, radiusFor(r), gfx.White)
		outline(c, r, gfx.Mid)
		fg = gfx.Mid
	}
	drawIcon(c, r.Inset(max(10, min(r.Dx(), r.Dy())/6)), icon, uint8(fg))
	if style != btnDisabled && fn != nil {
		a.hit(r, id, fn)
	}
}
