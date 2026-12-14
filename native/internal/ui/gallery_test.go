package ui

import (
	"bytes"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"readeros/internal/fixture"
	"readeros/internal/hal"
)

// galleryPassword locks the folders of these tests. They are made the way
// the dashboard on the computer makes them, with little work per guess.
const galleryPassword = "fixture-password"

// seedGalleryFolders gives the gallery of the harness a plain folder with a
// folder of its own, two folders locked with galleryPassword, and one locked
// with another password.
func seedGalleryFolders(t *testing.T, h *harness) (gal string) {
	t.Helper()
	gal = filepath.Join(h.dir, "Books", "Gallery")
	covers := filepath.Join(repoRoot(t), "fixtures", "covers")
	jpg, png := filepath.Join(covers, "The Lighthouse Ledger.jpg"), filepath.Join(covers, "纸上的光 - 林默.png")
	put := func(from, to string) {
		data, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(jpg, filepath.Join(gal, "1_旅行", "02_海边.jpg"))
	put(png, filepath.Join(gal, "1_旅行", "01_灯塔.png"))
	put(jpg, filepath.Join(gal, "1_旅行", "山里", "小路.jpg"))
	lock := func(name, password string, pictures ...fixture.LockedSample) {
		if err := fixture.LockFolder(filepath.Join(gal, name), password, 2000, pictures); err != nil {
			t.Fatal(err)
		}
	}
	lock("2_私人", galleryPassword, fixture.LockedSample{Name: "家书.jpg", File: jpg}, fixture.LockedSample{Name: "旧照片.png", File: png}, fixture.LockedSample{Name: "手稿.jpg", File: jpg})
	lock("3_信件", galleryPassword, fixture.LockedSample{Name: "来信.jpg", File: jpg})
	lock("4_别的", "another-secret", fixture.LockedSample{Name: "草稿.png", File: png})
	h.lib.Scan("test")
	h.settle()
	return gal
}

// filesBelow lists the files below the directories, with their sizes.
func filesBelow(t *testing.T, dirs ...string) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if info, err := d.Info(); err == nil {
					out[p] = info.Size()
				}
			}
			return nil
		})
	}
	return out
}

// lockedHits returns the pictures of the locked folder on the screen: the
// ids of their tiles, from left to right.
func lockedHits(h *harness) []string {
	var ids []string
	hits := h.app.Hits()
	for id := range hits {
		if strings.HasPrefix(id, "gallery:") && strings.HasSuffix(id, ".rosp") {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := hits[ids[i]], hits[ids[j]]
		return a[1] < b[1] || a[1] == b[1] && a[0] < b[0]
	})
	return ids
}

// unlockWith types a password into the prompt of a locked folder.
func unlockWith(h *harness, password string) {
	h.t.Helper()
	h.want(h.state().Overlay == "gallery-pass", "the password is asked for: %+v", h.state())
	h.typeText("gallery-pass", password)
	h.tap("gallery-pass:key:submit")
	h.settle()
}

