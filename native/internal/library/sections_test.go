package library

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"readeros/internal/core"
	"readeros/internal/fixture"
)

// ---- handwritten notes ---------------------------------------------------------------------------

func line(y float64) Stroke { return Stroke{W: 0.003, Pts: [][2]float64{{0.1, y}, {0.6, y}}} }

func TestInkNotes(t *testing.T) {
	l, dir := newLib(t, true)
	l.Scan("test")
	l.WaitIndexed()
	c := find(t, l, "Lighthouse")
	file := filepath.Join(dir, "data", "books", c.ID, "ink.json")

	// a page as the versions before notes wrote it: strokes only
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	old := `{"pages":{"2":{"strokes":[{"w":0.003,"pts":[[0.1,0.1],[0.2,0.2]]},{"w":0.003,"pts":[[0.3,0.3],[0.4,0.4]]}],"createdAt":"2026-11-01T10:00:00.000Z","updatedAt":"2026-11-02T10:00:00.000Z"}}}`
	if err := os.WriteFile(file, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	notes := l.BookInk(c.ID)[2]
	if len(notes) != 1 || len(notes[0].Strokes) != 2 || notes[0].ID == "" || notes[0].CreatedAt != "2026-11-01T10:00:00.000Z" {
		t.Fatalf("old handwriting must be read as one note: %+v", notes)
	}
	if card, _ := l.Card(c.ID); card.Counts.Ink != 1 || !card.HasNotes {
		t.Fatalf("counts: %+v", card.Counts)
	}

	// a second note with text, and a text for the first
	notes[0].Text = "from before"
	notes = append(notes, InkNote{ID: NewInkNoteID(), Text: "  second  ", Strokes: []Stroke{line(0.5)}})
	if err := l.SetInkNotes(c.ID, 2, notes); err != nil {
		t.Fatal(err)
	}
	got := l.BookInk(c.ID)[2]
	if len(got) != 2 || got[0].Text != "from before" || len(got[0].Strokes) != 2 || got[1].Text != "second" || len(got[1].Strokes) != 1 || got[1].N != 1 {
		t.Fatalf("stored notes: %+v", got)
	}
	// the file still has every stroke in the one list an older version reads
	var raw struct {
		Pages map[string]struct {
			Strokes []Stroke
			Notes   []InkNote
		}
	}
	data, _ := os.ReadFile(file)
	if err := json.Unmarshal(data, &raw); err != nil || len(raw.Pages["2"].Strokes) != 3 || len(raw.Pages["2"].Notes) != 2 {
		t.Fatalf("ink.json: %s", data)
	}

	// an older version that rewrites the page with one more stroke and knows
	// nothing of notes: its stroke is found again, the notes keep theirs
	var doc map[string]map[string]map[string]any
	_ = json.Unmarshal(data, &doc)
	pg := doc["pages"]["2"]
	pg["strokes"] = append(pg["strokes"].([]any), map[string]any{"w": 0.003, "pts": [][2]float64{{0.7, 0.7}, {0.8, 0.8}}})
	data, _ = json.Marshal(doc)
	_ = os.WriteFile(file, data, 0o644)
	got = l.BookInk(c.ID)[2]
	if len(got) != 3 || len(got[0].Strokes) != 2 || len(got[1].Strokes) != 1 || len(got[2].Strokes) != 1 || got[2].Text != "" {
		t.Fatalf("strokes no note owns: %+v", got)
	}

	// in the lists: one entry per note, with its text
	var ink []core.Annotation
	for _, a := range l.AllAnnotations(c.ID) {
		if a.Kind == "ink" {
			ink = append(ink, a)
		}
	}
	if len(ink) != 3 {
		t.Fatalf("annotations: %+v", ink)
	}
	id := InkAnnotationID(2, got[1].ID)
	if err := l.UpdateAnnotation(c.ID, id, "second, edited"); err != nil {
		t.Fatal(err)
	}
	if n := l.BookInk(c.ID)[2][1]; n.Text != "second, edited" || len(n.Strokes) != 1 {
		t.Fatalf("text of an ink note: %+v", n)
	}
	if res := l.Search("edited", "notes", "", 0); len(res.Notes) != 1 {
		t.Fatalf("the text of a handwritten note is searched: %+v", res.Notes)
	}
	for _, f := range []string{"txt", "md", "json"} {
		ex, err := l.ExportNotes(f, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if text, _ := os.ReadFile(ex.Path); !strings.Contains(string(text), "second, edited") {
			t.Fatalf("export %s lacks the text of the handwritten note:\n%s", f, text)
		}
	}

	// delete one note; delete the page
	if err := l.DeleteAnnotation(c.ID, InkAnnotationID(2, got[0].ID)); err != nil {
		t.Fatal(err)
	}
	if n := l.BookInk(c.ID)[2]; len(n) != 2 || n[0].Text != "second, edited" {
		t.Fatalf("after deleting the first note: %+v", n)
	}
	if err := l.DeleteAnnotation(c.ID, "ink-2"); err != nil {
		t.Fatal(err)
	}
	if n := l.BookInk(c.ID); len(n) != 0 {
		t.Fatalf("after deleting the page's handwriting: %+v", n)
	}
	if card, _ := l.Card(c.ID); card.Counts.Ink != 0 {
		t.Fatalf("counts after delete: %+v", card.Counts)
	}
	// empty notes are not stored
	if err := l.SetInkNotes(c.ID, 1, []InkNote{{ID: "a"}, {ID: "b", Text: " "}}); err != nil || len(l.BookInk(c.ID)) != 0 {
		t.Fatalf("empty notes: %v %+v", err, l.BookInk(c.ID))
	}
	if err := l.SetInkNotes(c.ID, 999, []InkNote{{Text: "x"}}); err == nil {
		t.Fatal("a page outside the book was accepted")
	}
}

// ---- sections -------------------------------------------------------------------------------------

func TestSections(t *testing.T) {
	l, dir := newLib(t, true)
	books := filepath.Join(dir, "Books")
	src := filepath.Join(repoRoot(t), "fixtures", "books")
	// sub-folders made on the computer are sections
	_ = os.MkdirAll(filepath.Join(books, "Scores", "肖邦"), 0o755)
	_ = os.MkdirAll(filepath.Join(books, "Novels", "deeper"), 0o755)
	copyFile(t, filepath.Join(src, "钢琴谱 - C大调练习曲.pdf"), filepath.Join(books, "Scores", "肖邦", "Nocturne - Chopin.pdf"))
	copyFile(t, filepath.Join(src, "纸上的光 - 林默.pdf"), filepath.Join(books, "Novels", "deeper", "Paper Light Two.pdf"))
	// the same bytes twice would be one book: make the copies differ
	for _, p := range []string{filepath.Join(books, "Scores", "肖邦", "Nocturne - Chopin.pdf"), filepath.Join(books, "Novels", "deeper", "Paper Light Two.pdf")} {
		f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o644)
		_, _ = f.WriteString("\n% copy\n")
		_ = f.Close()
	}
	l.Scan("test")
	l.WaitIndexed()
	noct, light := find(t, l, "Nocturne"), find(t, l, "Paper Light Two")
	if noct.Type != core.TypeScore || noct.Section != "肖邦" || light.Type != core.TypeBook || light.Section != "Novels" {
		t.Fatalf("sections from folders: %q (%s) %q (%s)", noct.Section, noct.Type, light.Section, light.Type)
	}
	if s := l.Sections(core.TypeScore); len(s) != 1 || s[0] != (SectionInfo{"肖邦", 1}) {
		t.Fatalf("score sections: %+v", s)
	}
	if s := l.Sections(core.TypeGo); len(s) != 0 {
		t.Fatalf("another type has its own sections: %+v", s)
	}

	// made on the device: listed first, in the order they were made
	for _, name := range []string{"Etudes", "  Bach   Inventions "} {
		if err := l.AddSection(core.TypeScore, name); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"", "   ", "a/b", strings.Repeat("长", 31), "etudes", "肖邦"} {
		if err := l.AddSection(core.TypeScore, bad); err == nil {
			t.Fatalf("section name %q accepted", bad)
		}
	}
	s := l.Sections(core.TypeScore)
	if len(s) != 3 || s[0].Name != "Etudes" || s[1].Name != "Bach Inventions" || s[2].Name != "肖邦" || s[0].Count != 0 {
		t.Fatalf("sections: %+v", s)
	}

	// a choice on the device wins over the folder; the file stays where it is
	son := find(t, l, "Sonatina")
	if err := l.SetBookSection(son.ID, "etudes"); err != nil {
		t.Fatal(err)
	}
	if err := l.SetBookSection(noct.ID, "Etudes"); err != nil {
		t.Fatal(err)
	}
	if c, _ := l.Card(son.ID); c.Section != "Etudes" {
		t.Fatalf("section of a book: %q", c.Section)
	}
	if c, _ := l.Card(noct.ID); c.Section != "Etudes" || c.File != "Scores/肖邦/Nocturne - Chopin.pdf" {
		t.Fatalf("device choice over folder: %+v", c.Book)
	}
	if s := l.Sections(core.TypeScore); len(s) != 2 || s[0] != (SectionInfo{"Etudes", 2}) {
		t.Fatalf("a folder nobody is in any more is no section: %+v", s)
	}
	// a rescan and a reopened library keep the choice
	l.Scan("again")
	l.WaitIndexed()
	if c, _ := l.Card(noct.ID); c.Section != "Etudes" {
		t.Fatalf("after a rescan: %q", c.Section)
	}

	// rename and delete
	if err := l.RenameSection(core.TypeScore, "Etudes", "Bach Inventions"); err == nil {
		t.Fatal("renamed onto an existing section")
	}
	if err := l.RenameSection(core.TypeScore, "Etudes", "Studies"); err != nil {
		t.Fatal(err)
	}
	if c, _ := l.Card(son.ID); c.Section != "Studies" {
		t.Fatalf("after rename: %q", c.Section)
	}
	if err := l.DeleteSection(core.TypeScore, "Studies"); err != nil {
		t.Fatal(err)
	}
	c1, _ := l.Card(son.ID)
	c2, _ := l.Card(noct.ID)
	if c1.Section != "" || c2.Section != "" || c1.Missing || c2.Missing {
		t.Fatalf("after delete the books are in no section, and still there: %q %q", c1.Section, c2.Section)
	}
	if _, err := os.Stat(filepath.Join(books, "Scores", "肖邦", "Nocturne - Chopin.pdf")); err != nil {
		t.Fatalf("deleting a section must not touch files: %v", err)
	}
	if s := l.Sections(core.TypeScore); len(s) != 1 || s[0].Name != "Bach Inventions" {
		t.Fatalf("sections at the end: %+v", s)
	}
	// a folder section can be renamed too: its books follow
	if err := l.RenameSection(core.TypeBook, "Novels", "Fiction"); err != nil {
		t.Fatal(err)
	}
	if c, _ := l.Card(light.ID); c.Section != "Fiction" {
		t.Fatalf("renamed folder section: %q", c.Section)
	}
}

// ---- Go records -----------------------------------------------------------------------------------

func TestGoRecordsInLibrary(t *testing.T) {
	l, dir := newLib(t, false)
	books := filepath.Join(dir, "Books")
	if err := fixture.Seed(books, filepath.Join(repoRoot(t), "fixtures"), true); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(repoRoot(t), "fixtures")
	// the folder may have its Chinese name; a sub-folder is a section
	_ = os.MkdirAll(filepath.Join(books, "Go", "定式"), 0o755)
	copyFile(t, filepath.Join(src, "go", "Lesson game - 9x9.sgf"), filepath.Join(books, "Go", "定式", "joseki.sgf"))
	f, _ := os.OpenFile(filepath.Join(books, "Go", "定式", "joseki.sgf"), os.O_APPEND|os.O_WRONLY, 0o644)
	_, _ = f.WriteString("\n")
	_ = f.Close()
	// a book about the game is read like a book, but listed with the games
	copyFile(t, filepath.Join(src, "books", "The Lighthouse Ledger - Mara Quill.pdf"), filepath.Join(books, "Go", "Tesuji Dictionary.pdf"))
	f, _ = os.OpenFile(filepath.Join(books, "Go", "Tesuji Dictionary.pdf"), os.O_APPEND|os.O_WRONLY, 0o644)
	_, _ = f.WriteString("\n% copy\n")
	_ = f.Close()
	// not records: outside the folder, or not SGF inside
	copyFile(t, filepath.Join(src, "go", "Lesson game - 9x9.sgf"), filepath.Join(books, "stray.sgf"))
	_ = os.WriteFile(filepath.Join(books, "Go", "broken.sgf"), []byte("this is not a game"), 0o644)
	_ = os.WriteFile(filepath.Join(books, "Go", "chess.sgf"), []byte("(;GM[2];B[aa])"), 0o644)
	l.Scan("test")
	l.WaitIndexed()

	n := 0
	for _, c := range l.List() {
		if c.Type == core.TypeGo {
			n++
		}
		if strings.Contains(c.File, "stray") || strings.Contains(c.File, "broken") || strings.Contains(c.File, "chess") {
			t.Fatalf("%s must not be in the library", c.File)
		}
	}
	if n != 5 {
		t.Fatalf("%d game records and books about Go, want 5", n)
	}
	small := find(t, l, "Lesson game")
	if small.PageCount != 30 || !small.Indexed || small.Indexing || small.Author != "Beginner class" {
		t.Fatalf("a game record: %+v", small.Book)
	}
	book := find(t, l, "Tesuji")
	if book.Type != core.TypeGo || book.PageCount < 2 {
		t.Fatalf("a PDF in the Go folder: %+v", book.Book)
	}
	if _, err := l.GoGame(book.ID); err == nil {
		t.Fatal("a PDF is not a game record")
	}
	g, err := l.GoGame(small.ID)
	if err != nil || g.Size != 9 || g.Steps() != 29 || g.Black != "Student" {
		t.Fatalf("GoGame: %+v %v", g, err)
	}
	if s := l.Sections(core.TypeGo); len(s) != 1 || s[0].Name != "定式" || s[0].Count != 1 {
		t.Fatalf("sections of the games: %+v", s)
	}
	// the position is kept like a page
	page := 12
	if _, err := l.PatchState(small.ID, StatePatch{Page: &page}); err != nil {
		t.Fatal(err)
	}
	if c, _ := l.Card(small.ID); c.State.Page != 12 {
		t.Fatalf("position: %+v", c.State)
	}
	// nothing of a record is indexed for the search, and no job is left
	if l.IsIndexing() {
		t.Fatal("index job left behind")
	}
	if res := l.Search("teaching", "body", "", 0); len(res.Body) != 0 {
		t.Fatalf("comments of a record are not book text: %+v", res.Body)
	}
	if res := l.Search("Lesson", "title", "", 0); len(res.Books) < 1 {
		t.Fatalf("records are found by their titles: %+v", res.Books)
	}
}
