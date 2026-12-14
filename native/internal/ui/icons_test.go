package ui

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"readeros/internal/gfx"
)

// iconNames are the icons of the bars.
var iconNames = []string{"back", "forward", "first", "last", "back10", "forward10", "close", "check", "plus", "bookmark", "pen", "search",
	"dict", "goto", "rotate", "light", "zoom", "undo", "trash", "history", "text", "eraser", "highlight", "highlight-note", "folder", "lock",
	"sections", "more", "dot-s", "dot-m", "dot-l", "numbers", "up", "down"}

// TestIconsStayInTheirBox draws every icon as a button of the reader's bar
// does and checks that it leaves ink, and none outside its box. With
// READEROS_SHOTS set the icons are saved as one picture.
func TestIconsStayInTheirBox(t *testing.T) {
	names := iconNames
	if extra := os.Getenv("READEROS_ICONS"); extra != "" {
		names = append(append([]string{}, names...), filepath.SplitList(extra)...)
	}
	const cell, box, cols = 120, 64, 8
	rows := (len(names) + cols - 1) / cols
	c := gfx.New(cols*cell, rows*cell)
	c.Clear(gfx.White)
	for i, name := range names {
		origin := image.Pt((i%cols)*cell, (i/cols)*cell)
		r := image.Rect(0, 0, box, box).Add(origin).Add(image.Pt((cell-box)/2, (cell-box)/2))
		drawIcon(c, r, name, gfx.Black)
		in, out := 0, 0
		for y := origin.Y; y < origin.Y+cell; y++ {
			for x := origin.X; x < origin.X+cell; x++ {
				if c.Pix[c.PixOffset(x, y)] < 0x80 {
					if image.Pt(x, y).In(r.Inset(-3)) { // half a line may stand over the edge
						in++
					} else {
						out++
					}
				}
			}
		}
		if in == 0 {
			t.Errorf("icon %q draws nothing", name)
		}
		if out > 0 {
			t.Errorf("icon %q leaves its box: %d pixels", name, out)
		}
	}
	if dir := os.Getenv("READEROS_SHOTS"); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		if f, err := os.Create(filepath.Join(dir, "icons.png")); err == nil {
			defer f.Close()
			_ = png.Encode(f, c.Gray)
		}
	}
}
