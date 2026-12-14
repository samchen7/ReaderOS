package library

import (
	"image"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"readeros/internal/fixture"
	"readeros/internal/store"
)

// repoRoot finds the project root (the directory holding fixtures/).
func repoRoot(t testing.TB) string {
	_, file, _, _ := runtime.Caller(0)
	dir := filepath.Dir(file)
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "fixtures", "books")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatal("fixtures not found")
	return ""
}

func helper(t testing.TB) string {
	p := filepath.Join(repoRoot(t), "build", "bin", "host", "readeros-pdf")
	if _, err := os.Stat(p); err != nil {
		t.Skip("host PDF helper not built: run scripts/device/build.sh")
	}
	return p
}

func copyFile(t testing.TB, from, to string) {
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func newLib(t testing.TB, seed bool) (*Library, string) {
	dir := t.TempDir()
	data, _ := store.New(filepath.Join(dir, "data"))
	cache, _ := store.New(filepath.Join(dir, "cache"))
	books := filepath.Join(dir, "Books")
	_ = os.MkdirAll(books, 0o755)
	if seed {
		if err := fixture.Seed(books, filepath.Join(repoRoot(t), "fixtures"), false); err != nil {
			t.Fatal(err)
		}
	}
	l, err := Open(Options{Data: data, Cache: cache, BooksDir: books, ExportsDir: filepath.Join(dir, "Exports"), Helper: helper(t)})
	if err != nil {
		t.Fatal(err)
	}
	// The indexer writes into the cache: it has to be done before the
	// temporary directory is removed, or the removal fails now and then.
	t.Cleanup(l.WaitIndexed)
	return l, dir
}

func find(t testing.TB, l *Library, title string) Card {
	for _, c := range l.List() {
		if strings.Contains(c.Title, title) {
			return c
		}
	}
	t.Fatalf("book %q not found", title)
	return Card{}
}

func TestScanClassifiesAndCaches(t *testing.T) {
	l, dir := newLib(t, true)
	_ = os.WriteFile(filepath.Join(dir, "Books", "._junk.pdf"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "Books", "copying.pdf.part"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "Books", "broken.pdf"), []byte("this is not a pdf at all"), 0o644)
	changed, parsed := l.Scan("test")
	if !changed || parsed != 6 {
		t.Fatalf("changed=%v parsed=%d", changed, parsed)
	}
	l.WaitIndexed()
	cards := l.List()
	if len(cards) != 5 {
		t.Fatalf("books: %d", len(cards))
	}
	types := map[string]int{}
	for _, c := range cards {
		types[c.Type]++
		if c.PageCount < 1 || c.PageW <= 0 || !c.Indexed {
			t.Errorf("incomplete record: %+v", c.Book)
		}
	}
	if types["score"] != 2 || types["book"] != 3 {
		t.Fatalf("types: %v", types)
	}
	if c := find(t, l, "纸上的光"); c.Author != "林默" || !c.TextLayer {
		t.Errorf("metadata: %+v", c.Book)
	}
	if c := find(t, l, "旧年历"); c.TextLayer {
		t.Errorf("scanned book must have no text layer: %+v", c.Book)
	}
	before := l.Stats()
	changed, parsed = l.Scan("again")
	if changed || parsed != 0 {
		t.Fatalf("second scan: changed=%v parsed=%d", changed, parsed)
	}
	if l.Stats().FilesParsed != before.FilesParsed {
		t.Fatal("second scan parsed PDFs again")
	}
}

func TestRenameKeepsNotesAndRemovalKeepsRecord(t *testing.T) {
	l, dir := newLib(t, true)
	l.Scan("t")
	c := find(t, l, "纸上的光")
	if _, err := l.CreateAnnotation(c.ID, NewAnnotation{Kind: "note", Page: 1, Note: "keep me"}); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "Books", c.File)
	_ = os.MkdirAll(filepath.Join(dir, "Books", "sub"), 0o755)
	moved := filepath.Join(dir, "Books", "sub", "renamed.pdf")
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	l.Scan("t")
	c2, err := l.Card(c.ID)
	if err != nil || c2.Missing || c2.File != "sub/renamed.pdf" || c2.Counts.Notes != 1 {
		t.Fatalf("after rename: %+v err=%v", c2, err)
	}
	// the name given on the computer is the name on the device
	if c2.Title != "renamed" || c2.Author != "" {
		t.Errorf("after rename: title %q author %q, want the new name and no author", c2.Title, c2.Author)
	}
	// ...but not when the title was typed on the device
	if err := l.SetMeta(c.ID, "My title", ""); err != nil {
		t.Fatal(err)
	}
	again := filepath.Join(dir, "Books", "sub", "第二个名字 - 作者乙.pdf")
	if err := os.Rename(moved, again); err != nil {
		t.Fatal(err)
	}
	l.Scan("t")
	c2, _ = l.Card(c.ID)
	if c2.Title != "My title" || c2.Author != "作者乙" || c2.Counts.Notes != 1 {
		t.Errorf("after a second rename: title %q author %q notes %d", c2.Title, c2.Author, c2.Counts.Notes)
	}
	moved = again
	_ = os.Remove(moved)
	l.Scan("t")
	if len(l.List()) != 4 {
		t.Fatalf("removed book still listed")
	}
	copyFile(t, filepath.Join(repoRoot(t), "fixtures", "books", "纸上的光 - 林默.pdf"), old)
	l.Scan("t")
	c3, _ := l.Card(c.ID)
	if c3.Missing || c3.Counts.Notes != 1 {
		t.Fatalf("notes lost after re-adding: %+v", c3)
	}
}

