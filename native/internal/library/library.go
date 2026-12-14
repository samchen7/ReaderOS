// Package library is the content service: scanner, metadata cache, reading
// state, annotations, handwriting layers, covers, search and notes export.
//
// Two stores are used. The data store holds everything that must survive
// upgrades (library index, reading state, notes, handwriting). The cache
// store holds what can be rebuilt from the PDFs (text index, page covers).
package library

import (
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"readeros/internal/core"
	"readeros/internal/i18n"
	"readeros/internal/pdf"
	"readeros/internal/store"
)

// CoverStyles are the built-in generated cover designs.
var CoverStyles = []string{"线框", "色带", "网格", "斜纹"}

// Cover describes which cover a book shows.
type Cover struct {
	Kind  string `json:"kind"` // default | page | file (a picture from the covers folder)
	Style int    `json:"style"`
	Page  int    `json:"page,omitempty"`
	Rev   int    `json:"rev"`
}

// Book is one library record.
type Book struct {
	ID         string  `json:"id"`
	File       string  `json:"file"`
	FileName   string  `json:"fileName"`
	Size       int64   `json:"size"`
	MtimeMs    int64   `json:"mtimeMs"`
	Title      string  `json:"title"`
	Author     string  `json:"author"`
	Type       string  `json:"type"` // book | score | copybook | go: decided by the folder
	TypeSource string  `json:"typeSource"`
	PageCount  int     `json:"pageCount"`
	PageW      float64 `json:"pageW"`
	PageH      float64 `json:"pageH"`
	TextLayer  bool    `json:"textLayer"`
	TextPages  int     `json:"textPages"`
	Indexed    bool    `json:"indexed"`
	AddedAt    string  `json:"addedAt"`
	Missing    bool    `json:"missing"`
	Cover      Cover   `json:"cover"`
	// CoverSrc names the picture of the covers folder that belongs to this
	// book ("path|size|mtime") once it was looked at. The picture becomes the
	// cover when it appears or changes, not again after the user chose
	// another cover on the device.
	CoverSrc string `json:"coverSrc,omitempty"`
	// Section is the section the user put the book into on the device
	// (SectionSet: a choice was made, "" = none). Without a choice the folder
	// decides (see sections.go). In a Card, Section is the section in effect.
	Section    string `json:"section,omitempty"`
	SectionSet bool   `json:"sectionSet,omitempty"`
}

type fileEntry struct {
	Size    int64  `json:"size"`
	MtimeMs int64  `json:"mtimeMs"`
	ID      string `json:"id"`
	Error   string `json:"error,omitempty"`
}

// Override is metadata set by the user; it wins over file name guesses.
// Type is no longer used (the folder decides); it is kept so that an older
// index still loads.
type Override struct {
	Type   string `json:"type,omitempty"`
	Title  string `json:"title,omitempty"`
	Author string `json:"author,omitempty"`
}

type indexData struct {
	Version   int                   `json:"version"`
	Books     map[string]*Book      `json:"books"`
	Files     map[string]*fileEntry `json:"files"`
	Overrides map[string]*Override  `json:"overrides"`
	// Sections are the sections made on the device, by type, in their order.
	Sections map[string][]string `json:"sections,omitempty"`
}

// State is the reading state of one book.
type State struct {
	Page         int    `json:"page"`
	Segment      int    `json:"segment"`
	SegmentCount int    `json:"segmentCount"`
	Percent      int    `json:"percent"`
	StartedAt    string `json:"startedAt"`
	LastOpenedAt string `json:"lastOpenedAt"`
	Finished     bool   `json:"finished"`
	FinishedAt   string `json:"finishedAt"`
}

// Stroke is one handwritten line in normalized page coordinates.
type Stroke struct {
	W   float64      `json:"w"`
	Pts [][2]float64 `json:"pts"`
}

// InkPage is the handwriting layer of one page: all its strokes, and the
// notes they belong to (see InkNote).
type InkPage struct {
	Strokes   []Stroke  `json:"strokes"`
	Notes     []InkNote `json:"notes,omitempty"`
	CreatedAt string    `json:"createdAt"`
	UpdatedAt string    `json:"updatedAt"`
}

type annDoc struct {
	Items []core.Annotation `json:"items"`
}
type inkDoc struct {
	Pages map[string]*InkPage `json:"pages"`
}
type textDoc struct {
	Pages []string `json:"pages"`
}

// Counts summarises the annotations of a book.
type Counts struct{ Notes, Highlights, Bookmarks, Ink int }

// Card is what the UI shows for a book.
type Card struct {
	Book
	State    State
	Counts   Counts
	HasNotes bool
	Indexing bool
}

// Stats are scanner counters, used by tests and diagnostics.
type Stats struct {
	Scans, FilesParsed, FilesSkippedByCache int
	LastScanMs                              int64
}

// Logger is the minimal logging surface the library needs.
type Logger interface {
	Info(scope, msg string, kv ...any)
	Error(scope, msg string, kv ...any)
}

// Options configure a Library.
type Options struct {
	Data       *store.Store
	Cache      *store.Store
	BooksDir   string
	ExportsDir string
	Helper     string // path of readeros-pdf; "" = auto
	Log        Logger
	OnChange   func(reason string) // called from background goroutines
}

// Library is safe for concurrent use.
type Library struct {
	opt Options

	mu      sync.Mutex
	data    indexData
	text    map[string][][]rune // folded text cache, small LRU
	gallery []Picture           // the pictures of the gallery, as the last scan found them
	// the locked folders of the gallery (path inside the gallery -> path
	// inside the Books folder) and the picture files in them
	vaults map[string]string
	locked []lockedFile
	// folderPics: folder (path inside the Books folder) -> its prepared picture
	folderPics map[string]string
	// classes: path inside the Books folder -> core.Classify of it, which
	// depends on nothing else (guarded by mu; see classOf)
	classes  map[string]string
	textKeys []string
	stats    Stats

	scanMu   sync.Mutex // serializes scans
	idxMu    sync.Mutex
	idxQueue []string
	idxBusy  bool
	indexing map[string]bool
	idxWG    sync.WaitGroup
}

func nowISO() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

func newID(prefix string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return prefix + "_" + strconv.FormatInt(time.Now().UnixMilli(), 36) + hex.EncodeToString(b)
}

// UserError is an error whose message is meant for the screen.
type UserError struct{ Msg string }

func (e UserError) Error() string { return e.Msg }

// userErr makes an error whose text is shown to the user, in the language
// of the interface at the time of the failure.
func userErr(msg string) error { return UserError{i18n.T(msg)} }

// Open loads the library index.
func Open(opt Options) (*Library, error) {
	if opt.Data == nil || opt.Cache == nil {
		return nil, errors.New("library: stores are required")
	}
	l := &Library{opt: opt, text: map[string][][]rune{}, indexing: map[string]bool{}}
	l.data = indexData{Version: indexVersion}
	if _, err := opt.Data.ReadJSON("library.json", &l.data); err != nil {
		return nil, err
	}
	if l.data.Books == nil {
		l.data.Books = map[string]*Book{}
	}
	if l.data.Files == nil {
		l.data.Files = map[string]*fileEntry{}
	}
	if l.data.Overrides == nil {
		l.data.Overrides = map[string]*Override{}
	}
	_ = os.MkdirAll(opt.BooksDir, 0o755)
	_ = os.MkdirAll(opt.ExportsDir, 0o755)
	for _, names := range [][]string{core.ScoreFolders, core.CopybookFolders, core.GoFolders, core.DrawingFolders, core.CoverFolders} {
		l.sortingFolder(names)
	}
	return l, nil
}

