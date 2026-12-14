package library

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"readeros/internal/core"
	"readeros/internal/i18n"
	"readeros/internal/pdf"
)

// The gallery is the pictures of the Gallery folder (inside the Books
// folder). Pictures get there with a computer; on the device they can be
// looked at, removed, and chosen as the cover of a book. They may lie in
// folders, and a folder may be locked (see galleryfolders.go).
//
// A book never shows a picture of the gallery itself: choosing one stores a
// copy with the reading data of the book (books/<id>/cover.png), so removing
// the picture from the gallery changes no cover. The copy goes when the book
// gets another cover.

// Picture is one picture of the gallery.
type Picture struct {
	Rel  string // path inside the Books folder
	Name string // as shown: the file name without its extension (core.FileLabel)
	Key  string // changes with the file: names the prepared copy in the cache
	OK   bool   // false: the file cannot be read as a picture
}

// pictureKey names the prepared copy of a picture file as it is now.
func pictureKey(e walkEntry) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d", e.rel, e.size, e.mtimeMs)))
	return hex.EncodeToString(sum[:8])
}

func galleryFile(key string) string { return "gallery/" + key + ".png" }
func galleryBad(key string) string  { return "gallery/" + key + ".bad" }
func coverCopy(id string) string    { return "books/" + id + "/cover.png" }

// checkMagic refuses a file that is not what its name says: a PNG or JPEG picture.
func checkMagic(path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, 8)
	n, _ := f.Read(head)
	if !bytes.HasPrefix(head[:n], pngMagic) && !bytes.HasPrefix(head[:n], jpegMagic) {
		return userErr("不是有效的图片文件")
	}
	return nil
}