func TestStateAnnotationsInkSearchExport(t *testing.T) {
	l, dir := newLib(t, true)
	l.Scan("t")
	l.WaitIndexed()
	c := find(t, l, "Lighthouse")
	page := 2
	if _, err := l.PatchState(c.ID, StatePatch{Page: &page, Opened: true}); err != nil {
		t.Fatal(err)
	}
	bad := 9999
	if _, err := l.PatchState(c.ID, StatePatch{Page: &bad}); err == nil {
		t.Fatal("out of range page accepted")
	}
	if l.List()[0].ID != c.ID {
		t.Fatal("most recently opened book must be first")
	}
	h, err := l.CreateAnnotation(c.ID, NewAnnotation{Kind: "highlight", Page: 1, Text: "lighthouse keeper", Note: "nice"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.CreateAnnotation(c.ID, NewAnnotation{Kind: "bookmark", Page: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.CreateAnnotation(c.ID, NewAnnotation{Kind: "note", Page: 1, Note: "  "}); err == nil {
		t.Fatal("empty note accepted")
	}
	if err := l.SetInk(c.ID, 1, []Stroke{{W: 0.003, Pts: [][2]float64{{0.1, 0.1}, {0.2, 0.2}}}, {W: 9, Pts: nil}}); err != nil {
		t.Fatal(err)
	}
	card, _ := l.Card(c.ID)
	if card.Counts != (Counts{Notes: 1, Highlights: 1, Bookmarks: 1, Ink: 1}) || !card.HasNotes {
		t.Fatalf("counts: %+v", card.Counts)
	}
	if err := l.UpdateAnnotation(c.ID, h.ID, "changed"); err != nil {
		t.Fatal(err)
	}
	all := l.AllAnnotations("")
	if len(all) != 3 {
		t.Fatalf("all annotations: %d", len(all))
	}
	res := l.Search("lighthouse", "all", "", 0)
	if len(res.Books) != 1 || len(res.Body) == 0 || len(res.Notes) != 1 {
		t.Fatalf("search: books=%d body=%d notes=%d", len(res.Books), len(res.Body), len(res.Notes))
	}
	if res.Body[0].Snippet.Match == "" || !strings.EqualFold(res.Body[0].Snippet.Match, "lighthouse") {
		t.Fatalf("snippet: %+v", res.Body[0].Snippet)
	}
	if r := l.Search("光", "body", "", 0); len(r.Body) == 0 {
		t.Fatal("CJK body search found nothing")
	}
	if r := l.Search("   ", "all", "", 0); len(r.Books)+len(r.Body) != 0 {
		t.Fatal("empty query matched")
	}
	for _, f := range []string{"txt", "md", "json"} {
		ex, err := l.ExportNotes(f, "")
		if err != nil || ex.ItemCount != 3 || ex.Bytes == 0 {
			t.Fatalf("export %s: %+v %v", f, ex, err)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "Exports", ex.Name))
		if !strings.Contains(string(data), "lighthouse keeper") {
			t.Errorf("export %s lacks the highlight", f)
		}
	}
	if _, err := l.ExportNotes("docx", ""); err == nil {
		t.Fatal("bad format accepted")
	}
	if err := l.DeleteAnnotation(c.ID, "ink-1"); err != nil {
		t.Fatal(err)
	}
	if err := l.DeleteAnnotation(c.ID, h.ID); err != nil {
		t.Fatal(err)
	}
	if card, _ := l.Card(c.ID); card.Counts.Ink != 0 || card.Counts.Highlights != 0 {
		t.Fatalf("after delete: %+v", card.Counts)
	}
}

func TestCoversMetaAndPersistence(t *testing.T) {
	l, dir := newLib(t, true)
	l.Scan("t")
	c := find(t, l, "纸上的光")
	if err := l.SetCoverStyle(c.ID, 99); err == nil {
		t.Fatal("bad style accepted")
	}
	if err := l.SetCoverStyle(c.ID, 2); err != nil {
		t.Fatal(err)
	}
	img := image.NewGray(image.Rect(0, 0, 40, 60))
	if err := l.SetCoverPage(c.ID, 1, img); err != nil {
		t.Fatal(err)
	}
	if g := l.CoverImage(c.ID); g == nil || g.Bounds().Dx() != 40 {
		t.Fatal("page cover not cached")
	}
	if err := l.SetMeta(c.ID, "新标题", ""); err != nil {
		t.Fatal(err)
	}
	l.WaitIndexed()
	// A new process: everything is read back from disk, nothing is parsed again.
	data, _ := store.New(filepath.Join(dir, "data"))
	cache, _ := store.New(filepath.Join(dir, "cache"))
	l2, err := Open(Options{Data: data, Cache: cache, BooksDir: filepath.Join(dir, "Books"), ExportsDir: filepath.Join(dir, "Exports"), Helper: helper(t)})
	if err != nil {
		t.Fatal(err)
	}
	if _, parsed := l2.Scan("boot"); parsed != 0 {
		t.Fatalf("restart parsed %d files", parsed)
	}
	c2, _ := l2.Card(c.ID)
	if c2.Type != "book" || c2.Title != "新标题" || c2.Cover.Kind != "page" {
		t.Fatalf("not persisted: %+v", c2.Book)
	}
	// Clearing the cache only costs a re-index; user data is untouched.
	_ = os.RemoveAll(filepath.Join(dir, "cache", "text"))
	l2.Scan("cache-cleared")
	l2.WaitIndexed()
	if r := l2.Search("光", "body", "", 0); len(r.Body) == 0 {
		t.Fatal("text index was not rebuilt")
	}
}

// The record of a removed file is forgotten when it holds nothing of the
// user's; one with a reading state is kept, so that the state comes back
// with the file.
func TestRemovedRecordsWithoutUserDataAreForgotten(t *testing.T) {
	l, dir := newLib(t, true)
	l.Scan("t")
	read, plain := find(t, l, "纸上的光"), find(t, l, "旧年历")
	page := 2
	if _, err := l.PatchState(read.ID, StatePatch{Page: &page, Opened: true}); err != nil {
		t.Fatal(err)
	}
	keepRead, keepPlain := filepath.Join(t.TempDir(), "a.pdf"), filepath.Join(t.TempDir(), "b.pdf")
	copyFile(t, filepath.Join(dir, "Books", read.File), keepRead)
	copyFile(t, filepath.Join(dir, "Books", plain.File), keepPlain)
	_ = os.Remove(filepath.Join(dir, "Books", read.File))
	_ = os.Remove(filepath.Join(dir, "Books", plain.File))
	l.Scan("t")
	if c, err := l.Card(read.ID); err != nil || !c.Missing {
		t.Fatalf("a book that was read keeps its record: %+v %v", c, err)
	}
	if _, err := l.Card(plain.ID); err == nil {
		t.Fatal("a book never opened is forgotten when its file is gone")
	}
	copyFile(t, keepRead, filepath.Join(dir, "Books", read.File))
	copyFile(t, keepPlain, filepath.Join(dir, "Books", plain.File))
	l.Scan("t")
	if c, _ := l.Card(read.ID); c.Missing || c.State.Page != 2 {
		t.Fatalf("the reading state comes back with the file: %+v", c)
	}
	if c := find(t, l, "旧年历"); c.Missing {
		t.Fatalf("the other one is found again as a book: %+v", c)
	}
}