// indexVersion 2: the folder decides the type of a file (see migrateScores).
const indexVersion = 2

// sortingFolder returns the name of one of the sorting folders inside the
// Books folder. It is created under its first name when there is none yet.
func (l *Library) sortingFolder(names []string) string {
	ents, _ := os.ReadDir(l.opt.BooksDir)
	for _, e := range ents {
		if e.IsDir() && core.InFolder(names, e.Name()) {
			return e.Name()
		}
	}
	_ = os.Mkdir(filepath.Join(l.opt.BooksDir, names[0]), 0o755)
	return names[0]
}

// tidyFolders removes the folders ReaderOS made itself where the user has
// brought a folder of the same type ("02_钢琴谱" next to an empty "Scores"):
// one folder of a type is easier to keep than two. Only an empty folder
// goes, and only the one of the name ReaderOS gives.
func (l *Library) tidyFolders() {
	ents, err := os.ReadDir(l.opt.BooksDir)
	if err != nil {
		return
	}
	for _, names := range [][]string{core.ScoreFolders, core.CopybookFolders, core.GoFolders, core.DrawingFolders, core.CoverFolders} {
		own, others := "", 0
		for _, e := range ents {
			switch {
			case !e.IsDir() || !core.InFolder(names, e.Name()):
			case e.Name() == names[0]:
				own = e.Name()
			default:
				others++
			}
		}
		if own != "" && others > 0 {
			if os.Remove(filepath.Join(l.opt.BooksDir, own)) == nil { // fails unless it is empty
				l.info("scanner", "empty folder removed: the storage has another one of its type", "folder", own)
			}
		}
	}
}

// migrateScores runs once, with the first scan of a version that sorts by
// folder. Until then piano scores were recognised by their file names (or
// set by hand on the device) and lay anywhere; those files move into the
// Scores folder, so that they are still scores. Nothing else is moved, and a
// file is never overwritten.
func (l *Library) migrateScores() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.data.Version >= indexVersion {
		return
	}
	if _, err := os.ReadDir(l.opt.BooksDir); err != nil {
		return // the storage is not there now: try again with the next scan
	}
	folder := l.sortingFolder(core.ScoreFolders)
	for _, b := range l.data.Books {
		if b.Type != core.TypeScore || b.Missing || core.Classify(b.File) != core.TypeBook {
			continue
		}
		rel := folder + "/" + b.FileName
		from := filepath.Join(l.opt.BooksDir, filepath.FromSlash(b.File))
		to := filepath.Join(l.opt.BooksDir, folder, b.FileName)
		if _, err := os.Lstat(to); err == nil {
			l.errorf("scanner", "score not moved: a file of that name is in the scores folder", "file", b.File)
			continue
		}
		if err := os.Rename(from, to); err != nil {
			l.errorf("scanner", "score not moved", "file", b.File, "error", err.Error())
			continue
		}
		l.info("scanner", "score moved into the scores folder", "from", b.File, "to", rel)
		if fe := l.data.Files[b.File]; fe != nil {
			delete(l.data.Files, b.File)
			l.data.Files[rel] = fe
		}
		b.File = rel
	}
	l.data.Version = indexVersion
	if err := l.saveLocked(); err != nil {
		l.errorf("scanner", "cannot save library index", "error", err.Error())
	}
}

func (l *Library) info(scope, msg string, kv ...any) {
	if l.opt.Log != nil {
		l.opt.Log.Info(scope, msg, kv...)
	}
}
func (l *Library) errorf(scope, msg string, kv ...any) {
	if l.opt.Log != nil {
		l.opt.Log.Error(scope, msg, kv...)
	}
}
func (l *Library) changed(reason string) {
	if l.opt.OnChange != nil {
		l.opt.OnChange(reason)
	}
}

func (l *Library) saveLocked() error { return l.opt.Data.WriteJSON("library.json", &l.data) }

// ---- scanner ---------------------------------------------------------------

type walkEntry struct {
	rel, name string
	kind      string // a content type, or core.KindCover
	size      int64
	mtimeMs   int64
}

// walk lists the files of the Books directory. whole is false when a part of
// it could not be read: the storage is not there yet after a boot, or it was
// taken away half way. Such a listing says nothing about what was removed.
func (l *Library) walk() (out []walkEntry, whole bool) {
	whole = true
	_ = filepath.WalkDir(l.opt.BooksDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			whole = false
			return nil
		}
		if d.IsDir() {
			if p != l.opt.BooksDir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(l.opt.BooksDir, p)
		rel = filepath.ToSlash(rel)
		kind := core.Classify(rel)
		if kind == "" {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) { // gone since it was listed is no fault
				whole = false
			}
			return nil
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		out = append(out, walkEntry{rel: rel, name: d.Name(), kind: kind, size: fi.Size(), mtimeMs: fi.ModTime().UnixMilli()})
		return nil
	})
	sort.Slice(out, func(a, b int) bool { return out[a].rel < out[b].rel })
	return out, whole
}

