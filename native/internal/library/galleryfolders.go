package library

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"readeros/internal/core"
	"readeros/internal/pdf"
	"readeros/internal/vault"
)

// The gallery has folders, like the shelves: the folders the user made
// inside the Gallery folder on the computer, at any depth, in the order of
// their numbers ("2_旅行") and without them.
//
// A folder that holds a vault.json is a locked folder (see the vault
// package). Its pictures are files that only the password of the folder
// opens: on the device, and on the computer they came from. The device
// shows that such a folder is there and how many pictures it holds, and
// nothing else until the password is typed. What is opened then lives in
// memory only: no prepared copy in the cache, no name in the log. A locked
// folder has no folders of its own, and a plain picture that lies in one is
// not shown.

// VaultKey is the key of a locked folder, as the password opened it. It is
// kept by whoever shows the folder, and never stored.
type VaultKey = vault.Key

// The parts of a locked picture that the device shows.
const (
	LockedThumb  = vault.Thumb  // in the shape of a cover
	LockedScreen = vault.Screen // fitting the screen
)

// lockedFile is one picture file of a locked folder.
type lockedFile struct {
	rel string // path inside the Books folder
	dir string // the locked folder, as a path inside the gallery
}

// GalleryDir is a folder inside a folder of the gallery.
type GalleryDir struct {
	Name   string // as on the storage: a part of the path
	Label  string // as shown
	Path   string // inside the gallery: what GalleryFolder takes
	Count  int    // pictures in it, at any depth
	Plain  int    // those of them that are not in a locked folder
	Locked bool
}

// GalleryList is what one folder of the gallery holds: folders first, each
// list in the order of the names on the storage.
type GalleryList struct {
	Dirs     []GalleryDir
	Pictures []Picture // of a folder that is not locked
	// Locked: the folder is a locked one. Its Count pictures are listed by
	// LockedPictures, with the key of the folder.
	Locked bool
	Count  int
}

// LockedPicture is one picture of a locked folder, as its key shows it.
type LockedPicture struct {
	Rel  string // the path of its file inside the Books folder
	Name string // as shown; "" when the file cannot be read
	OK   bool
}

// galleryParts is the path of a file below the gallery folder.
func galleryParts(rel string) []string { return strings.Split(rel, "/")[1:] }

