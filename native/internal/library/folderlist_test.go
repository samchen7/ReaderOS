package library

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"readeros/internal/core"
)

func sgf(n int) []byte {
	return []byte(fmt.Sprintf("(;GM[1]SZ[19]PB[Black %d]PW[White]EV[Match]DT[1939-09-28];B[pd];W[dp];B[%c%c])", n, 'a'+n%19, 'a'+(n/19)%19))
}

func write(t testing.TB, path string, data []byte, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

// The folder of the user's computer, copied as it is: numbers in front of
// the folders, a shelf for the books, games in folders inside folders, and
// some games in two of them.
func TestFoldersWithNumbersAndTheListOfAShelf(t *testing.T) {
	l, dir := newLib(t, false)
	books := filepath.Join(dir, "Books")
	src := filepath.Join(repoRoot(t), "fixtures")
	pdf := filepath.Join(src, "books", "The Lighthouse Ledger - Mara Quill.pdf")
	variant := func(to string, n int) { // the same book with another content id
		_ = os.MkdirAll(filepath.Dir(to), 0o755)
		copyFile(t, pdf, to)
		f, _ := os.OpenFile(to, os.O_APPEND|os.O_WRONLY, 0o644)
		_, _ = fmt.Fprintf(f, "\n%% copy %d\n", n)
		_ = f.Close()
	}
	variant(filepath.Join(books, "01_书架", "2_外国文学", "Ledger - Quill.pdf"), 1)
	variant(filepath.Join(books, "01_书架", "1_中国古典", "红楼梦.pdf"), 2)
	variant(filepath.Join(books, "01_书架", "loose.pdf"), 3)
	variant(filepath.Join(books, "02_钢琴谱", "肖邦", "夜曲", "夜曲全集.pdf"), 4)
	variant(filepath.Join(books, "02_钢琴谱", "月光.pdf"), 5)
	variant(filepath.Join(books, "03_字帖", "5_草书", "十七帖.pdf"), 6)
	variant(filepath.Join(books, "03_字帖", "3_楷书", "多宝塔碑.pdf"), 7)
	variant(filepath.Join(books, "03_字帖", "10_其他", "杂帖.pdf"), 8)
	old := time.Hour
	games := filepath.Join(books, "04_围棋")
	for i := 1; i <= 10; i++ {
		data := sgf(i)
		write(t, filepath.Join(games, "吴清源", "1_十番棋", "1939_木谷实_镰仓", fmt.Sprintf("1939-%02d-01_第%02d局.sgf", i, i)), data, old)
		write(t, filepath.Join(games, "吴清源", "2_全部对局", "1930年代", fmt.Sprintf("1939-%02d-01_执黑_木谷实.sgf", i)), data, old) // the same game
	}
	for i := 11; i <= 40; i++ {
		write(t, filepath.Join(games, "吴清源", "2_全部对局", "1930年代", fmt.Sprintf("1938-%02d-01_执白.sgf", i)), sgf(i), old)
	}
	write(t, filepath.Join(games, "柯洁", "2017-05-23_执黑_AlphaGo.sgf"), sgf(50), old)
	write(t, filepath.Join(games, "读我.txt"), []byte("not content"), old)
	variant(filepath.Join(games, "吴清源", "棋经.pdf"), 9)

	t0 := time.Now()
	l.Scan("test")
	if d := time.Since(t0); d > 6*time.Second {
		t.Fatalf("the scan of %d settled files took %v: they must not be watched one by one", 61, d)
	}
	l.WaitIndexed()

	for _, name := range []string{"Scores", "Copybooks", "Go"} {
		if exists(filepath.Join(books, name)) {
			t.Errorf("the empty folder %s stays though the storage has a folder of that type", name)
		}
	}
	if !exists(filepath.Join(books, "Gallery")) {
		t.Error("the gallery folder is the only one of its type: it stays")
	}
	if n := l.Count(core.TypeGo); n != 42 {
		t.Fatalf("%d books on the shelf of the games, want 41 games (10 of them twice) and a PDF", n)
	}
	if n := l.Count(""); n != 42+8 {
		t.Fatalf("%d books in all", n)
	}
	want := map[string]string{
		core.TypeBook:     "中国古典:1 外国文学:1",
		core.TypeScore:    "肖邦:1",
		core.TypeCopybook: "楷书:1 草书:1 其他:1", // in the order of the numbers, not of the names
	}
	for typ, w := range want {
		got := ""
		for _, s := range l.Sections(typ) {
			got += fmt.Sprintf(" %s:%d", s.Name, s.Count)
		}
		if got != " "+w {
			t.Errorf("sections of %s:%s, want %s", typ, got, w)
		}
	}
	if c := find(t, l, "红楼梦"); c.Type != core.TypeBook || c.Section != "中国古典" {
		t.Errorf("a book on the shelf of the books: %+v", c.Book)
	}
	if c := find(t, l, "loose"); c.Section != "" {
		t.Errorf("a book directly on the shelf is in no section: %q", c.Section)
	}

	list := func(dir string) string {
		f := l.Folder(core.TypeGo, dir)
		s := ""
		for _, d := range f.Dirs {
			s += fmt.Sprintf("[%s|%s %d]", d.Name, d.Label, d.Count)
		}
		return fmt.Sprintf("%s +%d", s, len(f.Files))
	}
	for dir, w := range map[string]string{
		"":          "[吴清源|吴清源 51][柯洁|柯洁 1] +0",
		"吴清源":       "[1_十番棋|十番棋 10][2_全部对局|全部对局 40] +1",
		"吴清源/1_十番棋": "[1939_木谷实_镰仓|1939 木谷实 镰仓 10] +0",
		"吴清源/1_十番棋/1939_木谷实_镰仓": " +10",
		"吴清源/2_全部对局/1930年代":     " +40",
		"柯洁":                    " +1",
		"nowhere":               " +0",
		"吴清源/1_十番":              " +0", // a part of a name is not the folder
	} {
		if got := list(dir); got != w {
			t.Errorf("Folder(%q) = %s, want %s", dir, got, w)
		}
	}
	match := l.Folder(core.TypeGo, "吴清源/1_十番棋/1939_木谷实_镰仓").Files
	all := l.Folder(core.TypeGo, "吴清源/2_全部对局/1930年代").Files
	if match[0].Label != "1939-01-01 第01局" || match[9].Label != "1939-10-01 第10局" || all[0].Label != "1938-11-01 执白" {
		t.Errorf("the files are in the order of their names: %q %q %q", match[0].Label, match[9].Label, all[0].Label)
	}
	// the same game in two folders is one book, with one position
	var twin FolderFile
	for _, f := range all {
		if f.Name == "1939-03-01_执黑_木谷实.sgf" {
			twin = f
		}
	}
	if twin.ID == "" || twin.ID != match[2].ID {
		t.Fatalf("the game of two folders: %+v and %+v", twin, match[2])
	}
	page := 3
	if _, err := l.PatchState(twin.ID, StatePatch{Page: &page}); err != nil {
		t.Fatal(err)
	}
	if l.GetState(match[2].ID).Page != 3 {
		t.Error("one position for both")
	}
	// the title of a record without a name of its own is the name of its file
	if c, _ := l.Card(all[0].ID); c.Title != "1938-11-01 执白" || c.Author != "Match" {
		t.Errorf("the title of a game: %q by %q", c.Title, c.Author)
	}
	f := l.Folder(core.TypeGo, "吴清源").Files
	if len(f) != 1 || f[0].Label != "棋经" || core.IsSGFName(f[0].Name) {
		t.Errorf("a PDF among the games: %+v", f)
	}

	// one of the two files goes: the other one is still the book
	_ = os.Remove(filepath.Join(games, "吴清源", "2_全部对局", "1930年代", "1939-03-01_执黑_木谷实.sgf"))
	l.Scan("test")
	if c, err := l.Card(twin.ID); err != nil || c.Missing || c.File != "04_围棋/吴清源/1_十番棋/1939_木谷实_镰仓/1939-03-01_第03局.sgf" {
		t.Errorf("after removing one of two: %+v %v", c.Book, err)
	}
	if got := list("吴清源/2_全部对局/1930年代"); got != " +39" {
		t.Errorf("the folder after the removal: %s", got)
	}
	// a second scan and a restart find everything as it is
	if changed, parsed := l.Scan("test"); changed || parsed != 0 {
		t.Errorf("a scan with nothing new: changed %v, %d files read", changed, parsed)
	}
	l2 := reopen(t, dir)
	l2.Scan("test")
	if got := l2.Count(core.TypeGo); got != 42 {
		t.Errorf("after a restart: %d", got)
	}
	if f := l2.Folder(core.TypeGo, "吴清源/1_十番棋/1939_木谷实_镰仓"); len(f.Files) != 10 {
		t.Errorf("after a restart: %d files in the folder", len(f.Files))
	}
}

// A file that was written just now is watched until it stops growing; one
// that has lain there for a while is not.
func TestOnlyFreshFilesAreWatched(t *testing.T) {
	dir := t.TempDir()
	fresh, settled := filepath.Join(dir, "fresh.sgf"), filepath.Join(dir, "settled.sgf")
	write(t, fresh, sgf(1), 0)
	write(t, settled, sgf(2), time.Minute)
	for path, slow := range map[string]bool{fresh: true, settled: false} {
		fi, _ := os.Stat(path)
		t0 := time.Now()
		if _, err := waitUntilStable(path, fi.Size()); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(t0); (d > 60*time.Millisecond) != slow {
			t.Errorf("%s: waited %v", filepath.Base(path), d)
		}
	}
}

// A file that was given another name on the computer shows that name on the
// device: a book, a game record, and a book that an older version re-linked
// under the name it had before.
func TestTitlesFollowTheNamesOfTheFiles(t *testing.T) {
	l, dir := newLib(t, false)
	books := filepath.Join(dir, "Books")
	src := filepath.Join(repoRoot(t), "fixtures", "books", "The Lighthouse Ledger - Mara Quill.pdf")
	pdf, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(books, "Scores", "Moonlight_Beethoven.pdf"), pdf, time.Hour)
	write(t, filepath.Join(books, "Go", "old name.sgf"), sgf(1), time.Hour)
	named := []byte("(;GM[1]SZ[19]GN[The game of the century]PB[A]PW[B];B[pd];W[dp])")
	write(t, filepath.Join(books, "Go", "x.sgf"), named, time.Hour)
	l.Scan("t")
	score := find(t, l, "Moonlight Beethoven")
	game := find(t, l, "old name")
	century := find(t, l, "The game of the century")

	rename := func(from, to string) {
		t.Helper()
		_ = os.MkdirAll(filepath.Dir(filepath.Join(books, to)), 0o755)
		if err := os.Rename(filepath.Join(books, from), filepath.Join(books, to)); err != nil {
			t.Fatal(err)
		}
	}
	rename("Scores/Moonlight_Beethoven.pdf", "02_钢琴谱/月光奏鸣曲 - 贝多芬.pdf")
	rename("Go/old name.sgf", "Go/1939-09-28 执白 木谷实 胜2目.sgf")
	rename("Go/x.sgf", "Go/y.sgf")
	l.Scan("t")
	if c, _ := l.Card(score.ID); c.Title != "月光奏鸣曲" || c.Author != "贝多芬" || c.Type != core.TypeScore {
		t.Errorf("renamed score: title %q author %q type %q", c.Title, c.Author, c.Type)
	}
	if c, _ := l.Card(game.ID); c.Title != "1939-09-28 执白 木谷实 胜2目" {
		t.Errorf("renamed game: title %q", c.Title)
	}
	if c, _ := l.Card(century.ID); c.Title != "The game of the century" {
		t.Errorf("a game with a name of its own: title %q", c.Title)
	}
	if len(l.List()) != 3 {
		t.Errorf("%d records after renaming, want 3", len(l.List()))
	}

	// what 1.0.15 left behind: the file has its new name, the title is the old one
	l.mu.Lock()
	l.data.Books[score.ID].Title, l.data.Books[score.ID].Author = "Moonlight Beethoven", "L. van Beethoven"
	l.mu.Unlock()
	l.Scan("t")
	if c, _ := l.Card(score.ID); c.Title != "月光奏鸣曲" || c.Author != "贝多芬" {
		t.Errorf("stale title not repaired: title %q author %q", c.Title, c.Author)
	}
}

