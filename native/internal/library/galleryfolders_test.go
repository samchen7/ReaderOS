package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"readeros/internal/core"
	"readeros/internal/fixture"
	"readeros/internal/vault"
)

// files lists every file below dir, by its path inside dir.
func files(t testing.TB, dir string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out[filepath.ToSlash(rel)] = true
		}
		return nil
	})
	return out
}

// The gallery as it comes from the computer: pictures in folders inside
// folders, numbers in front of folders and files, and a locked folder.
func TestGalleryFoldersAndALockedFolder(t *testing.T) {
	if core.VaultFile != vault.HeaderName || core.LockedPictureExt != vault.Ext {
		t.Fatal("core and vault do not agree about the files of a locked folder")
	}
	l, dir := newLib(t, false)
	books := filepath.Join(dir, "Books")
	fx := filepath.Join(repoRoot(t), "fixtures")
	jpg, err := os.ReadFile(filepath.Join(fx, "covers", "The Lighthouse Ledger.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	gal := filepath.Join(books, "05_图库")
	for i, n := range []string{"loose.jpg", "2_旅行/b.jpg", "2_旅行/02_z_last.jpg", "2_旅行/01_first.jpg", "2_旅行/日本/kyoto.jpg", "10_其他/x.jpg", "1_家人/孩子/a.jpg"} {
		write(t, filepath.Join(gal, filepath.FromSlash(n)), append(append([]byte{}, jpg...), byte(i)), time.Hour)
	}
	sample := filepath.Join(fx, "covers", "The Lighthouse Ledger.jpg")
	locked := filepath.Join(gal, "1_家人", "3_私人")
	if err := fixture.LockFolder(locked, "fixture-password", 2000, []fixture.LockedSample{{Name: "信_一.jpg", File: sample}, {Name: "照片.jpg", File: sample}}); err != nil {
		t.Fatal(err)
	}
	// what must not show: a plain picture and a folder inside the locked folder
	write(t, filepath.Join(locked, "plain.jpg"), jpg, time.Hour)
	write(t, filepath.Join(locked, "deeper", "y.jpg"), jpg, time.Hour)
	if err := fixture.LockFolder(filepath.Join(gal, "空的"), "fixture-password", 2000, nil); err != nil {
		t.Fatal(err)
	}
	l.Scan("t")

	describe := func(g GalleryList) string {
		var out []string
		for _, d := range g.Dirs {
			s := d.Label + "=" + string(rune('0'+d.Count)) + "/" + string(rune('0'+d.Plain))
			if d.Locked {
				s += "🔒"
			}
			out = append(out, s)
		}
		for _, p := range g.Pictures {
			out = append(out, p.Name)
		}
		return strings.Join(out, " | ")
	}
	top := l.GalleryFolder("")
	if got := describe(top); got != "家人=3/1 | 旅行=4/4 | 其他=1/1 | 空的=0/0🔒 | loose" {
		t.Fatalf("the gallery: %s", got)
	}
	if top.Locked || len(l.Gallery()) != 7 {
		t.Fatalf("the gallery itself: locked %v, %d plain pictures", top.Locked, len(l.Gallery()))
	}
	if got := describe(l.GalleryFolder("2_旅行")); got != "日本=1/1 | first | z last | b" {
		t.Fatalf("a folder with numbered pictures: %s", got)
	}
	family := l.GalleryFolder("1_家人")
	if got := describe(family); got != "私人=2/0🔒 | 孩子=1/1" {
		t.Fatalf("a folder with a locked folder in it: %s", got)
	}
	inside := l.GalleryFolder(family.Dirs[0].Path)
	if !inside.Locked || inside.Count != 2 || len(inside.Dirs)+len(inside.Pictures) != 0 {
		t.Fatalf("the locked folder without its key: %+v", inside)
	}
	for _, c := range l.List() {
		t.Errorf("a file of the gallery is a book: %s", c.File)
	}

	// the password
	before := files(t, dir)
	if _, err := l.OpenLocked(family.Dirs[0].Path, "fixture-passwore"); err == nil || !strings.Contains(err.Error(), "密码不正确") {
		t.Fatalf("a wrong password: %v", err)
	}
	if _, err := l.OpenLocked("2_旅行", "fixture-password"); err == nil {
		t.Fatal("a folder that is not locked was opened with a password")
	}
	key, err := l.OpenLocked(family.Dirs[0].Path, "fixture-password")
	if err != nil {
		t.Fatal(err)
	}
	pics := l.LockedPictures(family.Dirs[0].Path, key)
	if len(pics) != 2 || pics[0].Name != "信 一" || pics[1].Name != "照片" || !pics[0].OK {
		t.Fatalf("the pictures of the locked folder: %+v", pics)
	}
	thumb, screen := l.LockedImage(pics[0].Rel, key, LockedThumb), l.LockedImage(pics[0].Rel, key, LockedScreen)
	if thumb == nil || thumb.Rect.Dx() != CoverW || thumb.Rect.Dy() != CoverH {
		t.Fatalf("thumb: %v", thumb)
	}
	if screen == nil || screen.Rect.Dx() > 1264 || screen.Rect.Dy() > 1680 || (screen.Rect.Dx() != 1264 && screen.Rect.Dy() != 1680) {
		t.Fatalf("screen picture: %v", screen)
	}
	if l.LockedImage(pics[0].Rel, key, vault.Original) != nil || l.LockedImage("05_图库/loose.jpg", key, LockedThumb) != nil {
		t.Fatal("the device opened what it never shows")
	}
	// another key shows that pictures are there, and nothing of them
	var wrong VaultKey
	if got := l.LockedPictures(family.Dirs[0].Path, wrong); len(got) != 2 || got[0].OK || got[0].Name != "" || l.LockedImage(got[0].Rel, wrong, LockedThumb) != nil {
		t.Fatalf("with another key: %+v", got)
	}
	// looking at a locked folder leaves nothing on the storage
	l.Scan("t")
	after := files(t, dir)
	for f := range after {
		if !before[f] {
			t.Errorf("looking at a locked folder wrote %s", f)
		}
	}
	for f := range files(t, filepath.Join(dir, "cache")) {
		if data, _ := os.ReadFile(filepath.Join(dir, "cache", f)); strings.Contains(string(data), "照片") {
			t.Errorf("the cache names a locked picture: %s", f)
		}
	}

	// a plain picture is drawn as large as fits
	img, err := l.GalleryPicture("05_图库/loose.jpg", 1264, 1500)
	if err != nil || img.Rect.Dx() > 1264 || img.Rect.Dy() > 1500 || img.Rect.Dy() < 1400 {
		t.Fatalf("a plain picture for the screen: %v %v", img, err)
	}
	if _, err := l.GalleryPicture(pics[0].Rel, 1264, 1500); err == nil {
		t.Fatal("a locked picture was drawn without its key")
	}

	// removing a locked picture removes its file, and only that
	if err := l.DeletePicture(pics[0].Rel); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(books, filepath.FromSlash(pics[0].Rel))); !os.IsNotExist(err) {
		t.Fatalf("the file of a removed locked picture: %v", err)
	}
	if got := l.LockedPictures(family.Dirs[0].Path, key); len(got) != 1 || got[0].Name != "照片" {
		t.Fatalf("after removing one: %+v", got)
	}
	if err := l.DeletePicture("05_图库/1_家人/3_私人/vault.json"); err == nil {
		t.Fatal("the header of a locked folder was removed as a picture")
	}
	if err := l.DeletePicture("05_图库/1_家人/3_私人/nothing.rosp"); err == nil {
		t.Fatal("a picture that is not there was removed")
	}
	l.Scan("t")
	if got := describe(l.GalleryFolder("1_家人")); got != "私人=1/0🔒 | 孩子=1/1" {
		t.Fatalf("after removing a locked picture: %s", got)
	}
}

// TestALockedFolderOfTheDashboard opens a locked folder that the dashboard on
// the computer wrote (fixtures/locked-folder), not one made by a helper of
// these tests: the two programs have to agree about every byte of it.
func TestALockedFolderOfTheDashboard(t *testing.T) {
	l, dir := newLib(t, false)
	from := filepath.Join(repoRoot(t), "fixtures", "locked-folder")
	ents, err := os.ReadDir(from)
	if err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(dir, "Books", "05_图库", "2_私人")
	for _, e := range ents {
		if name := e.Name(); name == vault.HeaderName || strings.HasSuffix(name, vault.Ext) {
			data, err := os.ReadFile(filepath.Join(from, name))
			if err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(to, name), data, time.Hour)
		}
	}
	l.Scan("t")
	top := l.GalleryFolder("")
	if len(top.Dirs) != 1 || !top.Dirs[0].Locked || top.Dirs[0].Count != 2 || top.Dirs[0].Label != "私人" {
		t.Fatalf("the gallery: %+v", top)
	}
	if _, err := l.OpenLocked(top.Dirs[0].Path, "fixture-passwore"); err == nil {
		t.Fatal("a wrong password opened the folder")
	}
	key, err := l.OpenLocked(top.Dirs[0].Path, "fixture-password")
	if err != nil {
		t.Fatal(err)
	}
	pics := l.LockedPictures(top.Dirs[0].Path, key)
	if len(pics) != 2 || pics[0].Name != "The Lighthouse Ledger" || pics[1].Name != "纸上的光 - 林默" || !pics[0].OK || !pics[1].OK {
		t.Fatalf("the pictures: %+v", pics)
	}
	for _, p := range pics {
		thumb, screen := l.LockedImage(p.Rel, key, LockedThumb), l.LockedImage(p.Rel, key, LockedScreen)
		if thumb == nil || thumb.Rect.Dx() != CoverW || thumb.Rect.Dy() != CoverH {
			t.Fatalf("%s: small picture %v", p.Name, thumb)
		}
		if screen == nil || screen.Rect.Dx() > 1264 || screen.Rect.Dy() > 1680 {
			t.Fatalf("%s: picture for the screen %v", p.Name, screen)
		}
		// not an even gray: the picture is really there
		lo, hi := uint8(255), uint8(0)
		for _, v := range screen.Pix {
			lo, hi = min(lo, v), max(hi, v)
		}
		if hi-lo < 100 {
			t.Fatalf("%s: the picture for the screen is flat (%d..%d)", p.Name, lo, hi)
		}
	}
}