// TestGalleryFolders: the gallery of the settings shows its folders first,
// a tap goes into one, the back control and the Back key lead out again.
func TestGalleryFolders(t *testing.T) {
	h := newHarness(t, hopts{extras: true})
	seedGalleryFolders(t, h)
	h.tap("tab:settings")
	h.tap("settings:gallery")
	g := &h.app.set.gallery
	hits := h.app.Hits()
	for _, id := range []string{"gallery:dir:1_旅行", "gallery:dir:2_私人", "gallery:dir:3_信件", "gallery:dir:4_别的", "gallery:The Lighthouse Ledger.jpg", "gallery:纸上的光 - 林默.png"} {
		_, ok := hits[id]
		h.want(ok, "%s is not in the gallery: %v", id, keys(hits))
	}
	h.want(!h.has("gallery:up") && !h.has("gallery:lock"), "the gallery itself has nothing above it")
	h.want(hits["gallery:dir:1_旅行"][0] < hits["gallery:dir:2_私人"][0] && hits["gallery:dir:4_别的"][1] == hits["gallery:dir:1_旅行"][1] &&
		hits["gallery:The Lighthouse Ledger.jpg"][1] > hits["gallery:dir:1_旅行"][1], "folders first, in the order of their numbers: %v", hits)
	h.shot("gallery-folders")

	h.tap("gallery:dir:1_旅行")
	hits = h.app.Hits()
	h.want(g.dir == "1_旅行" && h.has("gallery:up") && !h.has("gallery:lock") && h.has("gallery:dir:山里"), "inside the folder: %+v %v", *g, keys(hits))
	a, b := hits["gallery:01_灯塔.png"], hits["gallery:02_海边.jpg"]
	h.want(a[2] > 0 && b[2] > 0 && a[0] < b[0] && hits["gallery:dir:山里"][0] < a[0], "the folder first, then the pictures by their numbers: %v", hits)
	h.want(!h.has("gallery:The Lighthouse Ledger.jpg"), "the pictures of the gallery itself are not in the folder")
	h.shot("gallery-folder-plain")
	h.tap("gallery:dir:山里")
	h.want(g.dir == "1_旅行/山里" && h.has("gallery:小路.jpg"), "a folder inside a folder: %+v %v", *g, keys(h.app.Hits()))
	h.key(hal.KeyHome)
	h.want(g.dir == "1_旅行" && h.state().View == "settings", "the Back key leads to the folder above: %+v %+v", *g, h.state())
	h.tap("gallery:up")
	h.want(g.dir == "" && h.has("gallery:dir:1_旅行") && h.state().View == "settings", "the back control leads out of the folder: %+v", *g)

	// a picture is looked at: the whole screen, the next and the one before
	h.tap("gallery:dir:1_旅行")
	h.tap("gallery:01_灯塔.png")
	v := h.app.viewer
	h.want(h.state().Overlay == "viewer" && v != nil && !v.locked && v.at == 0 && len(v.items) == 2 && v.img != nil, "the picture is shown: %+v %+v", h.state(), v)
	if v == nil || v.img == nil {
		t.FailNow()
	}
	h.want(v.img.Rect.Dx() <= 1264 && v.img.Rect.Dy() <= 1680-viewerBar && (v.img.Rect.Dx() == 1264 || v.img.Rect.Dy() == 1680-viewerBar), "as large as the screen: %v", v.img.Rect)
	h.shot("gallery-viewer-plain")
	h.tap("viewer:next")
	h.want(v.at == 1 && v.img != nil && !v.loading, "a tap on the right half shows the next: %+v", v)
	h.tap("viewer:next")
	h.want(v.at == 1, "nothing after the last picture: %d", v.at)
	h.key(hal.KeyPrev)
	h.want(v.at == 0, "the page keys turn the pictures: %d", v.at)
	h.key(hal.KeyHome)
	h.want(h.state().Overlay == "" && h.app.viewer == nil && g.dir == "1_旅行", "the Back key closes the picture, the folder stays: %+v %+v", h.state(), *g)

	// a folder whose pictures were all removed with the computer is left
	if err := os.RemoveAll(filepath.Join(h.dir, "Books", "Gallery", "1_旅行")); err != nil {
		t.Fatal(err)
	}
	h.lib.Scan("test")
	h.app.libraryChanged() // what the scan of the interface does when it found a change
	h.settle()
	h.want(g.dir == "" && !h.has("gallery:dir:1_旅行") && h.has("gallery:dir:2_私人"), "a folder that is gone is left: %+v %v", *g, keys(h.app.Hits()))
}