// Signature is a cheap fingerprint of the Books directory (names, sizes and
// modification times, cover pictures included). It lets the UI notice copied
// files without rescanning.
func (l *Library) Signature() string {
	h := sha1.New()
	list, whole := l.walk()
	for _, e := range list {
		fmt.Fprintf(h, "%s\x00%d\x00%d\n", e.rel, e.size, e.mtimeMs)
	}
	if !whole {
		// never the fingerprint of a folder that was read to its end: the
		// check that follows sees a change and scans
		fmt.Fprint(h, "not read to the end")
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Scan brings the index in line with the Books directory. Only new or changed
// files are opened. Scans are serialized.
func (l *Library) Scan(reason string) (changed bool, parsed int) {
	l.scanMu.Lock()
	defer l.scanMu.Unlock()
	t0 := time.Now()
	l.migrateScores()
	l.tidyFolders()
	var entries, covers, folderPics, vaults, sealed []walkEntry
	list, whole := l.walk()
	if !whole {
		// Scanning this would mark every file that was not reached as
		// removed and read all of them again later (seen after a hard
		// restart on 2026-12-08: the storage was remounted during the scan).
		l.info("scanner", "the book folder could not be read to its end, nothing changed", "reason", reason, "files", len(list))
		return false, 0
	}
	for _, e := range list {
		switch e.kind {
		case core.KindCover:
			covers = append(covers, e)
		case core.KindVault:
			vaults = append(vaults, e)
		case core.KindLockedPicture:
			sealed = append(sealed, e)
		case core.KindFolderPicture:
			folderPics = append(folderPics, e)
		default:
			entries = append(entries, e)
		}
	}
	present := map[string]bool{}
	for _, e := range entries {
		present[e.rel] = true
	}
	var pending []walkEntry
	// books whose file is gone from where it was; a file that only moved
	// is found again below and is no removal
	type goneFile struct{ id, rel string }
	var gone []goneFile

	l.mu.Lock()
	// the names of the files before this scan: a book whose file was renamed
	// takes the new name (followNameLocked)
	before := make(map[string]string, len(l.data.Books))
	for id, b := range l.data.Books {
		before[id] = b.FileName
	}
	for _, e := range entries {
		c := l.data.Files[e.rel]
		// The same size and the same time within two seconds: a FAT storage
		// keeps even seconds only, and tells the exact time of a file it has
		// just written until the next boot.
		if c != nil && c.Size == e.size && c.MtimeMs-e.mtimeMs < 2000 && e.mtimeMs-c.MtimeMs < 2000 {
			if c.MtimeMs != e.mtimeMs {
				c.MtimeMs, changed = e.mtimeMs, true
			}
			l.stats.FilesSkippedByCache++
			if b := l.data.Books[c.ID]; b != nil && (b.Missing || (b.File != e.rel && !present[b.File])) {
				b.Missing, b.File, b.FileName = false, e.rel, e.name
				changed = true
			}
			continue
		}
		pending = append(pending, e)
	}
	// where each book still lies: a book whose file went may have another
	// (one pass, not one per file that went: a reorganized folder of game
	// records removes hundreds of files at once)
	still := make(map[string]string, len(l.data.Files))
	for rel, c := range l.data.Files {
		if present[rel] && c.ID != "" {
			still[c.ID] = rel
		}
	}
	for rel, c := range l.data.Files {
		if present[rel] {
			continue
		}
		delete(l.data.Files, rel)
		changed = true
		b := l.data.Books[c.ID]
		if b == nil {
			continue
		}
		other := still[c.ID]
		if other != "" {
			b.File, b.FileName = other, filepath.Base(other)
		} else {
			// Keep the record and all notes: re-adding the file restores everything.
			b.Missing = true
			gone = append(gone, goneFile{c.ID, rel})
		}
	}
	l.mu.Unlock()

	var client *pdf.Client
	defer func() {
		if client != nil {
			client.Close()
		}
	}()
	games := 0
	for _, e := range pending {
		if core.IsSGFName(e.name) {
			games++
		} else if client == nil {
			client = pdf.New(l.opt.Helper)
		}
		added, err := l.ingest(client, e)
		if err != nil {
			l.errorf("scanner", "cannot import file", "file", e.rel, "error", err.Error())
			l.mu.Lock()
			l.data.Files[e.rel] = &fileEntry{Size: e.size, MtimeMs: e.mtimeMs, Error: err.Error()}
			l.mu.Unlock()
			changed = true
			continue
		}
		changed = changed || added
	}

	if games > 0 {
		l.info("scanner", "game records read", "files", games)
	}
	moved := 0
	l.mu.Lock()
	for _, g := range gone {
		if b := l.data.Books[g.id]; b != nil && b.Missing {
			l.info("scanner", "file removed", "file", g.rel)
		} else {
			moved++
		}
	}
	// only now: a file that moved was found again at its new place above
	if n := l.pruneMissingLocked(); n > 0 {
		changed = true
		l.info("scanner", "records of removed files forgotten", "books", fmt.Sprint(n))
	}
	l.mu.Unlock()
	if moved > 0 {
		l.info("scanner", "files moved", "files", moved)
	}

	// the gallery, then the pictures in it that are named like a book
	covers, lockedChanged := l.buildLocked(covers, vaults, sealed)
	if l.buildGallery(&client, covers) || lockedChanged {
		changed = true
	}
	if l.buildFolderPictures(&client, folderPics) {
		changed = true
	}
	l.mu.Lock()
	jobs, reverted := l.planCoversLocked(covers)
	l.mu.Unlock()
	changed = changed || reverted
	for _, j := range jobs {
		l.applyCover(j)
		changed = true
	}

	l.mu.Lock()
	l.stats.Scans++
	l.stats.LastScanMs = time.Since(t0).Milliseconds()
	var reindex []string
	for id, b := range l.data.Books {
		if b.Missing {
			continue
		}
		// The folder decides the type: a file dragged into another folder
		// changes its type with the next scan.
		if t := core.Classify(b.File); t != "" && t != core.KindCover && t != b.Type {
			b.Type, b.TypeSource = t, "folder"
			b.Section, b.SectionSet = "", false // the sections of the other type are not its own
			b.Cover.Rev++                       // the generated cover shows the type
			changed = true
		}
		if l.followNameLocked(b, before[id]) {
			changed = true
		}
		if core.IsPictureBook(b.Type, b.File) || core.IsSGFName(b.File) {
			continue // nothing to search in a copybook, a picture or a game record
		}
		if !b.Missing && !b.Indexed {
			reindex = append(reindex, id)
		} else if !b.Missing && !l.opt.Cache.Exists("text/"+id+".json") {
			b.Indexed = false // cache was cleared: rebuild
			reindex = append(reindex, id)
		}
	}
	if changed {
		if err := l.saveLocked(); err != nil {
			l.errorf("scanner", "cannot save library index", "error", err.Error())
		}
	}
	l.mu.Unlock()
	sort.Strings(reindex)
	for _, id := range reindex {
		l.queueIndex(id)
	}
	if changed {
		l.changed(reason)
	}
	return changed, len(pending)
}

// settledAfter is the age from which a file is taken as complete without
// watching it: nothing wrote to it for that long. (A clock that is behind
// makes files look young; they are then watched, as before.)
const settledAfter = 10 * time.Second

// waitUntilStable waits for a file that is still being copied.
func waitUntilStable(path string, first int64) (os.FileInfo, error) {
	if fi, err := os.Stat(path); err == nil && fi.Size() == first && first > 0 && time.Since(fi.ModTime()) > settledAfter {
		return fi, nil
	}
	last := first
	for i := 0; i < 40; i++ {
		time.Sleep(120 * time.Millisecond)
		fi, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if fi.Size() == last && fi.Size() > 0 {
			return fi, nil
		}
		last = fi.Size()
	}
	return nil, userErr("文件仍在写入或已被移除")
}

var (
	pngMagic  = []byte("\x89PNG\r\n\x1a\n")
	jpegMagic = []byte{0xFF, 0xD8, 0xFF}
)

// HashFile computes the content id of a file and checks that it begins like
// what its name says it is: a PDF, or a PNG or JPEG picture.
func HashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	head := make([]byte, 1024)
	n, _ := io.ReadFull(f, head)
	if core.IsImageName(path) {
		if !bytes.HasPrefix(head[:n], pngMagic) && !bytes.HasPrefix(head[:n], jpegMagic) {
			return "", userErr("不是有效的图片文件")
		}
	} else if core.IsSGFName(path) {
		if !bytes.Contains(head[:n], []byte("(")) || !bytes.Contains(head[:n], []byte(";")) {
			return "", userErr("不是有效的棋谱文件")
		}
	} else if !bytes.Contains(head[:n], []byte("%PDF-")) {
		return "", userErr("不是有效的 PDF 文件")
	}
	h := sha1.New()
	h.Write(head[:n])
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// DefaultStyleFor picks a stable default cover style for a book id.
func DefaultStyleFor(id string) int {
	var h uint32
	for i := 0; i < len(id); i++ {
		h = h*31 + uint32(id[i])
	}
	return int(h % uint32(len(CoverStyles)))
}

func (l *Library) ingest(client *pdf.Client, e walkEntry) (bool, error) {
	abs := filepath.Join(l.opt.BooksDir, filepath.FromSlash(e.rel))
	fi, err := waitUntilStable(abs, e.size)
	if err != nil {
		return false, err
	}
	id, err := HashFile(abs)
	if err != nil {
		return false, err
	}
	size, mtime := fi.Size(), fi.ModTime().UnixMilli()

	l.mu.Lock()
	if b := l.data.Books[id]; b != nil {
		// Same content seen before (renamed, moved or re-added): keep everything.
		b.File, b.FileName, b.Size, b.MtimeMs, b.Missing = e.rel, e.name, size, mtime, false
		l.data.Files[e.rel] = &fileEntry{Size: size, MtimeMs: mtime, ID: id}
		l.mu.Unlock()
		if !core.IsSGFName(e.name) {
			l.info("scanner", "file re-linked", "file", e.rel, "id", id)
		}
		return true, nil
	}
	l.stats.FilesParsed++
	l.mu.Unlock()

	if core.IsSGFName(e.name) {
		return l.ingestGo(e, abs, id, size, mtime)
	}
	pages, err := client.Open(abs)
	if err != nil {
		return false, UserError{i18n.T("无法打开文件：") + err.Error()}
	}
	pw, ph, err := client.PageSize(1)
	if err != nil {
		return false, UserError{i18n.T("无法读取页面：") + err.Error()}
	}
	_, metaAuthor, _ := client.Meta()
	// A copybook or a drawing shows its first page as its cover: that tells
	// them apart better than a title does.
	var firstPage *image.Gray
	if core.IsPictureType(e.kind) {
		firstPage, _ = coverOfOpen(client, 1, coverWhole)
	}
	client.CloseDocument()

	title, author := core.ParseTitleAuthor(e.name)
	l.mu.Lock()
	ov := l.data.Overrides[id]
	if ov == nil {
		ov = &Override{}
	}
	b := &Book{
		ID: id, File: e.rel, FileName: e.name, Size: size, MtimeMs: mtime,
		Title: title, Author: author, Type: e.kind, TypeSource: "folder",
		PageCount: pages, PageW: pw, PageH: ph, AddedAt: nowISO(),
		Cover: Cover{Kind: "default", Style: DefaultStyleFor(id), Rev: 1},
	}
	if firstPage != nil && l.storeCover(id, firstPage) == nil {
		b.Cover.Kind, b.Cover.Page = "page", 1
	}
	if b.Author == "" {
		b.Author = metaAuthor
	}
	if ov.Title != "" {
		b.Title = ov.Title
	}
	if ov.Author != "" {
		b.Author = ov.Author
	}
	l.data.Books[id] = b
	l.data.Files[e.rel] = &fileEntry{Size: size, MtimeMs: mtime, ID: id}
	l.mu.Unlock()
	l.info("scanner", "book added", "file", e.rel, "id", id, "type", b.Type, "pages", pages)
	return true, nil
}

// followNameLocked gives a book the title its file's name stands for, as the
// first import did: a file renamed on the computer is renamed on the device,
// and stays the same book. A title or an author typed on the device stays.
// old is the name of the file before this scan ("" for a new book).
func (l *Library) followNameLocked(b *Book, old string) bool {
	title, author := b.Title, b.Author
	renamed := old != "" && old != b.FileName
	if core.IsSGFName(b.FileName) {
		// The title of a game is the name the record gives itself; only a
		// title that was the name of the file follows the file. That name
		// may have been taken with the number that puts the file in order.
		was := []string{b.FileName}
		if renamed {
			was = append(was, old)
		}
		for _, n := range was {
			if b.Title == core.FileLabel(n) || b.Title == core.FileNameLabel(n) {
				title = core.FileLabel(b.FileName)
			}
		}
	} else {
		t, a := core.ParseTitleAuthor(b.FileName)
		title = t
		if a != "" {
			author = a
		} else if renamed {
			if _, was := core.ParseTitleAuthor(old); was != "" && was == b.Author {
				author = "" // the author the old name gave
			}
		}
	}
	if ov := l.data.Overrides[b.ID]; ov != nil {
		if ov.Title != "" {
			title = b.Title
		}
		if ov.Author != "" {
			author = b.Author
		}
	}
	if title == b.Title && author == b.Author {
		return false
	}
	b.Title, b.Author = title, author
	b.Cover.Rev++ // the generated cover shows the title
	return true
}

// maxSGF is the largest game record that is read.
const maxSGF = 4 << 20

func readGo(path string) (*core.GoGame, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSGF))
	if err != nil {
		return nil, err
	}
	return core.ParseSGF(data)
}

