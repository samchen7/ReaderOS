// Package gfx is the drawing layer of the native UI: an 8-bit gray canvas
// with rectangles, lines, images and text. 0 is black, 255 is white.
package gfx

import (
	_ "embed"
	"image"
	"image/draw"
	"math"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Gray levels used by the UI. E-ink panels show 16 levels; the UI sticks to a
// few well separated ones.
const (
	Black uint8 = 0x00
	Dark  uint8 = 0x55
	Mid   uint8 = 0x99
	Light uint8 = 0xCC
	Pale  uint8 = 0xE6
	White uint8 = 0xFF
)

// The UI font (Droid Sans Fallback, Apache License 2.0) is embedded so that
// every screen, including the recovery screen, can always draw text.
//
//go:embed font/DroidSansFallbackFull.ttf
var fontData []byte

var (
	fontOnce sync.Once
	fontSfnt *sfnt.Font
	fontErr  error

	cacheMu sync.Mutex
	faces   = map[int]font.Face{}
	glyphs  = map[glyphKey]*glyph{}
)

type glyphKey struct {
	size int
	r    rune
}

type glyph struct {
	mask    *image.Alpha // nil for blank glyphs
	dx, dy  int          // mask origin relative to the pen position
	advance fixed.Int26_6
}

func loadFont() {
	fontOnce.Do(func() { fontSfnt, fontErr = opentype.Parse(fontData) })
}

// HasGlyph reports whether the interface font can draw r.
func HasGlyph(r rune) bool {
	loadFont()
	if fontErr != nil {
		return false
	}
	var b sfnt.Buffer
	i, err := fontSfnt.GlyphIndex(&b, r)
	return err == nil && i != 0
}

func face(size int) font.Face {
	loadFont()
	if fontErr != nil {
		return nil
	}
	if f, ok := faces[size]; ok {
		return f
	}
	f, err := opentype.NewFace(fontSfnt, &opentype.FaceOptions{Size: float64(size), DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return nil
	}
	faces[size] = f
	return f
}

func getGlyph(size int, r rune) *glyph {
	key := glyphKey{size, r}
	if g, ok := glyphs[key]; ok {
		return g
	}
	f := face(size)
	if f == nil {
		return &glyph{}
	}
	dr, mask, maskp, adv, ok := f.Glyph(fixed.Point26_6{}, r)
	if !ok {
		dr, mask, maskp, adv, ok = f.Glyph(fixed.Point26_6{}, '□')
		if !ok {
			return &glyph{advance: fixed.I(size / 2)}
		}
	}
	g := &glyph{advance: adv, dx: dr.Min.X, dy: dr.Min.Y}
	if !dr.Empty() {
		g.mask = image.NewAlpha(image.Rect(0, 0, dr.Dx(), dr.Dy()))
		draw.Draw(g.mask, g.mask.Bounds(), mask, maskp, draw.Src)
	}
	if len(glyphs) > 6000 { // bounded cache
		glyphs = map[glyphKey]*glyph{}
	}
	glyphs[key] = g
	return g
}

// Canvas draws into an 8-bit gray image.
type Canvas struct{ *image.Gray }

// New creates a white canvas.
func New(w, h int) Canvas {
	c := Canvas{image.NewGray(image.Rect(0, 0, w, h))}
	c.Clear(White)
	return c
}

// W and H are the canvas dimensions.
func (c Canvas) W() int { return c.Rect.Dx() }
func (c Canvas) H() int { return c.Rect.Dy() }

// Clear fills the whole canvas.
func (c Canvas) Clear(v uint8) {
	for i := range c.Pix {
		c.Pix[i] = v
	}
}

// Fill paints a rectangle.
func (c Canvas) Fill(r image.Rectangle, v uint8) {
	r = r.Intersect(c.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := c.Pix[c.PixOffset(r.Min.X, y) : c.PixOffset(r.Min.X, y)+r.Dx()]
		for i := range row {
			row[i] = v
		}
	}
}

// Box draws a rectangle outline of the given thickness, inside r.
func (c Canvas) Box(r image.Rectangle, t int, v uint8) {
	c.Fill(image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+t), v)
	c.Fill(image.Rect(r.Min.X, r.Max.Y-t, r.Max.X, r.Max.Y), v)
	c.Fill(image.Rect(r.Min.X, r.Min.Y, r.Min.X+t, r.Max.Y), v)
	c.Fill(image.Rect(r.Max.X-t, r.Min.Y, r.Max.X, r.Max.Y), v)
}

// ---- rounded rectangles -------------------------------------------------------------
//
// The corners are anti-aliased: on the panel a stepped quarter circle of a
// two pixel line looks ragged, a few gray pixels make it look drawn.

// roundCorners visits the pixels of the four corner squares of r (side
// "radius") and blends v into each with the weight cover returns for the
// pixel's distance from the centre of its corner circle.
func (c Canvas) roundCorners(r image.Rectangle, radius int, v uint8, cover func(d float64) float64) {
	R := float64(radius)
	for _, corner := range [4][2]int{{0, 0}, {1, 0}, {0, 1}, {1, 1}} {
		x0, y0 := r.Min.X, r.Min.Y
		cx, cy := float64(r.Min.X)+R, float64(r.Min.Y)+R
		if corner[0] == 1 {
			x0, cx = r.Max.X-radius, float64(r.Max.X)-R
		}
		if corner[1] == 1 {
			y0, cy = r.Max.Y-radius, float64(r.Max.Y)-R
		}
		for y := y0; y < y0+radius; y++ {
			if y < c.Rect.Min.Y || y >= c.Rect.Max.Y {
				continue
			}
			for x := x0; x < x0+radius; x++ {
				if x < c.Rect.Min.X || x >= c.Rect.Max.X {
					continue
				}
				dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
				w := cover(math.Sqrt(dx*dx + dy*dy))
				if w <= 0 {
					continue
				}
				o := c.PixOffset(x, y)
				if w >= 1 {
					c.Pix[o] = v
				} else {
					c.Pix[o] = uint8(float64(c.Pix[o]) + (float64(v)-float64(c.Pix[o]))*w + 0.5)
				}
			}
		}
	}
}

// inside is the share of a pixel at distance d from the centre that lies
// within a circle of the given radius.
func inside(d, radius float64) float64 { return math.Min(1, math.Max(0, radius-d+0.5)) }

func clampRadius(r image.Rectangle, radius int) int {
	return max(0, min(radius, min(r.Dx(), r.Dy())/2))
}

// RoundFill paints a rectangle with rounded corners.
func (c Canvas) RoundFill(r image.Rectangle, radius int, v uint8) {
	radius = clampRadius(r, radius)
	if radius < 2 {
		c.Fill(r, v)
		return
	}
	c.Fill(image.Rect(r.Min.X+radius, r.Min.Y, r.Max.X-radius, r.Max.Y), v)
	c.Fill(image.Rect(r.Min.X, r.Min.Y+radius, r.Min.X+radius, r.Max.Y-radius), v)
	c.Fill(image.Rect(r.Max.X-radius, r.Min.Y+radius, r.Max.X, r.Max.Y-radius), v)
	R := float64(radius)
	c.roundCorners(r, radius, v, func(d float64) float64 { return inside(d, R) })
}

// RoundBox draws the outline of a rounded rectangle, t pixels thick, inside r.
func (c Canvas) RoundBox(r image.Rectangle, radius, t int, v uint8) {
	radius = clampRadius(r, radius)
	if radius < 2 {
		c.Box(r, t, v)
		return
	}
	c.Fill(image.Rect(r.Min.X+radius, r.Min.Y, r.Max.X-radius, r.Min.Y+t), v)
	c.Fill(image.Rect(r.Min.X+radius, r.Max.Y-t, r.Max.X-radius, r.Max.Y), v)
	c.Fill(image.Rect(r.Min.X, r.Min.Y+radius, r.Min.X+t, r.Max.Y-radius), v)
	c.Fill(image.Rect(r.Max.X-t, r.Min.Y+radius, r.Max.X, r.Max.Y-radius), v)
	R, T := float64(radius), float64(t)
	c.roundCorners(r, radius, v, func(d float64) float64 { return inside(d, R) - inside(d, R-T) })
}

// RoundClip paints the four corner tips of r that lie outside the rounded
// rectangle: it rounds off something that was drawn square (a cover picture).
func (c Canvas) RoundClip(r image.Rectangle, radius int, v uint8) {
	radius = clampRadius(r, radius)
	if radius < 2 {
		return
	}
	R := float64(radius)
	c.roundCorners(r, radius, v, func(d float64) float64 { return 1 - inside(d, R) })
}

// Darken multiplies a region: white becomes the given level, black stays black.
// Used for highlights so the text underneath stays readable.
func (c Canvas) Darken(r image.Rectangle, level uint8) {
	r = r.Intersect(c.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		o := c.PixOffset(r.Min.X, y)
		for i := 0; i < r.Dx(); i++ {
			c.Pix[o+i] = uint8(uint16(c.Pix[o+i]) * uint16(level) / 255)
		}
	}
}

// Invert flips a region (selection feedback).
func (c Canvas) Invert(r image.Rectangle) {
	r = r.Intersect(c.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		o := c.PixOffset(r.Min.X, y)
		for i := 0; i < r.Dx(); i++ {
			c.Pix[o+i] = 255 - c.Pix[o+i]
		}
	}
}

// Disc paints a filled circle.
func (c Canvas) Disc(cx, cy, radius float64, v uint8) {
	r := int(math.Ceil(radius))
	x0, y0 := int(cx), int(cy)
	for y := y0 - r; y <= y0+r+1; y++ {
		if y < c.Rect.Min.Y || y >= c.Rect.Max.Y {
			continue
		}
		for x := x0 - r; x <= x0+r+1; x++ {
			if x < c.Rect.Min.X || x >= c.Rect.Max.X {
				continue
			}
			dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
			if dx*dx+dy*dy <= radius*radius {
				c.Pix[c.PixOffset(x, y)] = v
			}
		}
	}
}

// Line draws a round-capped line of the given width. It returns the bounding
// box that was touched, which the handwriting layer uses for fast refreshes.
func (c Canvas) Line(x0, y0, x1, y1, width float64, v uint8) image.Rectangle {
	radius := math.Max(0.5, width/2)
	dist := math.Hypot(x1-x0, y1-y0)
	steps := int(dist/math.Max(0.5, radius*0.5)) + 1
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		c.Disc(x0+(x1-x0)*t, y0+(y1-y0)*t, radius, v)
	}
	pad := int(radius) + 2
	return image.Rect(int(math.Min(x0, x1))-pad, int(math.Min(y0, y1))-pad, int(math.Max(x0, x1))+pad+1, int(math.Max(y0, y1))+pad+1).Intersect(c.Rect)
}

