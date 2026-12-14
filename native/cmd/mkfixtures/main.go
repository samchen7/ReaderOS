// mkfixtures draws the sample copybooks and cover pictures of the project
// (fixtures/copybooks, fixtures/covers). The pictures are made by this
// program alone: nothing is taken from elsewhere.
//
// usage: go run ./cmd/mkfixtures FIXTURES_DIR
package main

import (
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"

	"readeros/internal/gfx"
)

// The opening of the Lantingji Xu (Wang Xizhi, 353), a classic model text.
const model = "永和九年岁在癸丑暮春之初会于会稽山阴之兰亭修禊事也群贤毕至少长咸集此地有崇山峻岭茂林修竹"

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: mkfixtures FIXTURES_DIR")
		os.Exit(2)
	}
	dir := os.Args[1]
	writePNG(filepath.Join(dir, "copybooks", "兰亭序字帖.png"), columns())
	writeJPEG(filepath.Join(dir, "copybooks", "Pangram practice sheet.jpg"), lines())
	writePNG(filepath.Join(dir, "covers", "纸上的光 - 林默.png"), coverLight())
	writeJPEG(filepath.Join(dir, "covers", "The Lighthouse Ledger.jpg"), coverLighthouse())
}

// cell draws one practice square with its guide lines and its character.
func cell(c gfx.Canvas, r image.Rectangle, ch rune) {
	guide := func(x0, y0, x1, y1 int) { c.Line(float64(x0), float64(y0), float64(x1), float64(y1), 1.5, gfx.Light) }
	mx, my := (r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2
	guide(r.Min.X, my, r.Max.X, my)
	guide(mx, r.Min.Y, mx, r.Max.Y)
	guide(r.Min.X, r.Min.Y, r.Max.X, r.Max.Y)
	guide(r.Max.X, r.Min.Y, r.Min.X, r.Max.Y)
	c.Box(r, 3, gfx.Black)
	if ch != 0 {
		c.TextIn(r, string(ch), r.Dx()*7/10, gfx.Black, gfx.Center)
	}
}

// columns is a traditional copybook page: columns read from the top down,
// the first column on the right.
func columns() *image.Gray {
	const w, h, cols, rows, size = 1240, 1754, 6, 8, 190
	c := gfx.New(w, h)
	x0, y0 := (w-cols*size)/2, (h-rows*size)/2+20
	c.TextIn(image.Rect(x0, 30, w-x0, y0-20), "兰亭序 · 楷书练习", 44, gfx.Dark, gfx.Left)
	text := []rune(model)
	for i := 0; i < cols*rows; i++ {
		col, row := cols-1-i/rows, i%rows
		r := image.Rect(x0+col*size, y0+row*size, x0+(col+1)*size, y0+(row+1)*size)
		var ch rune
		if i < len(text) {
			ch = text[i]
		}
		cell(c, r, ch)
	}
	return c.Gray
}

// lines is a practice sheet that is read from left to right: wide rather
// than tall, with ruled lines.
func lines() *image.Gray {
	const w, h = 1754, 1240
	c := gfx.New(w, h)
	c.TextIn(image.Rect(80, 40, w-80, 120), "Handwriting practice", 52, gfx.Dark, gfx.Left)
	rows := []string{
		"The quick brown fox jumps", "over the lazy dog.",
		"Pack my box with five dozen", "liquor jugs.",
		"Sphinx of black quartz,", "judge my vow.",
	}
	y := 170
	for _, s := range rows {
		for _, dy := range []int{0, 56, 112} { // ascender, x-height and base line
			v := gfx.Light
			if dy == 112 {
				v = gfx.Dark
			}
			c.Fill(image.Rect(80, y+dy, w-80, y+dy+2), v)
		}
		c.Text(90, y+110, s, 104, gfx.Black)
		y += 172
	}
	return c.Gray
}

func coverLight() *image.Gray {
	const w, h = 600, 800
	c := gfx.New(w, h)
	c.Fill(c.Rect, gfx.Black)
	for i := 0; i < 9; i++ { // a sheet of paper catching the light
		c.Line(float64(120+i*45), 520, float64(300), 150, 3, gfx.Mid)
	}
	c.Disc(300, 150, 70, gfx.White)
	c.Fill(image.Rect(90, 520, 510, 700), gfx.White)
	c.TextIn(image.Rect(90, 540, 510, 640), "纸上的光", 84, gfx.Black, gfx.Center)
	c.TextIn(image.Rect(90, 640, 510, 690), "林默", 36, gfx.Dark, gfx.Center)
	return c.Gray
}

func coverLighthouse() *image.Gray {
	const w, h = 600, 800
	c := gfx.New(w, h)
	c.Fill(image.Rect(0, 0, w, 520), gfx.Pale)
	c.Fill(image.Rect(0, 520, w, h), gfx.Dark)
	for i := 0; i < 6; i++ { // waves
		c.Fill(image.Rect(0, 560+i*40, w, 564+i*40), gfx.Mid)
	}
	// the tower, with two beams
	c.Line(300, 170, 40, 90, 26, gfx.White)
	c.Line(300, 170, 560, 90, 26, gfx.White)
	c.Fill(image.Rect(262, 200, 338, 540), gfx.Black)
	c.Fill(image.Rect(262, 300, 338, 360), gfx.White)
	c.Fill(image.Rect(262, 420, 338, 480), gfx.White)
	c.Box(image.Rect(262, 200, 338, 540), 4, gfx.Black)
	c.Fill(image.Rect(248, 140, 352, 200), gfx.Black)
	c.Disc(300, 170, 20, gfx.White)
	c.TextIn(image.Rect(30, 600, w-30, 700), "The Lighthouse Ledger", 50, gfx.White, gfx.Center)
	c.TextIn(image.Rect(30, 700, w-30, 760), "Mara Quill", 32, gfx.Pale, gfx.Center)
	return c.Gray
}

func writePNG(path string, img *image.Gray) {
	f, err := os.Create(path)
	check(err)
	check(png.Encode(f, img))
	check(f.Close())
	fmt.Println(path)
}

func writeJPEG(path string, img *image.Gray) {
	f, err := os.Create(path)
	check(err)
	check(jpeg.Encode(f, img, &jpeg.Options{Quality: 88}))
	check(f.Close())
	fmt.Println(path)
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkfixtures:", err)
		os.Exit(1)
	}
}
