// Package fixture copies the sample library of the project into the Books
// folder of a simulated device, sorted into folders the way a user sorts
// files on a computer. It is used by the tests and by the browser preview.
package fixture

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png" // the sample pictures are PNG and JPEG
	"os"
	"path/filepath"
	"strings"

	"readeros/internal/vault"
)

// Seed copies the sample PDFs of fixtures/books into books: piano scores go
// into Scores, everything else into the Books folder itself. With extras,
// the sample copybooks (fixtures/copybooks) and cover pictures
// (fixtures/covers) are copied into Copybooks and Gallery as well.
func Seed(books, fixtures string, extras bool) error {
	ents, err := os.ReadDir(filepath.Join(fixtures, "books"))
	if err != nil {
		return err
	}
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(name), ".pdf") {
			continue
		}
		dir := books
		if IsScore(name) {
			dir = filepath.Join(books, "Scores")
		}
		if err := copyFile(filepath.Join(fixtures, "books", name), filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	if !extras {
		return nil
	}
	for from, to := range map[string]string{"copybooks": "Copybooks", "covers": "Gallery", "go": "Go"} {
		ents, err := os.ReadDir(filepath.Join(fixtures, from))
		if os.IsNotExist(err) && from == "go" {
			continue
		}
		if err != nil {
			return err
		}
		for _, e := range ents {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if err := copyFile(filepath.Join(fixtures, from, e.Name()), filepath.Join(books, to, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// IsScore reports whether a sample file is one of the piano scores.
func IsScore(name string) bool {
	return strings.Contains(name, "钢琴谱") || strings.Contains(name, "Piano Score")
}

func copyFile(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	return os.WriteFile(to, data, 0o644)
}

// DemoPassword opens the locked folder of the sample gallery (SeedGallery).
// It is a sample like the books: nothing of a real device is behind it.
const DemoPassword = "readeros-demo"

// The folders SeedGallery makes inside the Gallery folder.
const (
	GalleryPlain  = "1_旅行"
	GalleryLocked = "2_私人"
)

// SeedGallery gives the sample gallery two folders: a plain one, and a
// locked one that DemoPassword opens. iter is how much work a guess at the
// password takes (vault.DefaultIter on a device; the tests take less).
func SeedGallery(books, fixtures string, iter int) error {
	ents, err := os.ReadDir(filepath.Join(fixtures, "covers"))
	if err != nil {
		return err
	}
	var pics []string
	for _, e := range ents {
		if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			pics = append(pics, filepath.Join(fixtures, "covers", e.Name()))
		}
	}
	if len(pics) == 0 {
		return fmt.Errorf("no sample pictures in %s", filepath.Join(fixtures, "covers"))
	}
	gal := filepath.Join(books, "Gallery")
	for i, p := range pics {
		name := fmt.Sprintf("%02d_海边 %d%s", len(pics)-i, i+1, strings.ToLower(filepath.Ext(p)))
		if err := copyFile(p, filepath.Join(gal, GalleryPlain, name)); err != nil {
			return err
		}
	}
	names := []string{"家书.jpg", "旧照片.png", "手稿.jpg"}
	var locked []LockedSample
	for i, name := range names {
		locked = append(locked, LockedSample{Name: name, File: pics[i%len(pics)]})
	}
	return LockFolder(filepath.Join(gal, GalleryLocked), DemoPassword, iter, locked)
}

// LockedSample is one picture for LockFolder: the file it is made from and
// the name it has inside the locked folder.
type LockedSample struct{ Name, File string }

// LockFolder makes dir a locked folder of the gallery, as the dashboard on
// the computer makes one: a vault.json, and one sealed file for every
// picture, numbered in the order given.
func LockFolder(dir, password string, iter int, pictures []LockedSample) error {
	h, key, err := vault.Create(password, iter)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, vault.HeaderName), h.Bytes(), 0o644); err != nil {
		return err
	}
	for i, p := range pictures {
		original, err := os.ReadFile(p.File)
		if err != nil {
			return err
		}
		img, _, err := image.Decode(bytes.NewReader(original))
		if err != nil {
			return fmt.Errorf("%s: %w", p.File, err)
		}
		thumb, err := grayJPEG(img, 432, 576, true)
		if err != nil {
			return err
		}
		screen, err := grayJPEG(img, 1264, 1680, false)
		if err != nil {
			return err
		}
		data, err := vault.Seal(key, vault.Info{Name: p.Name, Size: int64(len(original))}, thumb, screen, original)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%02d_%s", i+1, vault.NewName())), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// grayJPEG scales a picture into w x h as a gray JPEG: filling the shape and
// keeping the middle (fill), or as large as fits.
func grayJPEG(src image.Image, w, h int, fill bool) ([]byte, error) {
	b := src.Bounds()
	sw, sh := float64(b.Dx()), float64(b.Dy())
	scale := min(float64(w)/sw, float64(h)/sh)
	if fill {
		scale = max(float64(w)/sw, float64(h)/sh)
	} else {
		w, h = max(1, int(sw*scale)), max(1, int(sh*scale))
	}
	out := image.NewGray(image.Rect(0, 0, w, h))
	// the part of the picture that is shown, around its middle
	x0, y0 := (sw-float64(w)/scale)/2, (sh-float64(h)/scale)/2
	for y := 0; y < h; y++ {
		sy := min(b.Max.Y-1, b.Min.Y+int(y0+(float64(y)+0.5)/scale))
		for x := 0; x < w; x++ {
			sx := min(b.Max.X-1, b.Min.X+int(x0+(float64(x)+0.5)/scale))
			r, g, bl, _ := src.At(sx, sy).RGBA()
			out.Pix[y*out.Stride+x] = uint8((299*r + 587*g + 114*bl) / 1000 >> 8)
		}
	}
	var buf bytes.Buffer
	err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 88})
	return buf.Bytes(), err
}
