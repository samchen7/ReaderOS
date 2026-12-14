package library

import (
	"encoding/json"
	"image"
	"os"
	"path/filepath"
	"testing"

	"readeros/internal/fixture"
	"readeros/internal/pdf"
	"readeros/internal/store"
)

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// reopen opens a second library on the directories of an earlier one.
func reopen(t testing.TB, dir string) *Library {
	data, _ := store.New(filepath.Join(dir, "data"))
	cache, _ := store.New(filepath.Join(dir, "cache"))
	l, err := Open(Options{Data: data, Cache: cache, BooksDir: filepath.Join(dir, "Books"), ExportsDir: filepath.Join(dir, "Exports"), Helper: helper(t)})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// The folder decides: the same file is a book, a score or a copybook
// depending on where it lies, and keeps its identity when it is moved.
func TestTheFolderDecidesTheType(t *testing.T) {
	l, dir := newLib(t, true)
	books := filepath.Join(dir, "Books")
	for _, name := range []string{"Scores", "Copybooks", "Gallery"} {
		if fi, err := os.Stat(filepath.Join(books, name)); err != nil || !fi.IsDir() {
			t.Fatalf("sorting folder %s was not created", name)
		}
	}
	l.Scan("test")
	l.WaitIndexed()
	c := find(t, l, "纸上的光")
	if c.Type != "book" {
		t.Fatalf("in the Books folder: %s", c.Type)
	}
	if _, err := l.CreateAnnotation(c.ID, NewAnnotation{Kind: "note", Page: 1, Note: "n"}); err != nil {
		t.Fatal(err)
	}
	// a name that the old versions took for a piano score is a book now
	copyFile(t, filepath.Join(books, "Scores", "Sonatina in G - Piano Score.pdf"), filepath.Join(books, "Another - Piano Score.pdf"))
	for _, step := range []struct{ to, want string }{
		{"Scores/x.pdf", "score"},
		{"copybooks/x.pdf", "copybook"}, // the case of the folder name does not matter
		{"sub/deeper/x.pdf", "book"},
		{"Scores/album/x.pdf", "score"},
	} {
		from, _ := l.FilePath(c.ID)
		to := filepath.Join(books, filepath.FromSlash(step.to))
		if step.to == "copybooks/x.pdf" {
			to = filepath.Join(books, "Copybooks", "x.pdf")
		}
		_ = os.MkdirAll(filepath.Dir(to), 0o755)
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
		l.Scan("test")
		l.WaitIndexed()
		got, err := l.Card(c.ID)
		if err != nil || got.Type != step.want || got.Missing {
			t.Fatalf("moved to %s: type %q missing %v (%v)", step.to, got.Type, got.Missing, err)
		}
		if got.Counts.Notes != 1 {
			t.Fatalf("moved to %s: the note is gone", step.to)
		}
	}
	// the score copied into the root is the same content as the one in Scores:
	// one record, and it stays a score as long as one copy lies there
	n := 0
	for _, c := range l.List() {
		if c.Type == "score" {
			n++
		}
	}
	if n != 2 || len(l.List()) != 5 {
		t.Fatalf("scores %d of %d", n, len(l.List()))
	}
}

// An index written by a version that guessed from file names: its scores
// move into the Scores folder once, with everything that belongs to them.
func TestScoresOfOlderVersionsMoveIntoTheirFolder(t *testing.T) {
	l, dir := newLib(t, true)
	books := filepath.Join(dir, "Books")
	// as an older version left it: the score beside the books
	if err := os.Rename(filepath.Join(books, "Scores", "Sonatina in G - Piano Score.pdf"), filepath.Join(books, "Sonatina in G - Piano Score.pdf")); err != nil {
		t.Fatal(err)
	}
	l.Scan("test")
	l.WaitIndexed()
	score, byHand := find(t, l, "Sonatina"), find(t, l, "Lighthouse")
	if score.Type != "book" {
		t.Fatalf("precondition: %s", score.Type)
	}
	if _, err := l.CreateAnnotation(score.ID, NewAnnotation{Kind: "note", Page: 1, Note: "fingering"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.PatchState(score.ID, StatePatch{Page: ptr(2)}); err != nil {
		t.Fatal(err)
	}
	l.WaitIndexed()

	// rewrite the index as version 1 had it
	path := filepath.Join(dir, "data", "library.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["version"] = 1
	for id, b := range doc["books"].(map[string]any) {
		if id == score.ID || id == byHand.ID { // one by its name, one set by hand
			b.(map[string]any)["type"] = "score"
		}
	}
	raw, _ = json.Marshal(doc)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	// a file of the same name already in the Scores folder is never overwritten
	clash := filepath.Join(books, "Scores", "The Lighthouse Ledger - Mara Quill.pdf")
	if err := os.WriteFile(clash, []byte("%PDF-1.4 something else"), 0o644); err != nil {
		t.Fatal(err)
	}

	l2 := reopen(t, dir)
	l2.Scan("boot")
	l2.WaitIndexed()
	if exists(filepath.Join(books, "Sonatina in G - Piano Score.pdf")) || !exists(filepath.Join(books, "Scores", "Sonatina in G - Piano Score.pdf")) {
		t.Fatal("the score was not moved into Scores")
	}
	got, err := l2.Card(score.ID)
	if err != nil || got.Type != "score" || got.File != "Scores/Sonatina in G - Piano Score.pdf" || got.Missing {
		t.Fatalf("moved score: %+v (%v)", got.Book, err)
	}
	if got.Counts.Notes != 1 || got.State.Page != 2 {
		t.Fatalf("notes and position of the moved score: %d notes, page %d", got.Counts.Notes, got.State.Page)
	}
	// the clash: both files untouched, the book stays where it was, as a book
	if raw, _ := os.ReadFile(clash); string(raw) != "%PDF-1.4 something else" {
		t.Fatal("a file in the Scores folder was overwritten")
	}
	other, _ := l2.Card(byHand.ID)
	if !exists(filepath.Join(books, "The Lighthouse Ledger - Mara Quill.pdf")) || other.Type != "book" || other.Missing {
		t.Fatalf("book with a name clash: %+v", other.Book)
	}
	// once only: a score dragged back out is a book and stays there
	if err := os.Rename(filepath.Join(books, "Scores", "Sonatina in G - Piano Score.pdf"), filepath.Join(books, "Sonatina in G - Piano Score.pdf")); err != nil {
		t.Fatal(err)
	}
	l2.Scan("test")
	got, _ = l2.Card(score.ID)
	if got.Type != "book" || !exists(filepath.Join(books, "Sonatina in G - Piano Score.pdf")) {
		t.Fatalf("after dragging it back: %+v", got.Book)
	}
}

func ptr[T any](v T) *T { return &v }

func TestPicturesAsCopybooks(t *testing.T) {
	l, dir := newLib(t, false)
	books := filepath.Join(dir, "Books")
	if err := fixture.Seed(books, filepath.Join(repoRoot(t), "fixtures"), true); err != nil {
		t.Fatal(err)
	}
	// pictures count only in their folders; a file that only claims to be one is refused
	copyFile(t, filepath.Join(books, "Copybooks", "兰亭序字帖.png"), filepath.Join(books, "stray picture.png"))
	_ = os.WriteFile(filepath.Join(books, "Copybooks", "fake.png"), []byte("%PDF-1.4 not a picture"), 0o644)
	_ = os.WriteFile(filepath.Join(books, "Copybooks", "notes.txt"), []byte("x"), 0o644)
	l.Scan("test")
	l.WaitIndexed()
	n := map[string]int{}
	for _, c := range l.List() {
		n[c.Type]++
		if c.Type == "copybook" && (c.PageCount != 1 || c.Missing) {
			t.Fatalf("picture copybook: %+v", c.Book)
		}
	}
	if n["copybook"] != 2 || n["book"] != 3 || n["score"] != 2 || n["go"] != 3 || len(l.List()) != 10 {
		t.Fatalf("types: %v", n)
	}
	tall := find(t, l, "兰亭序")
	if tall.Cover.Kind != "page" || l.CoverImage(tall.ID) == nil {
		t.Fatalf("cover of a copybook: %+v", tall.Cover)
	}
	// nothing to search in a picture, and no index job left behind
	if l.IsIndexing() {
		t.Fatal("still indexing")
	}
	if r := l.Search("兰亭", "all", "", 10); len(r.Body) != 0 {
		t.Fatalf("search found text in a picture: %+v", r.Body)
	}

	// the view of a copybook is stored with the book
	if _, found := l.GetCopyView(tall.ID); found {
		t.Fatal("a view before any was stored")
	}
	want := CopyView{Zoom: 250, X: 0.75, Y: 0.25}
	if err := l.SetCopyView(tall.ID, want); err != nil {
		t.Fatal(err)
	}
	if err := l.SetCopyView("nope", want); err == nil {
		t.Fatal("a view stored for a book that does not exist")
	}
	l.WaitIndexed()
	l2 := reopen(t, dir)
	if got, found := l2.GetCopyView(tall.ID); !found || got != want {
		t.Fatalf("stored view: %+v %v", got, found)
	}
}

// A region is the same picture as that part of the whole page, for PDFs and
// for pictures, and is never larger than asked for.
func TestRenderRegionIsAPartOfThePage(t *testing.T) {
	root := repoRoot(t)
	for _, file := range []string{
		filepath.Join(root, "fixtures", "books", "纸上的光 - 林默.pdf"),
		filepath.Join(root, "fixtures", "copybooks", "兰亭序字帖.png"),
		filepath.Join(root, "fixtures", "copybooks", "Pangram practice sheet.jpg"),
	} {
		c := pdf.New(helper(t))
		if _, err := c.Open(file); err != nil {
			t.Fatalf("%s: %v", filepath.Base(file), err)
		}
		const width = 900
		whole, err := c.Render(1, width)
		if err != nil {
			t.Fatal(err)
		}
		r := image.Rect(200, 150, 200+480, 150+360)
		part, err := c.RenderRegion(1, width, r)
		if err != nil {
			t.Fatalf("%s: region: %v", filepath.Base(file), err)
		}
		if part.Rect.Dx() != 480 || part.Rect.Dy() != 360 {
			t.Fatalf("%s: region size %v", filepath.Base(file), part.Rect)
		}
		diff, dark := 0, 0
		for y := 1; y < 359; y++ {
			for x := 1; x < 479; x++ {
				a := int(part.GrayAt(x, y).Y)
				if a < 128 {
					dark++
				}
				// A scaled picture is sampled anew for a region: the same
				// content, up to a part of a pixel. So a pixel must lie in
				// the range of its neighbourhood in the whole page.
				lo, hi := 255, 0
				for ny := -1; ny <= 1; ny++ {
					for nx := -1; nx <= 1; nx++ {
						b := int(whole.GrayAt(r.Min.X+x+nx, r.Min.Y+y+ny).Y)
						lo, hi = min(lo, b), max(hi, b)
					}
				}
				if a < lo-24 || a > hi+24 {
					diff++
				}
			}
		}
		if diff > 480*360/200 {
			t.Fatalf("%s: the region differs from the page in %d pixels", filepath.Base(file), diff)
		}
		if dark == 0 && filepath.Ext(file) != ".pdf" {
			t.Fatalf("%s: the region is empty", filepath.Base(file))
		}
		// far enlarged: still only the pixels asked for
		big, err := c.RenderRegion(1, 12000, image.Rect(6000, 4000, 6000+1264, 4000+1680))
		if err != nil || len(big.Pix) != 1264*1680 {
			t.Fatalf("%s: enlarged region: %v", filepath.Base(file), err)
		}
		// outside the page is white, not an error; nonsense is refused
		out, err := c.RenderRegion(1, width, image.Rect(width-10, 0, width+90, 50))
		if err != nil || out.GrayAt(99, 25).Y != 255 {
			t.Fatalf("%s: beyond the page: %v", filepath.Base(file), err)
		}
		if _, err := c.RenderRegion(1, width, image.Rect(0, 0, 9000, 9000)); err == nil {
			t.Fatalf("%s: a region larger than the limit was rendered", filepath.Base(file))
		}
		if _, err := c.RenderRegion(1, width, image.Rect(0, 0, 100, 100)); err != nil {
			t.Fatalf("%s: the helper did not survive a refused request: %v", filepath.Base(file), err)
		}
		c.Close()
	}
}

func TestDeleteBook(t *testing.T) {
	l, dir := newLib(t, true)
	books := filepath.Join(dir, "Books")
	l.Scan("test")
	l.WaitIndexed()
	c := find(t, l, "纸上的光")
	file := filepath.Join(books, "纸上的光 - 林默.pdf")
	// the same content in a second place is the same book: both files go
	_ = os.MkdirAll(filepath.Join(books, "sub"), 0o755)
	copyFile(t, file, filepath.Join(books, "sub", "copy.pdf"))
	l.Scan("test")
	if _, err := l.CreateAnnotation(c.ID, NewAnnotation{Kind: "note", Page: 1, Note: "n"}); err != nil {
		t.Fatal(err)
	}
	if err := l.DeleteBook("nope"); err == nil {
		t.Fatal("deleted a book that does not exist")
	}
	if err := l.DeleteBook(c.ID); err != nil {
		t.Fatal(err)
	}
	if exists(file) || exists(filepath.Join(books, "sub", "copy.pdf")) {
		t.Fatal("a file of the deleted book is still there")
	}
	if !exists(filepath.Join(books, "sub")) || !exists(filepath.Join(books, "The Lighthouse Ledger - Mara Quill.pdf")) {
		t.Fatal("the delete removed more than the files of the book")
	}
	if len(l.List()) != 4 {
		t.Fatalf("listed after the delete: %d", len(l.List()))
	}
	r := l.Search("光", "all", "", 10)
	for _, b := range r.Books {
		if b.ID == c.ID {
			t.Fatal("the deleted book is still found by the search")
		}
	}
	for _, h := range r.Body {
		if h.BookID == c.ID {
			t.Fatal("the text of the deleted book is still found by the search")
		}
	}
	if err := l.DeleteBook(c.ID); err != nil { // a second time: nothing to do, no error
		t.Fatalf("deleting again: %v", err)
	}
	if changed, _ := l.Scan("test"); changed {
		t.Fatal("a scan after the delete found something to do")
	}
	// the same file again: the same book, with its note
	copyFile(t, filepath.Join(repoRoot(t), "fixtures", "books", "纸上的光 - 林默.pdf"), file)
	l.Scan("test")
	l.WaitIndexed()
	back, err := l.Card(c.ID)
	if err != nil || back.Missing || back.Counts.Notes != 1 {
		t.Fatalf("the book put back: %+v (%v)", back.Book, err)
	}
}