// TestGalleryLockedFolder: a locked folder opens with its password only,
// what is opened stays in memory, and the keys are forgotten when the
// gallery is left, on its lock control, and when the device sleeps.
func TestGalleryLockedFolder(t *testing.T) {
	h := newHarness(t, hopts{extras: true})
	gal := seedGalleryFolders(t, h)
	stored := []string{filepath.Join(h.dir, "data"), filepath.Join(h.dir, "cache"), filepath.Join(h.dir, "hw"), filepath.Join(h.dir, "Exports")}
	h.tap("tab:settings")
	h.tap("settings:gallery")
	h.settle()
	g := &h.app.set.gallery
	before := filesBelow(t, stored...)

	// the wrong password: a message, and the folder stays shut
	h.tap("gallery:dir:2_私人")
	h.shot("gallery-password")
	unlockWith(h, "fixture-passwore")
	h.want(g.dir == "" && h.state().Overlay == "" && h.state().Toast != "" && len(h.app.vault.keys) == 0 && h.app.vault.password == "", "a wrong password: %+v %+v", *g, h.state())
	h.want(len(lockedHits(h)) == 0, "nothing of a locked folder is shown: %v", keys(h.app.Hits()))

	// the right one: the pictures, by the numbers of their files
	h.tap("gallery:dir:2_私人")
	unlockWith(h, galleryPassword)
	pics := lockedHits(h)
	h.want(g.dir == "2_私人" && h.has("gallery:lock") && h.has("gallery:up") && len(pics) == 3, "the locked folder is open: %+v %v", *g, keys(h.app.Hits()))
	if len(pics) != 3 {
		t.FailNow()
	}
	h.want(strings.HasPrefix(pics[0], "gallery:01_") && strings.HasPrefix(pics[2], "gallery:03_"), "in the order of the numbers: %v", pics)
	list := h.app.vault.lists["2_私人"]
	h.want(len(list) == 3 && list[0].Name == "家书" && list[1].Name == "旧照片" && list[2].OK, "the names come out of the files: %+v", list)
	for _, p := range list {
		img := h.app.vault.thumbs[p.Rel]
		h.want(img != nil && img.Rect.Dx() == 432 && img.Rect.Dy() == 576, "the small picture of %s: %v", p.Name, img)
	}
	h.shot("gallery-locked-open")

	// a picture of it, the next, and one removed
	h.tap(pics[0])
	v := h.app.viewer
	h.want(h.state().Overlay == "viewer" && v != nil && v.locked && v.img != nil && len(v.items) == 3, "a locked picture is shown: %+v %+v", h.state(), v)
	if v == nil || v.img == nil {
		t.FailNow()
	}
	h.want(v.img.Rect.Dx() <= 1264 && v.img.Rect.Dy() <= 1680 && v.img.Rect.Dx() > 432, "the large picture: %v", v.img.Rect)
	h.shot("gallery-viewer")
	h.key(hal.KeyNext)
	h.want(v.at == 1 && !v.loading && v.img != nil, "the next picture: %+v", v)
	h.tap("viewer:prev")
	h.want(v.at == 0, "the one before: %d", v.at)
	h.tap("viewer:delete")
	h.want(h.state().Overlay == "picture", "deleting asks first: %+v", h.state())
	h.tap("picture:cancel")
	h.want(h.state().Overlay == "viewer" && len(v.items) == 3, "cancel keeps the picture: %+v", h.state())
	gone := filepath.Join(gal, "2_私人", path.Base(v.items[0].rel))
	h.tap("viewer:delete")
	h.tap("picture:delete")
	h.settle()
	_, err := os.Stat(gone)
	h.want(os.IsNotExist(err) && h.state().Overlay == "viewer" && len(v.items) == 2 && v.at == 0 && v.img != nil && v.items[0].name == "旧照片", "one picture removed, the next is shown: %v %+v", err, v)
	h.tap("viewer:back")
	h.want(h.state().Overlay == "" && len(lockedHits(h)) == 2 && len(h.app.vault.lists["2_私人"]) == 2, "back in the folder, with two pictures: %v", keys(h.app.Hits()))

	// nothing of all that reached the storage
	after := filesBelow(t, stored...)
	for p := range after {
		if _, was := before[p]; !was {
			t.Errorf("a file appeared while a locked folder was looked at: %s", p)
		}
	}
	for p := range after {
		data, _ := os.ReadFile(p)
		for _, secret := range []string{"家书", "旧照片", "手稿", galleryPassword} {
			h.want(!bytes.Contains(data, []byte(secret)), "%s holds %q of a locked folder", p, secret)
		}
	}

	// while the gallery is open, the folder opens again without asking, and
	// so does another one with the same password
	h.key(hal.KeyHome)
	h.want(g.dir == "" && h.state().View == "settings", "the Back key leads out of the locked folder: %+v", *g)
	h.tap("gallery:dir:2_私人")
	h.want(g.dir == "2_私人" && h.state().Overlay == "", "the key is held: %+v %+v", *g, h.state())
	h.tap("gallery:up")
	h.tap("gallery:dir:3_信件")
	h.settle()
	h.want(g.dir == "3_信件" && h.state().Overlay == "" && len(lockedHits(h)) == 1, "the password typed before is tried first: %+v %+v", *g, h.state())
	h.tap("gallery:up")
	// one with another password asks, after the try that did not fit
	h.tap("gallery:dir:4_别的")
	h.settle()
	h.want(g.dir == "", "the password of another folder must not open this one: %+v", *g)
	unlockWith(h, "another-secret")
	h.want(g.dir == "4_别的" && len(lockedHits(h)) == 1 && len(h.app.vault.keys) == 3, "its own password opens it: %+v", *g)

	// the lock control forgets everything
	h.tap("gallery:lock")
	h.want(g.dir == "" && len(h.app.vault.keys) == 0 && h.app.vault.password == "" && len(h.app.vault.thumbs) == 0 && len(h.app.vault.lists) == 0, "locked again: %+v %+v", *g, h.app.vault)
	h.tap("gallery:dir:2_私人")
	h.want(h.state().Overlay == "gallery-pass", "after locking the password is asked for again: %+v", h.state())
	h.key(hal.KeyHome)
	h.want(h.state().Overlay == "" && g.dir == "", "the prompt can be left: %+v", h.state())

	// leaving the gallery forgets, too
	h.tap("gallery:dir:2_私人")
	unlockWith(h, galleryPassword)
	h.want(g.dir == "2_私人" && len(h.app.vault.keys) == 1, "open again: %+v", *g)
	h.tap("settings:" + setDisplay)
	h.want(len(h.app.vault.keys) == 0 && h.app.vault.password == "", "another page of the settings: the keys are gone")
	h.tap("settings:gallery")
	h.want(g.dir == "" && len(lockedHits(h)) == 0, "back in the gallery, the folder is shut: %+v", *g)
	h.tap("gallery:dir:2_私人")
	unlockWith(h, galleryPassword)
	h.tap("tab:library")
	h.want(h.state().View == "library" && len(h.app.vault.keys) == 0 && h.app.vault.password == "", "another view: the keys are gone")
	h.tap("tab:settings")
	h.want(g.dir == "" && h.app.set.group == setGallery, "back in the settings, the folder is shut: %+v", *g)

	// and so does going to sleep, with a locked picture on the screen
	h.tap("gallery:dir:2_私人")
	unlockWith(h, galleryPassword)
	h.tap(lockedHits(h)[0])
	h.want(h.state().Overlay == "viewer" && h.app.viewer != nil && h.app.viewer.img != nil, "a locked picture is on the screen: %+v", h.state())
	h.key(hal.KeyPower)
	h.want(h.state().Asleep && h.app.viewer == nil && len(h.app.vault.keys) == 0 && h.app.vault.password == "" && len(h.app.vault.thumbs) == 0, "asleep: nothing of the locked folder is kept: %+v", h.app.vault)
	h.wakeUp()
	h.want(!h.state().Asleep && h.state().Overlay == "" && g.dir == "" && len(lockedHits(h)) == 0 && h.has("gallery:dir:2_私人"), "after waking the folder is shut: %+v %+v", h.state(), *g)
	h.tap("gallery:dir:2_私人")
	h.want(h.state().Overlay == "gallery-pass", "and asks for its password: %+v", h.state())
	h.key(hal.KeyHome)

	// what is on the storage is what the computer put there, less one picture
	left := filesBelow(t, filepath.Join(gal, "2_私人"))
	h.want(len(left) == 3, "the locked folder holds its header and two pictures: %v", left)
}