// ingestGo adds a game record (SGF). Its "pages" are its positions: the
// empty board and one for every step of the main line.
func (l *Library) ingestGo(e walkEntry, abs, id string, size, mtime int64) (bool, error) {
	game, err := readGo(abs)
	if err != nil {
		return false, UserError{i18n.T("无法读取棋谱：") + err.Error()}
	}
	// The name the record gives itself, else the name of the file: that is
	// the one the user chose, and the one the list of the folder shows. The
	// players are on the screen of the game.
	title, author := core.FileLabel(e.name), ""
	if game.Name != "" {
		title = game.Name
	}
	if title == "" {
		title = game.Title()
	}
	author = core.FirstNonEmpty(game.Event, game.Date)
	l.mu.Lock()
	b := &Book{
		ID: id, File: e.rel, FileName: e.name, Size: size, MtimeMs: mtime,
		Title: title, Author: author, Type: e.kind, TypeSource: "folder",
		PageCount: game.Steps() + 1, PageW: float64(game.Size), PageH: float64(game.Size), AddedAt: nowISO(),
		Indexed: true, // nothing to index
		Cover:   Cover{Kind: "default", Style: DefaultStyleFor(id), Rev: 1},
	}
	if ov := l.data.Overrides[id]; ov != nil {
		if ov.Title != "" {
			b.Title = ov.Title
		}
		if ov.Author != "" {
			b.Author = ov.Author
		}
	}
	l.data.Books[id] = b
	l.data.Files[e.rel] = &fileEntry{Size: size, MtimeMs: mtime, ID: id}
	l.mu.Unlock()
	return true, nil // not logged one by one: a collection has hundreds (see Scan)
}

// GoGame reads the game record of a book.
func (l *Library) GoGame(id string) (*core.GoGame, error) {
	path, err := l.FilePath(id)
	if err != nil {
		return nil, err
	}
	game, err := readGo(path)
	if err != nil {
		return nil, UserError{i18n.T("无法读取棋谱：") + err.Error()}
	}
	return game, nil
}

// ---- text index (background) --------------------------------------------------

func (l *Library) queueIndex(id string) {
	l.idxMu.Lock()
	defer l.idxMu.Unlock()
	if l.indexing[id] {
		return
	}
	l.indexing[id] = true
	l.idxQueue = append(l.idxQueue, id)
	if !l.idxBusy {
		l.idxBusy = true
		l.idxWG.Add(1)
		go l.indexLoop()
	}
}

func (l *Library) indexLoop() {
	defer l.idxWG.Done()
	client := pdf.New(l.opt.Helper)
	defer client.Close() // the indexer's renderer memory is released when the queue is empty
	for {
		l.idxMu.Lock()
		if len(l.idxQueue) == 0 {
			l.idxBusy = false
			l.idxMu.Unlock()
			return
		}
		id := l.idxQueue[0]
		l.idxQueue = l.idxQueue[1:]
		l.idxMu.Unlock()

		err := l.indexBook(client, id)
		l.idxMu.Lock()
		delete(l.indexing, id)
		l.idxMu.Unlock()
		if err != nil {
			l.errorf("indexer", "cannot index book", "id", id, "error", err.Error())
		}
		l.changed("indexed")
	}
}