// Blit copies src (starting at sp) to dp, clipped to clip.
func (c Canvas) Blit(src *image.Gray, dp, sp image.Point, clip image.Rectangle) {
	if src == nil {
		return
	}
	r := image.Rectangle{Min: dp, Max: dp.Add(src.Rect.Max.Sub(sp))}.Intersect(clip).Intersect(c.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		sy := sp.Y + (y - dp.Y)
		so := src.PixOffset(sp.X+(r.Min.X-dp.X), sy)
		copy(c.Pix[c.PixOffset(r.Min.X, y):c.PixOffset(r.Min.X, y)+r.Dx()], src.Pix[so:so+r.Dx()])
	}
}

// BlitScaled draws src scaled into dst with a box filter (thumbnails).
func (c Canvas) BlitScaled(src *image.Gray, dst image.Rectangle) {
	if src == nil || dst.Empty() || src.Rect.Empty() {
		return
	}
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	vis := dst.Intersect(c.Rect)
	for y := vis.Min.Y; y < vis.Max.Y; y++ {
		sy0 := (y - dst.Min.Y) * sh / dst.Dy()
		sy1 := max(sy0+1, (y-dst.Min.Y+1)*sh/dst.Dy())
		for x := vis.Min.X; x < vis.Max.X; x++ {
			sx0 := (x - dst.Min.X) * sw / dst.Dx()
			sx1 := max(sx0+1, (x-dst.Min.X+1)*sw/dst.Dx())
			sum, n := 0, 0
			for yy := sy0; yy < sy1 && yy < sh; yy++ {
				o := src.PixOffset(src.Rect.Min.X+sx0, src.Rect.Min.Y+yy)
				for xx := sx0; xx < sx1 && xx < sw; xx++ {
					sum += int(src.Pix[o+xx-sx0])
					n++
				}
			}
			if n > 0 {
				c.Pix[c.PixOffset(x, y)] = uint8(sum / n)
			}
		}
	}
}