// The files of a folder are put into an order on the computer by a number
// in front of their names. The device shows them in that order and without
// the numbers, and they stay the books they were: a new order is a new name
// of the file and nothing else.
func TestFilesInTheOrderOfTheirNumbers(t *testing.T) {
	l, dir := newLib(t, false)
	books := filepath.Join(dir, "Books")
	src := filepath.Join(repoRoot(t), "fixtures", "books", "The Lighthouse Ledger - Mara Quill.pdf")
	pdf, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.ReadFile(filepath.Join(repoRoot(t), "fixtures", "books", "纸上的光 - 林默.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(books, "01_书架", "古典", "红楼梦 - 曹雪芹.pdf"), pdf, time.Hour)
	write(t, filepath.Join(books, "01_书架", "古典", "西厢记.pdf"), other, time.Hour)
	for i, n := range []string{"a.sgf", "b.sgf", "c.sgf"} {
		write(t, filepath.Join(books, "04_围棋", "名局", n), sgf(i+1), time.Hour)
	}
	l.Scan("t")
	dream := find(t, l, "红楼梦")
	gameB := find(t, l, "b")
	if _, err := l.CreateAnnotation(dream.ID, NewAnnotation{Kind: "note", Page: 1, Note: "keep me"}); err != nil {
		t.Fatal(err)
	}
	labels := func(typ, dir string) string {
		out := ""
		for _, f := range l.Folder(typ, dir).Files {
			out += f.Label + " | "
		}
		return out
	}
	if got := labels(core.TypeBook, "古典"); got != "红楼梦 - 曹雪芹 | 西厢记 | " {
		t.Fatalf("files by name: %s", got)
	}

	rename := func(from, to string) {
		t.Helper()
		if err := os.Rename(filepath.Join(books, from), filepath.Join(books, to)); err != nil {
			t.Fatal(err)
		}
	}
	rename("01_书架/古典/西厢记.pdf", "01_书架/古典/01_西厢记.pdf")
	rename("01_书架/古典/红楼梦 - 曹雪芹.pdf", "01_书架/古典/02_红楼梦 - 曹雪芹.pdf")
	rename("04_围棋/名局/c.sgf", "04_围棋/名局/01_c.sgf")
	rename("04_围棋/名局/a.sgf", "04_围棋/名局/02_a.sgf")
	rename("04_围棋/名局/b.sgf", "04_围棋/名局/10_b.sgf")
	l.Scan("t")
	if got := labels(core.TypeBook, "古典"); got != "西厢记 | 红楼梦 - 曹雪芹 | " {
		t.Errorf("books in their order: %s", got)
	}
	if got := labels(core.TypeGo, "名局"); got != "c | a | b | " {
		t.Errorf("games in their order: %s", got)
	}
	if c, _ := l.Card(dream.ID); c.Title != "红楼梦" || c.Author != "曹雪芹" || c.Counts.Notes != 1 || c.Missing {
		t.Errorf("the book after it got a place: title %q author %q notes %d", c.Title, c.Author, c.Counts.Notes)
	}
	if c, _ := l.Card(gameB.ID); c.Title != "b" {
		t.Errorf("the game after it got a place: title %q", c.Title)
	}
	if n := len(l.List()); n != 5 {
		t.Errorf("%d records after the files got their places, want 5", n)
	}

	// what a version that did not know these numbers made of the name
	l.mu.Lock()
	l.data.Books[gameB.ID].Title = "10 b"
	l.data.Books[dream.ID].Title = "02 红楼梦"
	l.mu.Unlock()
	l.Scan("t")
	if c, _ := l.Card(gameB.ID); c.Title != "b" {
		t.Errorf("stale title of a game not repaired: %q", c.Title)
	}
	if c, _ := l.Card(dream.ID); c.Title != "红楼梦" {
		t.Errorf("stale title of a book not repaired: %q", c.Title)
	}
}

// A picture named 封面 (or cover, folder) is the picture of the folder it
// lies in: prepared like a cover, shown on the folder, and never a book, a
// copybook or a picture of the gallery. Another file replaces it.
func TestPicturesOfFolders(t *testing.T) {
	l, dir := newLib(t, false)
	books := filepath.Join(dir, "Books")
	fx := filepath.Join(repoRoot(t), "fixtures")
	pdf, err := os.ReadFile(filepath.Join(fx, "books", "The Lighthouse Ledger - Mara Quill.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	jpg, err := os.ReadFile(filepath.Join(fx, "covers", "The Lighthouse Ledger.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	png, err := os.ReadFile(filepath.Join(fx, "covers", "纸上的光 - 林默.png"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(books, "02_钢琴谱", "肖邦", "夜曲", "x.pdf"), pdf, time.Hour)
	write(t, filepath.Join(books, "02_钢琴谱", "肖邦", "封面.jpg"), jpg, time.Hour)
	write(t, filepath.Join(books, "02_钢琴谱", "肖邦", "夜曲", "Cover.PNG"), png, time.Hour)
	write(t, filepath.Join(books, "03_字帖", "楷书", "folder.png"), png, time.Hour)
	write(t, filepath.Join(books, "03_字帖", "楷书", "一页.png"), png, time.Hour)
	write(t, filepath.Join(books, "04_围棋", "吴清源", "a.sgf"), sgf(1), time.Hour)
	write(t, filepath.Join(books, "04_围棋", "吴清源", "封面.jpg"), []byte("not a picture"), time.Hour)
	write(t, filepath.Join(books, "Gallery", "cover.jpg"), jpg, time.Hour)
	write(t, filepath.Join(books, "封面.jpg"), jpg, time.Hour) // of no folder
	l.Scan("t")

	if n := len(l.List()); n != 3 { // the score, the page of the copybook, the game
		t.Fatalf("%d records, want 3: the pictures of folders are not content", n)
	}
	if g := l.Gallery(); len(g) != 1 || g[0].Rel != "Gallery/cover.jpg" {
		t.Errorf("the gallery: %+v", g)
	}
	chopin := l.Folder(core.TypeScore, "").Dirs[0]
	img := l.FolderImage(chopin.Picture)
	if chopin.Label != "肖邦" || chopin.Count != 1 || img == nil || img.Bounds().Dx() != CoverW || img.Bounds().Dy() != CoverH {
		t.Fatalf("the folder of the scores: %+v, picture %v", chopin, img != nil)
	}
	if d := l.Folder(core.TypeScore, "肖邦").Dirs[0]; d.Picture == "" || d.Picture == chopin.Picture {
		t.Errorf("a folder inside it with a picture of its own: %+v", d)
	}
	if d := l.Folder(core.TypeCopybook, "").Dirs[0]; d.Picture == "" || d.Count != 1 {
		t.Errorf("the folder of the copybooks: %+v", d)
	}
	if d := l.Folder(core.TypeGo, "").Dirs[0]; d.Picture != "" || d.Count != 1 {
		t.Errorf("a file that is no picture gives none: %+v", d)
	}

	// another picture in its place
	write(t, filepath.Join(books, "02_钢琴谱", "肖邦", "封面.jpg"), append(append([]byte{}, jpg...), 0), 30*time.Minute)
	if changed, _ := l.Scan("t"); !changed {
		t.Error("a replaced picture is a change")
	}
	next := l.Folder(core.TypeScore, "").Dirs[0]
	if next.Picture == "" || next.Picture == chopin.Picture || l.FolderImage(next.Picture) == nil || l.FolderImage(chopin.Picture) != nil {
		t.Errorf("after replacing: %+v (was %s)", next, chopin.Picture)
	}
	// and none
	_ = os.Remove(filepath.Join(books, "02_钢琴谱", "肖邦", "封面.jpg"))
	l.Scan("t")
	if d := l.Folder(core.TypeScore, "").Dirs[0]; d.Picture != "" || l.FolderImage(next.Picture) != nil {
		t.Errorf("after removing: %+v", d)
	}
}

// A FAT storage keeps the time of a file in steps of two seconds, but tells
// the exact time until the next boot: a file whose time moved by a second
// is the same file, and is not read again.
func TestTimesOfAFATStorage(t *testing.T) {
	l, dir := newLib(t, false)
	path := filepath.Join(dir, "Books", "Go", "a.sgf")
	write(t, path, sgf(1), time.Hour)
	l.Scan("t")
	fi, _ := os.Stat(path)
	for _, shift := range []time.Duration{time.Second, -500 * time.Millisecond} {
		when := fi.ModTime().Add(shift)
		_ = os.Chtimes(path, when, when)
		skipped := l.Stats().FilesSkippedByCache
		l.Scan("t")
		if n := l.Stats().FilesSkippedByCache; n != skipped+1 {
			t.Fatalf("a time that moved by %v: the file was read again", shift)
		}
	}
	when := fi.ModTime().Add(time.Minute)
	_ = os.Chtimes(path, when, when)
	skipped := l.Stats().FilesSkippedByCache
	l.Scan("t")
	if n := l.Stats().FilesSkippedByCache; n != skipped {
		t.Fatalf("a time that moved by a minute: the file was not looked at again")
	}
	if len(l.List()) != 1 {
		t.Fatalf("%d records", len(l.List()))
	}
}

// A book can be put into a group on the device: that moves no file, and the
// shelf shows the book there. A group with the name of a folder is that
// folder; a new group is shown like a folder while it holds a book.
func TestGroupsMadeOnTheDevice(t *testing.T) {
	l, dir := newLib(t, false)
	books := filepath.Join(dir, "Books")
	fx := filepath.Join(repoRoot(t), "fixtures")
	pdf, err := os.ReadFile(filepath.Join(fx, "books", "The Lighthouse Ledger - Mara Quill.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	jpg, err := os.ReadFile(filepath.Join(fx, "covers", "The Lighthouse Ledger.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	copyOf := func(n int) []byte {
		return append(append([]byte{}, pdf...), []byte(fmt.Sprintf("\n%%%% copy %d\n", n))...)
	}
	write(t, filepath.Join(books, "02_钢琴谱", "1_肖邦", "夜曲", "夜曲.pdf"), copyOf(1), time.Hour)
	write(t, filepath.Join(books, "02_钢琴谱", "1_肖邦", "封面.jpg"), jpg, time.Hour)
	write(t, filepath.Join(books, "02_钢琴谱", "小夜曲.pdf"), copyOf(2), time.Hour)
	write(t, filepath.Join(books, "02_钢琴谱", "月光.pdf"), copyOf(3), time.Hour)
	write(t, filepath.Join(books, "04_围棋", "吴清源", "a.sgf"), sgf(1), time.Hour)
	l.Scan("t")
	id := func(name string) string {
		for _, c := range l.List() {
			if c.FileName == name {
				return c.ID
			}
		}
		t.Fatalf("%s is not in the library", name)
		return ""
	}
	shelf := func() Folder { return l.Folder(core.TypeScore, "") }

	// a new group
	if err := l.SetBookSection(id("小夜曲.pdf"), "舒伯特"); err != nil {
		t.Fatal(err)
	}
	f := shelf()
	if len(f.Dirs) != 2 || len(f.Files) != 1 || f.Files[0].Name != "月光.pdf" {
		t.Fatalf("the shelf with a group: %+v", f)
	}
	if d := f.Dirs[0]; d.Label != "肖邦" || d.Made || d.Count != 1 || d.Picture == "" {
		t.Errorf("the folder of the storage: %+v", d)
	}
	g := f.Dirs[1]
	if g.Label != "舒伯特" || !g.Made || g.Count != 1 || g.Picture != "" {
		t.Errorf("the group: %+v", g)
	}
	if in := l.Folder(core.TypeScore, g.Name); !in.Made || len(in.Files) != 1 || in.Files[0].Name != "小夜曲.pdf" {
		t.Errorf("inside the group: %+v", in)
	}
	if _, err := os.Stat(filepath.Join(books, "02_钢琴谱", "小夜曲.pdf")); err != nil {
		t.Errorf("the file was moved: %v", err)
	}

	// a group with the name of a folder is that folder
	if err := l.SetBookSection(id("月光.pdf"), "肖邦"); err != nil {
		t.Fatal(err)
	}
	f = shelf()
	if len(f.Files) != 0 || f.Dirs[0].Name != "1_肖邦" || f.Dirs[0].Made || f.Dirs[0].Count != 2 || f.Dirs[0].Picture == "" {
		t.Fatalf("a book put into a folder: %+v", f)
	}
	if in := l.Folder(core.TypeScore, "1_肖邦"); in.Made || len(in.Dirs) != 1 || len(in.Files) != 1 || in.Files[0].Name != "月光.pdf" {
		t.Errorf("inside the folder: %+v", in)
	}
	// a book of a folder put into the group is shown there only
	if err := l.SetBookSection(id("夜曲.pdf"), "舒伯特"); err != nil {
		t.Fatal(err)
	}
	if in := l.Folder(core.TypeScore, "1_肖邦"); len(in.Dirs) != 0 || len(in.Files) != 1 {
		t.Errorf("the folder it was taken out of: %+v", in)
	}
	if f = shelf(); len(f.Dirs) != 2 || f.Dirs[0].Picture == "" || f.Dirs[1].Count != 2 {
		t.Errorf("the shelf: %+v", f)
	}

	// another name; back to the folders
	if err := l.RenameSection(core.TypeScore, "舒伯特", "肖邦"); err == nil {
		t.Error("a group took the name of a folder")
	}
	if err := l.RenameSection(core.TypeScore, "舒伯特", "Schubert"); err != nil {
		t.Fatal(err)
	}
	if f = shelf(); len(f.Dirs) != 2 || !(f.Dirs[0].Label == "Schubert" && f.Dirs[0].Made && f.Dirs[0].Count == 2) && !(f.Dirs[1].Label == "Schubert" && f.Dirs[1].Made && f.Dirs[1].Count == 2) {
		t.Errorf("the group with its new name: %+v", f.Dirs)
	}
	if err := l.ClearBookSection(id("月光.pdf")); err != nil {
		t.Fatal(err)
	}
	if f = shelf(); len(f.Files) != 1 || f.Files[0].Name != "月光.pdf" {
		t.Errorf("a book back where its file lies: %+v", f)
	}
	if err := l.DissolveSection(core.TypeScore, "schubert"); err != nil {
		t.Fatal(err)
	}
	f = shelf()
	if len(f.Dirs) != 1 || f.Dirs[0].Count != 1 || len(f.Files) != 2 {
		t.Errorf("the group dissolved: %+v", f)
	}
	if in := l.Folder(core.TypeScore, "1_肖邦/夜曲"); len(in.Files) != 1 {
		t.Errorf("its book is back in its folder: %+v", in)
	}

	// the game records are shown by their folders only
	if err := l.SetBookSection(id("a.sgf"), "名局"); err != nil {
		t.Fatal(err)
	}
	if f := l.Folder(core.TypeGo, ""); len(f.Dirs) != 1 || f.Dirs[0].Label != "吴清源" || f.Dirs[0].Made {
		t.Errorf("the shelf of the game records: %+v", f)
	}
}