func (l *Library) indexBook(client *pdf.Client, id string) error {
	l.mu.Lock()
	b := l.data.Books[id]
	if b == nil || b.Missing {
		l.mu.Unlock()
		return nil
	}
	abs := filepath.Join(l.opt.BooksDir, filepath.FromSlash(b.File))
	pages := b.PageCount
	l.mu.Unlock()

	if _, err := client.Open(abs); err != nil {
		return err
	}
	defer client.CloseDocument()
	doc := textDoc{Pages: make([]string, pages)}
	textPages := 0
	for p := 1; p <= pages; p++ {
		chars, err := client.Text(p)
		if err != nil {
			continue // one bad page must not lose the rest
		}
		s := pdf.PlainText(chars)
		doc.Pages[p-1] = s
		if len(strings.TrimSpace(s)) >= 8 {
			textPages++
		}
	}
	if err := l.opt.Cache.WriteJSON("text/"+id+".json", &doc); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if b := l.data.Books[id]; b != nil {
		b.Indexed, b.TextPages, b.TextLayer = true, textPages, textPages > 0
		delete(l.text, id)
		return l.saveLocked()
	}
	return nil
}

// WaitIndexed blocks until the background indexer is idle.
func (l *Library) WaitIndexed() { l.idxWG.Wait() }

// IsIndexing reports whether any book is still being indexed.
func (l *Library) IsIndexing() bool {
	l.idxMu.Lock()
	defer l.idxMu.Unlock()
	return len(l.indexing) > 0
}

// ---- records -----------------------------------------------------------------

func (l *Library) book(id string) (*Book, error) {
	b := l.data.Books[id]
	if b == nil {
		return nil, userErr("找不到这本书")
	}
	return b, nil
}

func defaultState() State { return State{Page: 1, SegmentCount: 1} }

func (l *Library) stateLocked(id string) State {
	s := defaultState()
	_, _ = l.opt.Data.ReadJSON("books/"+id+"/state.json", &s)
	if s.Page < 1 {
		s.Page = 1
	}
	if s.SegmentCount < 1 {
		s.SegmentCount = 1
	}
	return s
}

// GetState returns the reading state of a book.
func (l *Library) GetState(id string) State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stateLocked(id)
}

// StatePatch changes selected fields of the reading state.
type StatePatch struct {
	Page, Segment, SegmentCount, Percent *int
	Opened                               bool
	Finished                             *bool
}

// PatchState applies and stores a change of the reading state.
func (l *Library) PatchState(id string, p StatePatch) (State, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, err := l.book(id)
	if err != nil {
		return State{}, err
	}
	s := l.stateLocked(id)
	if p.Page != nil {
		if *p.Page < 1 || *p.Page > b.PageCount {
			return s, userErr("页码超出范围")
		}
		s.Page = *p.Page
	}
	if p.Segment != nil {
		s.Segment = max(0, *p.Segment)
	}
	if p.SegmentCount != nil {
		s.SegmentCount = max(1, *p.SegmentCount)
	}
	if p.Percent != nil {
		s.Percent = min(100, max(0, *p.Percent))
	}
	if p.Opened {
		s.LastOpenedAt = nowISO()
		if s.StartedAt == "" {
			s.StartedAt = s.LastOpenedAt
		}
	}
	if p.Finished != nil {
		if *p.Finished && !s.Finished {
			s.FinishedAt = nowISO()
		}
		if !*p.Finished {
			s.FinishedAt = ""
		}
		s.Finished = *p.Finished
	}
	return s, l.opt.Data.WriteJSON("books/"+id+"/state.json", &s)
}

func (l *Library) annLocked(id string) annDoc {
	var d annDoc
	_, _ = l.opt.Data.ReadJSON("books/"+id+"/annotations.json", &d)
	return d
}

func (l *Library) inkLocked(id string) inkDoc {
	var d inkDoc
	_, _ = l.opt.Data.ReadJSON("books/"+id+"/ink.json", &d)
	if d.Pages == nil {
		d.Pages = map[string]*InkPage{}
	}
	return d
}

func (l *Library) cardLocked(b *Book) Card {
	c := Card{Book: *b, State: l.stateLocked(b.ID)}
	c.Section = l.sectionLocked(b)
	for _, it := range l.annLocked(b.ID).Items {
		switch it.Kind {
		case "highlight":
			c.Counts.Highlights++
			if it.Note != "" {
				c.Counts.Notes++
			}
		case "note":
			c.Counts.Notes++
		case "bookmark":
			c.Counts.Bookmarks++
		}
	}
	for _, pg := range l.inkLocked(b.ID).Pages {
		if len(pg.Strokes) > 0 || len(pg.Notes) > 0 {
			c.Counts.Ink++
		}
	}
	c.HasNotes = c.Counts.Notes+c.Counts.Highlights+c.Counts.Ink > 0
	l.idxMu.Lock()
	c.Indexing = l.indexing[b.ID]
	l.idxMu.Unlock()
	return c
}

// Card returns the display record of one book.
func (l *Library) Card(id string) (Card, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, err := l.book(id)
	if err != nil {
		return Card{}, err
	}
	return l.cardLocked(b), nil
}

// List returns all present books: most recently opened first, then newest.
func (l *Library) List() []Card { return l.ListType("") }

// Count is the number of present books, of one type or ("") of all.
func (l *Library) Count(typ string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, b := range l.data.Books {
		if !b.Missing && (typ == "" || b.Type == typ) {
			n++
		}
	}
	return n
}

// ListType is List for one type ("" = all). A card costs three small files
// to read, so a shelf asks for its own type only.
func (l *Library) ListType(typ string) []Card {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Card
	for _, b := range l.data.Books {
		if !b.Missing && (typ == "" || b.Type == typ) {
			out = append(out, l.cardLocked(b))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.State.LastOpenedAt != b.State.LastOpenedAt {
			return a.State.LastOpenedAt > b.State.LastOpenedAt
		}
		if a.AddedAt != b.AddedAt {
			return a.AddedAt > b.AddedAt
		}
		if a.Title != b.Title {
			return a.Title < b.Title
		}
		return a.ID < b.ID
	})
	return out
}

