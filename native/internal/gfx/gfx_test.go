package gfx

import (
	"image"
	"testing"
)

func TestTextDrawsLatinAndCJK(t *testing.T) {
	c := New(400, 100)
	w := c.Text(10, 60, "ReaderOS 书库", 32, Black)
	if w < 150 || w > 300 {
		t.Fatalf("width %d", w)
	}
	dark := 0
	for _, p := range c.Pix {
		if p < 128 {
			dark++
		}
	}
	if dark < 400 {
		t.Fatalf("too few dark pixels: %d", dark)
	}
	if TextWidth("书", 32) < 24 {
		t.Fatal("CJK glyph missing from the embedded font")
	}
}

func TestWrapAndEllipsize(t *testing.T) {
	lines := Wrap("这是一段需要换行的中文文本，用来检查断行。", 24, 120, 0)
	if len(lines) < 3 {
		t.Fatalf("lines: %v", lines)
	}
	for _, l := range lines {
		if TextWidth(l, 24) > 120 {
			t.Fatalf("line too wide: %q", l)
		}
	}
	lines = Wrap("the quick brown fox jumps over the lazy dog", 24, 150, 2)
	if len(lines) != 2 || TextWidth(lines[1], 24) > 150 {
		t.Fatalf("lines: %q", lines)
	}
	if s := Ellipsize("a very long title that cannot fit", 24, 100); TextWidth(s, 24) > 100 || s == "" {
		t.Fatalf("ellipsize: %q", s)
	}
}

func TestDiffRect(t *testing.T) {
	a, b := New(100, 80), New(100, 80)
	if !DiffRect(a.Gray, b.Gray).Empty() {
		t.Fatal("identical images differ")
	}
	b.Fill(image.Rect(10, 20, 30, 25), Black)
	b.Fill(image.Rect(60, 70, 61, 71), Black)
	if r := DiffRect(a.Gray, b.Gray); r != image.Rect(10, 20, 61, 71) {
		t.Fatalf("diff %v", r)
	}
}

func TestLineAndScale(t *testing.T) {
	c := New(100, 100)
	r := c.Line(10, 10, 90, 90, 4, Black)
	if c.GrayAt(50, 50).Y != 0 || c.GrayAt(90, 10).Y != 255 {
		t.Fatal("line not drawn where expected")
	}
	if r.Min.X > 8 || r.Max.X < 92 {
		t.Fatalf("bounds %v", r)
	}
	s := Scale(c.Gray, 50, 50)
	if s.GrayAt(25, 25).Y > 200 {
		t.Fatal("scaled image lost the line")
	}
}

func TestRoundedRectangles(t *testing.T) {
	c := New(200, 120)
	r := image.Rect(20, 20, 180, 100)
	c.RoundFill(r, 20, Black)
	at := func(x, y int) uint8 { return c.Pix[c.PixOffset(x, y)] }
	if at(20, 20) != White || at(179, 99) != White {
		t.Fatalf("corner tips must stay clear: %d %d", at(20, 20), at(179, 99))
	}
	if at(100, 20) != Black || at(20, 60) != Black || at(100, 60) != Black || at(27, 27) != Black {
		t.Fatal("edges and inside must be filled")
	}
	gray := 0
	for _, v := range c.Pix {
		if v != White && v != Black {
			gray++
		}
	}
	if gray == 0 || gray > 200 {
		t.Fatalf("anti-aliased corner pixels: %d", gray)
	}

	c = New(200, 120)
	c.RoundBox(r, 20, 2, Black)
	if at(100, 20) != Black || at(100, 21) != Black || at(100, 22) != White || at(100, 60) != White {
		t.Fatal("outline must be two pixels thick and hollow")
	}
	if at(20, 20) != White || at(21, 60) != Black || at(178, 60) != Black || at(100, 99) != Black {
		t.Fatal("outline edges")
	}
	// every row and column that crosses the box meets the line: no gaps in the arcs
	for y := r.Min.Y; y < r.Max.Y; y++ {
		dark := 0
		for x := 0; x < 100; x++ {
			if at(x, y) < 0x80 {
				dark++
			}
		}
		if dark == 0 {
			t.Fatalf("gap in the left side of the outline at y=%d", y)
		}
	}

	c = New(200, 120)
	c.Fill(r, Black)
	c.RoundClip(r, 20, White)
	if at(20, 20) != White || at(27, 27) != Black || at(100, 20) != Black {
		t.Fatal("clip must clear the corner tips only")
	}
	// a radius larger than the box is cut down, a tiny one falls back to a plain box
	c.RoundFill(image.Rect(0, 0, 30, 10), 50, Black)
	c.RoundBox(image.Rect(0, 0, 3, 3), 1, 1, Black)
}