// Scale returns a scaled copy of an image.
func Scale(src *image.Gray, w, h int) *image.Gray {
	out := Canvas{image.NewGray(image.Rect(0, 0, w, h))}
	out.BlitScaled(src, out.Rect)
	return out.Gray
}

// ---- text ----------------------------------------------------------------------

// TextWidth measures a string at a font size (pixels).
func TextWidth(s string, size int) int {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	var w fixed.Int26_6
	for _, r := range s {
		w += getGlyph(size, r).advance
	}
	return w.Ceil()
}

// Text draws a string with its left baseline at (x, y) and returns the width.
func (c Canvas) Text(x, y int, s string, size int, v uint8) int {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	pen := fixed.I(x)
	for _, r := range s {
		g := getGlyph(size, r)
		if g.mask != nil {
			c.drawMask(g.mask, pen.Round()+g.dx, y+g.dy, v)
		}
		pen += g.advance
	}
	return pen.Ceil() - x
}

func (c Canvas) drawMask(m *image.Alpha, x0, y0 int, v uint8) {
	r := m.Rect.Add(image.Pt(x0, y0)).Intersect(c.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		mo := m.PixOffset(r.Min.X-x0, y-y0)
		co := c.PixOffset(r.Min.X, y)
		for i := 0; i < r.Dx(); i++ {
			a := uint16(m.Pix[mo+i])
			if a == 0 {
				continue
			}
			c.Pix[co+i] = uint8((uint16(c.Pix[co+i])*(255-a) + uint16(v)*a) / 255)
		}
	}
}