// FilePath returns the absolute path of a book's PDF.
func (l *Library) FilePath(id string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, err := l.book(id)
	if err != nil {
		return "", err
	}
	if b.Missing {
		return "", userErr("文件已从设备移除")
	}
	return filepath.Join(l.opt.BooksDir, filepath.FromSlash(b.File)), nil
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// SetMeta changes title or author. Empty values are left alone.
func (l *Library) SetMeta(id, title, author string) error {
	l.mu.Lock()
	b, err := l.book(id)
	if err != nil {
		l.mu.Unlock()
		return err
	}
	ov := l.data.Overrides[id]
	if ov == nil {
		ov = &Override{}
		l.data.Overrides[id] = ov
	}
	if t := strings.TrimSpace(title); t != "" {
		b.Title = clip(t, 200)
		ov.Title = b.Title
	}
	if a := strings.TrimSpace(author); a != "" {
		b.Author = clip(a, 120)
		ov.Author = b.Author
	}
	b.Cover.Rev++
	err = l.saveLocked()
	l.mu.Unlock()
	l.changed("meta")
	return err
}

// ---- covers ------------------------------------------------------------------

// SetCoverStyle selects one of the generated cover designs.
func (l *Library) SetCoverStyle(id string, style int) error {
	l.mu.Lock()
	b, err := l.book(id)
	if err != nil {
		l.mu.Unlock()
		return err
	}
	if style < 0 || style >= len(CoverStyles) {
		l.mu.Unlock()
		return userErr("未知的封面样式")
	}
	b.Cover = Cover{Kind: "default", Style: style, Rev: b.Cover.Rev + 1}
	l.dropCoverLocked(id)
	err = l.saveLocked()
	l.mu.Unlock()
	l.changed("cover")
	return err
}

// storeCover caches a cover picture as PNG.
func (l *Library) storeCover(id string, img *image.Gray) error {
	if img == nil || img.Bounds().Empty() {
		return userErr("封面图片格式不正确")
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return err
	}
	return l.opt.Cache.WriteFile("covers/"+id+".png", buf.Bytes())
}

// CoverW and CoverH are the size of a stored cover picture (3:4).
const CoverW, CoverH = 432, 576

// How a page becomes a cover picture of the 3:4 shape.
const (
	coverTop    = iota // fill the shape, keep the top of the page (a page of a book)
	coverMiddle        // fill the shape, keep the middle (a picture from the covers folder)
	coverWhole         // show the whole page, on white (the first page of a copybook)
)

// coverOfOpen draws a page of the open document as a cover picture.
func coverOfOpen(client *pdf.Client, page, how int) (*image.Gray, error) {
	pw, ph, err := client.PageSize(page)
	if err != nil {
		return nil, err
	}
	if pw <= 0 || ph <= 0 {
		return nil, errors.New("empty page")
	}
	width := CoverW
	switch tall := float64(width) * ph / pw; {
	case how == coverWhole && tall > CoverH: // narrower than 3:4: the height has to fit
		width = max(16, int(CoverH*pw/ph))
	case how != coverWhole && tall < CoverH: // wider than 3:4: the height has to fill
		width = min(4*CoverW, int(math.Ceil(CoverH*pw/ph)))
	}
	img, err := client.Render(page, width)
	if err != nil {
		return nil, err
	}
	out := image.NewGray(image.Rect(0, 0, CoverW, CoverH))
	for i := range out.Pix {
		out.Pix[i] = 0xFF
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	sx, dx := max(0, (w-CoverW)/2), max(0, (CoverW-w)/2)
	sy, dy := 0, max(0, (CoverH-h)/2)
	if how == coverMiddle {
		sy = max(0, (h-CoverH)/2)
	}
	for y := 0; y < min(h, CoverH); y++ {
		copy(out.Pix[(dy+y)*out.Stride+dx:(dy+y)*out.Stride+dx+min(w, CoverW)], img.Pix[(sy+y)*img.Stride+sx:])
	}
	return out, nil
}

// SetCoverFromPage uses a page of the book as its cover.
func (l *Library) SetCoverFromPage(id string, page int) error {
	path, err := l.FilePath(id)
	if err != nil {
		return err
	}
	client := pdf.New(l.opt.Helper)
	defer client.Close()
	if _, err := client.Open(path); err != nil {
		return err
	}
	img, err := coverOfOpen(client, page, coverTop)
	if err != nil {
		return err
	}
	return l.SetCoverPage(id, page, img)
}

type coverJob struct{ id, rel, src, key string }

func coverKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// planCoversLocked matches the pictures of the gallery to the books by name:
// a picture named like the file of a book (without the extension), or else
// like its title, becomes the cover of that book when it appears or changes.
// That happens once for each state of the picture: a cover chosen on the
// device afterwards stays, and so does the cover when the picture is removed
// (the book has its own copy). It returns the covers to make, and whether
// the index changed.
func (l *Library) planCoversLocked(covers []walkEntry) (jobs []coverJob, changed bool) {
	byName := map[string]walkEntry{}
	for _, e := range covers { // sorted by path: the first of two equal names wins
		if key := coverKey(core.BaseName(e.name)); byName[key].rel == "" {
			byName[key] = e
		}
	}
	for id, b := range l.data.Books {
		if b.Missing {
			continue
		}
		e, ok := byName[coverKey(core.BaseName(b.FileName))]
		if !ok {
			e, ok = byName[coverKey(b.Title)]
		}
		if !ok {
			if b.CoverSrc != "" { // the picture is gone: one put there later counts as new
				b.CoverSrc = ""
				changed = true
			}
			continue
		}
		src := fmt.Sprintf("%s|%d|%d", e.rel, e.size, e.mtimeMs)
		if b.CoverSrc != src {
			jobs = append(jobs, coverJob{id: id, rel: e.rel, src: src, key: pictureKey(e)})
		}
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].id < jobs[j].id })
	return jobs, changed
}

// applyCover makes a picture of the gallery the cover of the book it is
// named after.
func (l *Library) applyCover(j coverJob) {
	img := l.GalleryImage(j.key)
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.data.Books[j.id]
	if b == nil {
		return
	}
	b.CoverSrc = j.src // also for a picture that cannot be read: it is not tried again
	if img == nil {
		return // reported when the gallery was built
	}
	if err := l.storeCoverCopyLocked(j.id, img); err != nil {
		l.errorf("covers", "cannot use cover picture", "file", j.rel, "error", err.Error())
		return
	}
	b.Cover = Cover{Kind: "file", Style: b.Cover.Style, Rev: b.Cover.Rev + 1}
	l.info("covers", "cover picture applied", "file", j.rel, "id", j.id)
}

// DeleteBook removes the file of a book from the device. Reading position,
// notes and handwriting stay in the data store: putting the same file back
// brings them back, exactly as after removing the file on a computer.
func (l *Library) DeleteBook(id string) error {
	l.scanMu.Lock() // not while a scan walks the folder
	defer l.scanMu.Unlock()
	l.mu.Lock()
	b, err := l.book(id)
	if err != nil {
		l.mu.Unlock()
		return err
	}
	rels := []string{}
	for rel, fe := range l.data.Files { // the same content may lie in two places
		if fe.ID == id {
			rels = append(rels, rel)
		}
	}
	if len(rels) == 0 && !b.Missing {
		rels = append(rels, b.File)
	}
	for _, rel := range rels {
		// one regular file inside the Books folder, never a directory
		if err := os.Remove(filepath.Join(l.opt.BooksDir, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
			l.mu.Unlock()
			return UserError{i18n.T("无法删除文件：") + err.Error()}
		}
		delete(l.data.Files, rel)
	}
	b.Missing, b.Indexed = true, false
	b.Cover = Cover{Kind: "default", Style: b.Cover.Style, Rev: b.Cover.Rev + 1}
	b.CoverSrc = ""
	l.dropCoverLocked(id)
	l.opt.Cache.Remove("text/" + id + ".json")
	delete(l.text, id)
	err = l.saveLocked()
	l.mu.Unlock()
	l.info("library", "book deleted", "id", id, "files", len(rels))
	l.changed("deleted")
	return err
}

// CopyView is how a copybook is shown: the enlargement and the part of the
// page in the middle of the screen.
type CopyView struct {
	Zoom int     `json:"zoom"` // percent of "the whole page fits"
	X    float64 `json:"x"`    // centre of the screen, as a fraction of the page
	Y    float64 `json:"y"`
	// Order is the reading order of a wide scroll: "ltr" for left to
	// right; "" for right to left, the order of Chinese calligraphy.
	Order string `json:"order,omitempty"`
}

// GetCopyView returns the stored view of a copybook (found = false: none yet).
func (l *Library) GetCopyView(id string) (v CopyView, found bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	found, _ = l.opt.Data.ReadJSON("books/"+id+"/copybook.json", &v)
	return v, found
}

// SetCopyView stores the view of a copybook.
func (l *Library) SetCopyView(id string, v CopyView) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := l.book(id); err != nil {
		return err
	}
	return l.opt.Data.WriteJSON("books/"+id+"/copybook.json", &v)
}