// buildLocked remembers the locked folders of the gallery and their picture
// files. It returns the plain pictures that are shown (those in a locked
// folder are not), and whether anything about the locked folders changed.
func (l *Library) buildLocked(covers, vaults, sealed []walkEntry) (plain []walkEntry, changed bool) {
	dirs := map[string]string{} // path inside the Books folder -> path inside the gallery
	found := map[string]string{}
	for _, e := range vaults {
		rel := path.Dir(e.rel)
		g := strings.Join(galleryParts(rel), "/")
		if _, twice := found[g]; !twice { // sorted by path: the first of two gallery folders wins
			found[g], dirs[rel] = rel, g
		}
	}
	inLocked := func(rel string) bool {
		for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
			if _, ok := dirs[dir]; ok {
				return true
			}
		}
		return false
	}
	for _, e := range covers {
		if !inLocked(e.rel) {
			plain = append(plain, e)
		}
	}
	var files []lockedFile
	for _, e := range sealed { // sorted by path
		if g, ok := dirs[path.Dir(e.rel)]; ok {
			files = append(files, lockedFile{rel: e.rel, dir: g})
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	changed = len(found) != len(l.vaults) || len(files) != len(l.locked)
	for g, rel := range found {
		changed = changed || l.vaults[g] != rel
	}
	for i := 0; !changed && i < len(files); i++ {
		changed = files[i] != l.locked[i]
	}
	l.vaults, l.locked = found, files
	return plain, changed
}

// GalleryFolder lists the folder dir of the gallery. dir is the path below
// the Gallery folder, "" for the gallery itself.
func (l *Library) GalleryFolder(dir string) GalleryList {
	l.mu.Lock()
	defer l.mu.Unlock()
	var want []string
	if dir = strings.Trim(dir, "/"); dir != "" {
		want = strings.Split(dir, "/")
	}
	var out GalleryList
	_, out.Locked = l.vaults[dir]
	at := map[string]int{}
	// below returns what of a path lies below dir, nil when it lies elsewhere
	below := func(parts []string) []string {
		if len(parts) <= len(want) || !sameParts(parts[:len(want)], want) {
			return nil
		}
		return parts[len(want):]
	}
	sub := func(name string) *GalleryDir {
		i, ok := at[name]
		if !ok {
			i = len(out.Dirs)
			at[name] = i
			p := strings.Join(append(append([]string{}, want...), name), "/")
			_, locked := l.vaults[p]
			out.Dirs = append(out.Dirs, GalleryDir{Name: name, Label: core.FolderLabel(name), Path: p, Locked: locked})
		}
		return &out.Dirs[i]
	}
	if !out.Locked {
		for _, p := range l.gallery {
			switch rest := below(galleryParts(p.Rel)); {
			case len(rest) == 1:
				out.Pictures = append(out.Pictures, p)
			case len(rest) > 1:
				d := sub(rest[0])
				d.Count++
				d.Plain++
			}
		}
		for g := range l.vaults { // a locked folder is there before it holds a picture
			if rest := below(strings.Split(g, "/")); len(rest) > 0 {
				sub(rest[0])
			}
		}
	}
	for _, f := range l.locked {
		switch rest := below(galleryParts(f.rel)); {
		case len(rest) == 1:
			out.Count++
		case len(rest) > 1 && !out.Locked:
			sub(rest[0]).Count++
		}
	}
	sort.Slice(out.Dirs, func(i, j int) bool { return core.FolderLess(out.Dirs[i].Name, out.Dirs[j].Name) })
	sort.SliceStable(out.Pictures, func(i, j int) bool {
		return core.FileLess(path.Base(out.Pictures[i].Rel), path.Base(out.Pictures[j].Rel))
	})
	return out
}

// OpenLocked opens a locked folder of the gallery with its password. It
// takes seconds on the device: that is what keeps the password from being
// found by trying. dir is the path of the folder inside the gallery.
func (l *Library) OpenLocked(dir, password string) (VaultKey, error) {
	l.mu.Lock()
	rel, ok := l.vaults[strings.Trim(dir, "/")]
	l.mu.Unlock()
	if !ok {
		return VaultKey{}, userErr("这个文件夹已经不在图库里")
	}
	h, err := vault.ReadHeader(filepath.Join(l.opt.BooksDir, filepath.FromSlash(rel), core.VaultFile))
	if err != nil {
		return VaultKey{}, userErr("这个加密文件夹无法打开")
	}
	key, err := h.Open(password)
	switch {
	case errors.Is(err, vault.ErrPassword):
		return key, userErr("文件夹密码不正确")
	case err != nil:
		return key, userErr("这个加密文件夹无法打开")
	}
	return key, nil
}

// LockedPictures lists the pictures of a locked folder, in the order of the
// numbers in front of their file names. The names come out of the files.
func (l *Library) LockedPictures(dir string, key VaultKey) []LockedPicture {
	dir = strings.Trim(dir, "/")
	l.mu.Lock()
	var rels []string
	for _, f := range l.locked {
		if f.dir == dir {
			rels = append(rels, f.rel)
		}
	}
	l.mu.Unlock()
	sort.SliceStable(rels, func(i, j int) bool { return core.FileLess(path.Base(rels[i]), path.Base(rels[j])) })
	out := make([]LockedPicture, 0, len(rels))
	for _, rel := range rels {
		p := LockedPicture{Rel: rel}
		if info, err := vault.InfoOf(filepath.Join(l.opt.BooksDir, filepath.FromSlash(rel)), key); err == nil {
			p.Name, p.OK = core.FileLabel(info.Name), true
		}
		out = append(out, p)
	}
	return out
}

func (l *Library) lockedLocked(rel string) bool {
	for _, f := range l.locked {
		if f.rel == rel {
			return true
		}
	}
	return false
}

// LockedImage opens one part of a locked picture (LockedThumb or
// LockedScreen) in memory, nil when it cannot be opened. Nothing of it is
// written anywhere.
func (l *Library) LockedImage(rel string, key VaultKey, part int) *image.Gray {
	l.mu.Lock()
	ok := l.lockedLocked(rel)
	l.mu.Unlock()
	if !ok || (part != LockedThumb && part != LockedScreen) {
		return nil
	}
	data, err := vault.PartOf(filepath.Join(l.opt.BooksDir, filepath.FromSlash(rel)), key, part)
	if err != nil {
		return nil
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	if g, ok := img.(*image.Gray); ok {
		return g
	}
	g := image.NewGray(img.Bounds())
	draw.Draw(g, g.Rect, img, img.Bounds().Min, draw.Src)
	return g
}

// GalleryPicture draws a plain picture of the gallery as large as fits into
// w x h, for looking at it. It starts a renderer of its own.
func (l *Library) GalleryPicture(rel string, w, h int) (*image.Gray, error) {
	l.mu.Lock()
	_, ok := l.pictureLocked(rel)
	l.mu.Unlock()
	if !ok || w <= 0 || h <= 0 {
		return nil, userErr("图库里没有这张图片")
	}
	file := filepath.Join(l.opt.BooksDir, filepath.FromSlash(rel))
	if err := checkMagic(file, rel); err != nil {
		return nil, err
	}
	client := pdf.New(l.opt.Helper)
	defer client.Close()
	if _, err := client.Open(file); err != nil {
		return nil, err
	}
	pw, ph, err := client.PageSize(1)
	if err != nil {
		return nil, err
	}
	if pw <= 0 || ph <= 0 {
		return nil, errors.New("empty picture")
	}
	width := w
	if float64(w)*ph/pw > float64(h) { // taller than the place for it: the height has to fit
		width = max(16, int(float64(h)*pw/ph))
	}
	return client.Render(1, width)
}

// deleteLocked removes one picture file of a locked folder. The caller holds
// scanMu.
func (l *Library) deleteLocked(rel string) error {
	l.mu.Lock()
	if !l.lockedLocked(rel) || core.Classify(rel) != core.KindLockedPicture {
		l.mu.Unlock()
		return userErr("图库里没有这张图片")
	}
	if err := os.Remove(filepath.Join(l.opt.BooksDir, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
		l.mu.Unlock()
		return userErr("无法删除这张图片")
	}
	kept := l.locked[:0:0]
	for _, f := range l.locked {
		if f.rel != rel {
			kept = append(kept, f)
		}
	}
	l.locked = kept
	l.mu.Unlock()
	l.info("gallery", "locked picture deleted")
	l.changed("gallery")
	return nil
}