// TestCoverPickerFolders: the cover of a book is chosen from the folders of
// the gallery, too. The locked ones are not offered there.
func TestCoverPickerFolders(t *testing.T) {
	h := newHarness(t, hopts{extras: true})
	seedGalleryFolders(t, h)
	none := h.bookID("旧年历")
	h.tap("book:" + none)
	h.tap("detail:cover")
	h.tap("cover:gallery")
	g := &h.app.det.gallery
	hits := h.app.Hits()
	h.want(h.app.det.picking && h.has("picker:dir:1_旅行") && h.has("picker:The Lighthouse Ledger.jpg"), "the gallery to choose from: %v", keys(hits))
	for id := range hits {
		h.want(!strings.Contains(id, "私人") && !strings.Contains(id, "信件") && !strings.Contains(id, "别的") && !strings.HasSuffix(id, ".rosp"), "a locked folder is offered as a cover: %s", id)
	}
	h.shot("cover-picker-folders")
	h.tap("picker:dir:1_旅行")
	h.want(g.dir == "1_旅行" && h.has("picker:01_灯塔.png") && h.has("picker:dir:山里"), "inside a folder of the picker: %+v %v", *g, keys(h.app.Hits()))
	h.key(hal.KeyHome)
	h.want(g.dir == "" && h.app.det.picking && h.state().View == "detail", "the Back key leads to the gallery: %+v", *g)
	h.tap("picker:dir:1_旅行")
	h.tap("picker:back")
	h.want(g.dir == "" && h.app.det.picking, "the back control, too: %+v", *g)
	h.tap("picker:dir:1_旅行")
	h.tap("picker:dir:山里")
	h.tap("picker:小路.jpg")
	h.settle()
	h.want(h.card(none).Cover.Kind == "file" && h.lib.CoverImage(none) != nil && h.state().View == "detail" && !h.app.det.picking, "a cover from a folder of the gallery: %+v", h.card(none).Cover)
	h.tap("detail:cover")
	h.tap("cover:gallery")
	h.want(g.dir == "" && h.has("picker:dir:1_旅行"), "the picker starts in the gallery itself: %+v", *g)
	h.key(hal.KeyHome)
	h.want(!h.app.det.picking && h.state().View == "detail", "back from choosing: %+v", h.state())
}