// BookView is how the pages of a book are shown: the enlargement and the
// part of an enlarged page that is on the screen, for the upright screen and
// for the one that lies on its side. They differ: a page is far larger on
// the second, and what is comfortable on one is not on the other.
type BookView struct {
	Portrait  PageView `json:"portrait"`
	Landscape PageView `json:"landscape"`
}

// PageView is the view for one direction of the screen.
type PageView struct {
	Zoom int     `json:"zoom"` // percent of the plain layout (see core.ReadLayout); 0 = not set
	X    float64 `json:"x"`    // the middle of the screen, as a fraction of the page's width
}

// GetBookView returns the stored view of a book (the zero value: none yet).
func (l *Library) GetBookView(id string) (v BookView) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = l.opt.Data.ReadJSON("books/"+id+"/view.json", &v)
	return v
}

// SetBookView stores the view of a book.
func (l *Library) SetBookView(id string, v BookView) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := l.book(id); err != nil {
		return err
	}
	return l.opt.Data.WriteJSON("books/"+id+"/view.json", &v)
}

// SetCoverPage uses a rendered page as the cover. The image is cached as PNG.
func (l *Library) SetCoverPage(id string, page int, img *image.Gray) error {
	if img == nil || img.Bounds().Empty() {
		return userErr("封面图片格式不正确")
	}
	l.mu.Lock()
	b, err := l.book(id)
	if err != nil {
		l.mu.Unlock()
		return err
	}
	if err := l.storeCover(id, img); err != nil {
		l.mu.Unlock()
		return err
	}
	l.opt.Data.Remove(coverCopy(id))
	b.Cover = Cover{Kind: "page", Style: b.Cover.Style, Page: max(1, page), Rev: b.Cover.Rev + 1}
	err = l.saveLocked()
	l.mu.Unlock()
	l.changed("cover")
	return err
}

// CoverImage returns the cover picture of a book: its own copy of a gallery
// picture, or the cached picture of a page. Nil when the book uses a drawn
// cover (or the cache was cleared).
func (l *Library) CoverImage(id string) *image.Gray {
	if g := decodeGray(l.opt.Data.ReadFile(coverCopy(id))); g != nil {
		return g
	}
	return decodeGray(l.opt.Cache.ReadFile("covers/" + id + ".png"))
}

// ---- annotations ----------------------------------------------------------------

// NewAnnotation is the input of CreateAnnotation.
type NewAnnotation struct {
	Kind       string
	Page       int
	Text, Note string
	Start, End int
	Rects      []core.Rect
	Segment    int
	Label      string
}

// CreateAnnotation adds a highlight, note or bookmark.
func (l *Library) CreateAnnotation(id string, in NewAnnotation) (core.Annotation, error) {
	l.mu.Lock()
	b, err := l.book(id)
	if err != nil {
		l.mu.Unlock()
		return core.Annotation{}, err
	}
	if in.Page < 1 || in.Page > b.PageCount {
		l.mu.Unlock()
		return core.Annotation{}, userErr("页码超出范围")
	}
	now := nowISO()
	it := core.Annotation{ID: newID("a"), Kind: in.Kind, Page: in.Page, CreatedAt: now, UpdatedAt: now}
	switch in.Kind {
	case "highlight":
		text := strings.TrimSpace(in.Text)
		if text == "" {
			l.mu.Unlock()
			return it, userErr("高亮内容为空")
		}
		it.Text, it.Note = clip(text, 4000), clip(in.Note, 4000)
		it.Start, it.End = max(0, in.Start), max(in.Start, in.End)
		if len(in.Rects) > 200 {
			in.Rects = in.Rects[:200]
		}
		it.Rects = in.Rects
	case "note":
		note := strings.TrimSpace(in.Note)
		if note == "" {
			l.mu.Unlock()
			return it, userErr("笔记内容为空")
		}
		it.Note = clip(note, 4000)
	case "bookmark":
		it.Segment = max(0, in.Segment)
		it.Label = clip(in.Label, 200)
		if it.Label == "" {
			it.Label = fmt.Sprintf(i18n.T("第 %d 页"), in.Page)
		}
	default:
		l.mu.Unlock()
		return it, userErr("未知的标注类型")
	}
	doc := l.annLocked(id)
	doc.Items = append(doc.Items, it)
	err = l.opt.Data.WriteJSON("books/"+id+"/annotations.json", &doc)
	l.mu.Unlock()
	l.changed("annotations")
	return it, err
}

// UpdateAnnotation changes the note (or the label of a bookmark).
func (l *Library) UpdateAnnotation(id, annID, note string) error {
	if page, noteID, ok := parseInkID(annID); ok {
		return l.editInkNote(id, page, noteID, &note)
	}
	l.mu.Lock()
	if _, err := l.book(id); err != nil {
		l.mu.Unlock()
		return err
	}
	doc := l.annLocked(id)
	found := false
	for i := range doc.Items {
		it := &doc.Items[i]
		if it.ID != annID {
			continue
		}
		found = true
		note = clip(note, 4000)
		switch it.Kind {
		case "note":
			if strings.TrimSpace(note) == "" {
				l.mu.Unlock()
				return userErr("笔记内容为空")
			}
			it.Note = note
		case "bookmark":
			if note != "" {
				it.Label = clip(note, 200)
			}
		default:
			it.Note = note
		}
		it.UpdatedAt = nowISO()
	}
	if !found {
		l.mu.Unlock()
		return userErr("找不到这条标注")
	}
	err := l.opt.Data.WriteJSON("books/"+id+"/annotations.json", &doc)
	l.mu.Unlock()
	l.changed("annotations")
	return err
}

// DeleteAnnotation removes an annotation; "ink-<page>" clears a handwritten
// page, "ink-<page>-<note>" removes one of its notes.
func (l *Library) DeleteAnnotation(id, annID string) error {
	if page, noteID, ok := parseInkID(annID); ok {
		if noteID == "" {
			return l.SetInkNotes(id, page, nil)
		}
		return l.editInkNote(id, page, noteID, nil)
	}
	l.mu.Lock()
	if _, err := l.book(id); err != nil {
		l.mu.Unlock()
		return err
	}
	doc := l.annLocked(id)
	idx := -1
	for i, it := range doc.Items {
		if it.ID == annID {
			idx = i
		}
	}
	if idx < 0 {
		l.mu.Unlock()
		return userErr("找不到这条标注")
	}
	doc.Items = append(doc.Items[:idx], doc.Items[idx+1:]...)
	err := l.opt.Data.WriteJSON("books/"+id+"/annotations.json", &doc)
	l.mu.Unlock()
	l.changed("annotations")
	return err
}

func round5(v float64) float64 {
	if v != v { // NaN
		return 0
	}
	return float64(int64(v*1e5+0.5)) / 1e5
}

// BookAnnotations returns the annotations and handwriting of one book.
func (l *Library) BookAnnotations(id string) ([]core.Annotation, map[int]*InkPage) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ink := map[int]*InkPage{}
	for k, v := range l.inkLocked(id).Pages {
		if p, err := strconv.Atoi(k); err == nil {
			ink[p] = v
		}
	}
	return l.annLocked(id).Items, ink
}