func encodePNG(img *image.Gray) ([]byte, error) {
	if img == nil || img.Bounds().Empty() {
		return nil, userErr("封面图片格式不正确")
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decodeGray(data []byte, err error) *image.Gray {
	if err != nil || data == nil {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	g, _ := img.(*image.Gray)
	return g
}

// buildGallery prepares every picture of the gallery once, in the shape of a
// cover (3:4, the middle of the picture), and remembers the list. It reports
// whether the list changed. Called by the scan, which owns the renderer.
func (l *Library) buildGallery(client **pdf.Client, covers []walkEntry) (changed bool) {
	pics := make([]Picture, 0, len(covers))
	keep := map[string]bool{}
	for _, e := range covers { // sorted by path
		p := Picture{Rel: e.rel, Name: core.FileLabel(e.name), Key: pictureKey(e)}
		switch {
		case l.opt.Cache.Exists(galleryFile(p.Key)):
			p.OK = true
		case l.opt.Cache.Exists(galleryBad(p.Key)): // tried before: not again with every scan
		default:
			if *client == nil {
				*client = pdf.New(l.opt.Helper)
			}
			p.OK = l.preparePicture(*client, e, p.Key)
		}
		keep[p.Key] = true
		pics = append(pics, p)
	}
	// prepared copies of pictures that are gone or were replaced
	if dir, err := l.opt.Cache.Path("gallery"); err == nil {
		ents, _ := os.ReadDir(dir)
		for _, ent := range ents {
			key := strings.TrimSuffix(strings.TrimSuffix(ent.Name(), ".png"), ".bad")
			if !keep[key] {
				_ = os.Remove(filepath.Join(dir, ent.Name()))
			}
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	changed = len(pics) != len(l.gallery)
	for i := 0; !changed && i < len(pics); i++ {
		changed = pics[i] != l.gallery[i]
	}
	l.gallery = pics
	return changed
}

func (l *Library) preparePicture(client *pdf.Client, e walkEntry, key string) bool {
	return l.preparePictureAs(client, e, galleryFile(key), galleryBad(key))
}

// preparePictureAs stores the picture in the shape of a cover as the cache
// file okFile, or the reason why it cannot be read as badFile.
func (l *Library) preparePictureAs(client *pdf.Client, e walkEntry, okFile, badFile string) bool {
	path := filepath.Join(l.opt.BooksDir, filepath.FromSlash(e.rel))
	var img *image.Gray
	err := checkMagic(path, e.name)
	if err == nil {
		if _, err = client.Open(path); err == nil {
			img, err = coverOfOpen(client, 1, coverMiddle)
			client.CloseDocument()
		}
	}
	var data []byte
	if err == nil {
		data, err = encodePNG(img)
	}
	if err == nil {
		err = l.opt.Cache.WriteFile(okFile, data)
	}
	if err != nil {
		l.errorf("gallery", "cannot read picture", "file", e.rel, "error", err.Error())
		_ = l.opt.Cache.WriteFile(badFile, []byte(err.Error()))
		return false
	}
	return true
}

// ---- the pictures of the folders -----------------------------------------------

// A folder of a shelf shows a picture when it holds one named 封面, cover or
// folder (core.IsFolderPictureName): the portrait of the player whose games
// are in it, of the composer, of the writer. The picture is prepared once,
// in the shape of a cover, like a picture of the gallery; putting another
// file there on the computer replaces it.

func folderPicFile(key string) string { return "folders/" + key + ".png" }
func folderPicBad(key string) string  { return "folders/" + key + ".bad" }

// buildFolderPictures prepares the pictures of the folders and remembers
// which folder shows which. It reports whether that changed.
func (l *Library) buildFolderPictures(client **pdf.Client, pics []walkEntry) (changed bool) {
	found := map[string]string{} // folder (path inside the Books folder) -> key
	keep := map[string]bool{}
	for _, e := range pics { // sorted by path: the first picture of a folder is the one
		dir := e.rel[:strings.LastIndex(e.rel, "/")]
		if _, has := found[dir]; has {
			continue
		}
		key := pictureKey(e)
		keep[key] = true
		ok := l.opt.Cache.Exists(folderPicFile(key))
		if !ok && !l.opt.Cache.Exists(folderPicBad(key)) {
			if *client == nil {
				*client = pdf.New(l.opt.Helper)
			}
			ok = l.preparePictureAs(*client, e, folderPicFile(key), folderPicBad(key))
		}
		if ok {
			found[dir] = key
		}
	}
	if dir, err := l.opt.Cache.Path("folders"); err == nil {
		ents, _ := os.ReadDir(dir)
		for _, ent := range ents {
			if key := strings.TrimSuffix(strings.TrimSuffix(ent.Name(), ".png"), ".bad"); !keep[key] {
				_ = os.Remove(filepath.Join(dir, ent.Name()))
			}
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	changed = len(found) != len(l.folderPics)
	for dir, key := range found {
		changed = changed || l.folderPics[dir] != key
	}
	l.folderPics = found
	return changed
}

// FolderImage returns the prepared picture of a folder (CoverW x CoverH),
// or nil when there is none. key is FolderDir.Picture.
func (l *Library) FolderImage(key string) *image.Gray {
	if key == "" || strings.ContainsAny(key, "/\\.") {
		return nil
	}
	return decodeGray(l.opt.Cache.ReadFile(folderPicFile(key)))
}

// Gallery lists the pictures of the gallery, as the last scan found them.
func (l *Library) Gallery() []Picture {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Picture(nil), l.gallery...)
}

// GalleryImage returns the prepared copy of a picture (CoverW x CoverH), or
// nil when there is none.
func (l *Library) GalleryImage(key string) *image.Gray {
	if key == "" || strings.ContainsAny(key, "/\\.") {
		return nil
	}
	return decodeGray(l.opt.Cache.ReadFile(galleryFile(key)))
}

func (l *Library) pictureLocked(rel string) (Picture, bool) {
	for _, p := range l.gallery {
		if p.Rel == rel {
			return p, true
		}
	}
	return Picture{}, false
}

// SetCoverFromGallery makes a picture of the gallery the cover of a book. The
// book gets its own copy of the picture.
func (l *Library) SetCoverFromGallery(id, rel string) error {
	l.mu.Lock()
	b, err := l.book(id)
	if err != nil {
		l.mu.Unlock()
		return err
	}
	p, ok := l.pictureLocked(rel)
	img := l.GalleryImage(p.Key)
	if !ok || !p.OK || img == nil {
		l.mu.Unlock()
		return userErr("这张图片无法使用")
	}
	if err := l.storeCoverCopyLocked(id, img); err != nil {
		l.mu.Unlock()
		return err
	}
	b.Cover = Cover{Kind: "file", Style: b.Cover.Style, Rev: b.Cover.Rev + 1}
	err = l.saveLocked()
	l.mu.Unlock()
	l.changed("cover")
	return err
}

// storeCoverCopyLocked stores the book's own copy of a cover picture, with
// its reading data: it must outlive the picture it was made from.
func (l *Library) storeCoverCopyLocked(id string, img *image.Gray) error {
	data, err := encodePNG(img)
	if err != nil {
		return err
	}
	if err := l.opt.Data.WriteFile(coverCopy(id), data); err != nil {
		return err
	}
	l.opt.Cache.Remove("covers/" + id + ".png")
	return nil
}

// dropCoverLocked removes the stored cover pictures of a book: it gets
// another cover.
func (l *Library) dropCoverLocked(id string) {
	l.opt.Data.Remove(coverCopy(id))
	l.opt.Cache.Remove("covers/" + id + ".png")
}

// DeletePicture removes a picture from the gallery: its file is deleted.
// Covers made from it stay. A picture of a locked folder is removed the
// same way: its file needs no key to be deleted.
func (l *Library) DeletePicture(rel string) error {
	l.scanMu.Lock() // not while a scan walks the folder
	defer l.scanMu.Unlock()
	if core.Classify(rel) == core.KindLockedPicture {
		return l.deleteLocked(rel)
	}
	l.mu.Lock()
	p, ok := l.pictureLocked(rel)
	if !ok || core.Classify(rel) != core.KindCover {
		l.mu.Unlock()
		return userErr("图库里没有这张图片")
	}
	// one regular file inside the gallery folder, never a directory
	if err := os.Remove(filepath.Join(l.opt.BooksDir, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
		l.mu.Unlock()
		return UserError{i18n.T("无法删除文件：") + err.Error()}
	}
	l.opt.Cache.Remove(galleryFile(p.Key))
	l.opt.Cache.Remove(galleryBad(p.Key))
	kept := l.gallery[:0:0]
	for _, q := range l.gallery {
		if q.Rel != rel {
			kept = append(kept, q)
		}
	}
	l.gallery = kept
	l.mu.Unlock()
	l.info("gallery", "picture deleted", "file", rel)
	l.changed("gallery")
	return nil
}