// Align values for TextIn.
const (
	Left = iota
	Center
	Right
)

// TextIn draws one line inside a rectangle, vertically centred, shortened
// with an ellipsis when it does not fit.
func (c Canvas) TextIn(r image.Rectangle, s string, size int, v uint8, align int) {
	s = Ellipsize(s, size, r.Dx())
	w := TextWidth(s, size)
	x := r.Min.X
	switch align {
	case Center:
		x = r.Min.X + (r.Dx()-w)/2
	case Right:
		x = r.Max.X - w
	}
	c.Text(x, r.Min.Y+(r.Dy()+size*3/4)/2, s, size, v)
}

// Ellipsize shortens a string to fit maxW pixels.
func Ellipsize(s string, size, maxW int) string {
	if TextWidth(s, size) <= maxW {
		return s
	}
	r := []rune(s)
	for len(r) > 0 {
		r = r[:len(r)-1]
		if t := string(r) + "…"; TextWidth(t, size) <= maxW {
			return t
		}
	}
	return ""
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || (r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF)
}

// Wrap breaks text into lines no wider than maxW. CJK text breaks between any
// two characters, Latin text at spaces. maxLines <= 0 means unlimited; the
// last line is shortened with an ellipsis when text is cut.
func Wrap(s string, size, maxW, maxLines int) []string {
	var lines []string
	for _, para := range strings.Split(s, "\n") {
		runes := []rune(para)
		if len(runes) == 0 {
			lines = append(lines, "")
			continue
		}
		start := 0
		for start < len(runes) {
			w, end, lastBreak := 0, start, -1
			for end < len(runes) {
				cw := TextWidth(string(runes[end]), size)
				if w+cw > maxW && end > start {
					break
				}
				w += cw
				if runes[end] == ' ' || isCJK(runes[end]) {
					lastBreak = end + 1
				} else if end+1 < len(runes) && isCJK(runes[end+1]) {
					lastBreak = end + 1
				}
				end++
			}
			if end < len(runes) && lastBreak > start {
				end = lastBreak
			}
			lines = append(lines, strings.TrimRight(string(runes[start:end]), " "))
			start = end
			for start < len(runes) && runes[start] == ' ' {
				start++
			}
		}
	}
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[:maxLines]
		lines[maxLines-1] = Ellipsize(lines[maxLines-1]+"……", size, maxW)
	}
	return lines
}

// Paragraph draws wrapped text and returns the y coordinate below it.
func (c Canvas) Paragraph(x, y, maxW int, s string, size int, v uint8, maxLines int) int {
	lh := size * 3 / 2
	for _, line := range Wrap(s, size, maxW, maxLines) {
		c.Text(x, y+size, line, size, v)
		y += lh
	}
	return y
}

// DiffRect returns the bounding box of the pixels that differ between two
// images of the same size (empty when they are identical).
func DiffRect(a, b *image.Gray) image.Rectangle {
	w, h := a.Rect.Dx(), a.Rect.Dy()
	top, bottom := -1, -1
	for y := 0; y < h; y++ {
		ra, rb := a.Pix[y*a.Stride:y*a.Stride+w], b.Pix[y*b.Stride:y*b.Stride+w]
		if string(ra) != string(rb) {
			if top < 0 {
				top = y
			}
			bottom = y
		}
	}
	if top < 0 {
		return image.Rectangle{}
	}
	left, right := w, -1
	for y := top; y <= bottom; y++ {
		ra, rb := a.Pix[y*a.Stride:y*a.Stride+w], b.Pix[y*b.Stride:y*b.Stride+w]
		for x := 0; x < left; x++ {
			if ra[x] != rb[x] {
				left = x
				break
			}
		}
		for x := w - 1; x > right; x-- {
			if ra[x] != rb[x] {
				right = x
				break
			}
		}
	}
	return image.Rect(left, top, right+1, bottom+1)
}