// AllAnnotations is the flat list across the library (or one book), newest first.
func (l *Library) AllAnnotations(bookID string) []core.Annotation {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []core.Annotation
	for _, b := range l.data.Books {
		if b.Missing || (bookID != "" && b.ID != bookID) {
			continue
		}
		deco := func(it core.Annotation) core.Annotation {
			it.BookID, it.BookTitle, it.BookAuthor, it.BookType = b.ID, b.Title, b.Author, b.Type
			return it
		}
		for _, it := range l.annLocked(b.ID).Items {
			out = append(out, deco(it))
		}
		for _, it := range inkAnnotations(l.inkLocked(b.ID)) {
			out = append(out, deco(it))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := core.FirstNonEmpty(out[i].UpdatedAt, out[i].CreatedAt), core.FirstNonEmpty(out[j].UpdatedAt, out[j].CreatedAt)
		if a != b {
			return a > b
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// ---- search --------------------------------------------------------------------

func (l *Library) loadTextLocked(id string) [][]rune {
	if v, ok := l.text[id]; ok {
		return v
	}
	var doc textDoc
	_, _ = l.opt.Cache.ReadJSON("text/"+id+".json", &doc)
	pages := make([][]rune, len(doc.Pages))
	for i, p := range doc.Pages {
		pages[i] = []rune(p)
	}
	l.text[id] = pages
	l.textKeys = append(l.textKeys, id)
	for len(l.textKeys) > 6 { // bounded: text of at most six books stays in memory
		delete(l.text, l.textKeys[0])
		l.textKeys = l.textKeys[1:]
	}
	return pages
}

// BodyHit is a full-text match on one page.
type BodyHit struct {
	BookID, BookTitle, BookType string
	Page, Count                 int
	Snippet                     core.Snippet
}

// NoteHit is a match inside a note, highlight or bookmark.
type NoteHit struct {
	core.Annotation
	Snippet core.Snippet
}

// SearchResult groups the matches of a query.
type SearchResult struct {
	Query     string
	Books     []Card
	Body      []BodyHit
	Notes     []NoteHit
	Bookmarks []NoteHit
	Truncated bool
	Indexing  bool
}

// Search looks for a query. scope: all | title | body | notes | bookmarks.
func (l *Library) Search(query, scope, bookID string, limit int) SearchResult {
	q := core.NormalizeQuery(query)
	fq := core.Fold(q)
	res := SearchResult{Query: q, Indexing: l.IsIndexing()}
	if len(fq) == 0 {
		return res
	}
	if limit <= 0 {
		limit = 120
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	var books []*Book
	for _, b := range l.data.Books {
		if !b.Missing && (bookID == "" || b.ID == bookID) {
			books = append(books, b)
		}
	}
	sort.Slice(books, func(i, j int) bool { return books[i].Title+books[i].ID < books[j].Title+books[j].ID })
	if scope == "all" || scope == "title" {
		for _, b := range books {
			if core.Contains(b.Title, fq) || core.Contains(b.Author, fq) {
				res.Books = append(res.Books, l.cardLocked(b))
			}
		}
	}
	if scope == "all" || scope == "notes" || scope == "bookmarks" {
		for _, b := range books {
			for _, it := range l.annLocked(b.ID).Items {
				it.BookID, it.BookTitle, it.BookType = b.ID, b.Title, b.Type
				if it.Kind == "bookmark" {
					if scope != "notes" && (core.Contains(it.Label, fq) || core.Contains(b.Title, fq)) {
						res.Bookmarks = append(res.Bookmarks, NoteHit{Annotation: it})
					}
					continue
				}
				if scope == "bookmarks" {
					continue
				}
				hay := []rune(it.Note + "\n" + it.Text)
				if idx := core.IndexRunes(core.Fold(string(hay)), fq, 0); idx >= 0 {
					res.Notes = append(res.Notes, NoteHit{Annotation: it, Snippet: core.MakeSnippet(hay, idx, len(fq), 36)})
				}
			}
			if scope == "bookmarks" {
				continue
			}
			for _, it := range inkAnnotations(l.inkLocked(b.ID)) { // the typed text of handwritten notes
				if it.Note == "" {
					continue
				}
				it.BookID, it.BookTitle, it.BookType = b.ID, b.Title, b.Type
				hay := []rune(it.Note)
				if idx := core.IndexRunes(core.Fold(it.Note), fq, 0); idx >= 0 {
					res.Notes = append(res.Notes, NoteHit{Annotation: it, Snippet: core.MakeSnippet(hay, idx, len(fq), 36)})
				}
			}
		}
	}
	if scope == "all" || scope == "body" {
	outer:
		for _, b := range books {
			for i, raw := range l.loadTextLocked(b.ID) {
				hits := core.FindAll(core.Fold(string(raw)), fq, 20)
				if len(hits) == 0 {
					continue
				}
				res.Body = append(res.Body, BodyHit{BookID: b.ID, BookTitle: b.Title, BookType: b.Type, Page: i + 1, Count: len(hits), Snippet: core.MakeSnippet(raw, hits[0], len(fq), 36)})
				if len(res.Body) >= limit {
					res.Truncated = true
					break outer
				}
			}
		}
	}
	return res
}

// ---- export --------------------------------------------------------------------

// Exported describes a written export file.
type Exported struct {
	Name, Path, Format string
	Bytes, ItemCount   int
}

// ExportNotes writes all notes (or those of one book) to the Exports folder.
func (l *Library) ExportNotes(format, bookID string) (Exported, error) {
	items := l.AllAnnotations(bookID)
	content, ext, err := core.ExportNotes(items, format, nowISO())
	if err != nil {
		return Exported{}, userErr("不支持的导出格式")
	}
	stamp := time.Now().Format("20060102-150405")
	name := fmt.Sprintf("readeros-notes-%s.%s", stamp, ext)
	for n := 2; ; n++ {
		if _, err := os.Stat(filepath.Join(l.opt.ExportsDir, name)); err != nil {
			break
		}
		name = fmt.Sprintf("readeros-notes-%s-%d.%s", stamp, n, ext)
	}
	path := filepath.Join(l.opt.ExportsDir, name)
	if err := store.AtomicWrite(path, []byte(content), 0o644); err != nil {
		return Exported{}, err
	}
	l.info("export", "notes exported", "name", name, "format", format, "items", len(items))
	return Exported{Name: name, Path: path, Format: format, Bytes: len(content), ItemCount: len(items)}, nil
}

// Stats returns scanner counters.
func (l *Library) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

// BooksDir is the watched content directory.
func (l *Library) BooksDir() string { return l.opt.BooksDir }

// pruneMissingLocked forgets the records of books whose file is gone and
// that hold nothing of the user's: never opened, no notes, no ink, no view,
// no title, cover or group chosen on the device. Such a record restores
// nothing when the file comes back (it is found again as a new book), but
// every one of them was kept in library.json forever: after the game
// records were reorganized, 1854 of 9511 records were of files that no
// longer existed. It returns how many were forgotten.
func (l *Library) pruneMissingLocked() int {
	n := 0
	for id, b := range l.data.Books {
		if !b.Missing || b.SectionSet || l.data.Overrides[id] != nil || (b.Cover.Kind != "" && b.Cover.Kind != "default") {
			continue
		}
		if l.opt.Data.Exists("books/" + id) {
			continue // reading state, notes, ink or a view of its own
		}
		delete(l.data.Books, id)
		n++
	}
	return n
}
