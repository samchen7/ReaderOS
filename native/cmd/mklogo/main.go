// mklogo: crops the ink of a logo image, scales it to a target width and
// centres it on a white 8-bit gray canvas.
//
// usage: go run main.go SRC DST CANVAS_W CANVAS_H LOGO_W
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"strconv"
)

func main() {
	if len(os.Args) != 6 {
		fmt.Fprintln(os.Stderr, "usage: mklogo SRC DST CANVAS_W CANVAS_H LOGO_W")
		os.Exit(2)
	}
	cw, _ := strconv.Atoi(os.Args[3])
	ch, _ := strconv.Atoi(os.Args[4])
	lw, _ := strconv.Atoi(os.Args[5])

	f, err := os.Open(os.Args[1])
	check(err)
	src, _, err := image.Decode(f)
	check(err)
	f.Close()

	// Flatten on white, to gray in [0,1] (1 = white).
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	g := make([]float64, w*h)
	minX, minY, maxX, maxY := w, h, -1, -1
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, gg, bb, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			af := float64(a) / 65535
			// RGBA() is alpha-premultiplied: add the white that shows through.
			lum := (0.299*float64(r)+0.587*float64(gg)+0.114*float64(bb))/65535 + (1 - af)
			if lum > 1 {
				lum = 1
			}
			g[y*w+x] = lum
			if lum < 0.75 {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < 0 {
		check(fmt.Errorf("no ink found"))
	}
	// One pixel of margin keeps the anti-aliased edge of the strokes.
	minX, minY = max(minX-1, 0), max(minY-1, 0)
	maxX, maxY = min(maxX+1, w-1), min(maxY+1, h-1)
	bw, bh := maxX-minX+1, maxY-minY+1
	scale := float64(lw) / float64(bw)
	lh := int(math.Round(float64(bh) * scale))
	fmt.Printf("source %dx%d, ink box %d,%d %dx%d, scale %.4f, logo %dx%d\n", w, h, minX, minY, bw, bh, scale, lw, lh)

	at := func(x, y int) float64 {
		x = min(max(x, minX), maxX)
		y = min(max(y, minY), maxY)
		return g[y*w+x]
	}
	// Bicubic (Catmull-Rom) resampling; when shrinking, the kernel is widened
	// so that it also low-pass filters.
	kern := func(t float64) float64 {
		t = math.Abs(t)
		switch {
		case t < 1:
			return 1.5*t*t*t - 2.5*t*t + 1
		case t < 2:
			return -0.5*t*t*t + 2.5*t*t - 4*t + 2
		}
		return 0
	}
	stretch := math.Max(1, 1/scale)
	sample := func(fx, fy float64) float64 {
		r := int(math.Ceil(2 * stretch))
		x0, y0 := int(math.Floor(fx)), int(math.Floor(fy))
		var sum, wsum float64
		for j := y0 - r; j <= y0+r; j++ {
			wy := kern((fy - float64(j)) / stretch)
			if wy == 0 {
				continue
			}
			for i := x0 - r; i <= x0+r; i++ {
				wx := kern((fx - float64(i)) / stretch)
				if wx == 0 {
					continue
				}
				sum += wx * wy * at(i, j)
				wsum += wx * wy
			}
		}
		return sum / wsum
	}

	dst := image.NewGray(image.Rect(0, 0, cw, ch))
	for i := range dst.Pix {
		dst.Pix[i] = 255
	}
	ox, oy := (cw-lw)/2, (ch-lh)/2
	for y := 0; y < lh; y++ {
		for x := 0; x < lw; x++ {
			fx := float64(minX) + (float64(x)+0.5)/scale - 0.5
			fy := float64(minY) + (float64(y)+0.5)/scale - 0.5
			v := sample(fx, fy)
			// A little contrast so that the strokes are solid black on e-ink.
			v = (v - 0.12) / (0.88 - 0.12)
			v = math.Min(1, math.Max(0, v))
			dst.SetGray(ox+x, oy+y, color.Gray{Y: uint8(math.Round(v * 255))})
		}
	}
	fmt.Printf("canvas %dx%d, logo at %d,%d\n", cw, ch, ox, oy)
	out, err := os.Create(os.Args[2])
	check(err)
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	check(enc.Encode(out, dst))
	check(out.Close())
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "mklogo:", err)
		os.Exit(1)
	}
}
