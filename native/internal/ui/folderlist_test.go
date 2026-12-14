package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"readeros/internal/core"
	"readeros/internal/hal"
	"readeros/internal/library"
)

func gameFile(t *testing.T, path string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf("(;GM[1]SZ[19]PB[Go Seigen]PW[Kitani Minoru]EV[Match]DT[1939-09-28];B[pd];W[dp];B[%c%c];W[dd])", 'a'+n%19, 'a'+(n/19)%19)
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(path, old, old)
}

// The shelf of the game records shows the folders of the storage: into a
// folder, out of it, the pages of a long folder, and a game from its list
// straight onto the board and back.
func TestGameRecordsInFolders(t *testing.T) {
	h := newHarness(t, hopts{})
	games := filepath.Join(h.dir, "Books", "04_围棋")
	match := filepath.Join(games, "吴清源", "1_十番棋", "1939_木谷实_镰仓")
	years := filepath.Join(games, "吴清源", "2_全部对局", "1930年代")
	for i := 1; i <= 10; i++ {
		gameFile(t, filepath.Join(match, fmt.Sprintf("1939-%02d-01_第%02d局.sgf", i, i)), i)
		gameFile(t, filepath.Join(years, fmt.Sprintf("1939-%02d-01_执黑_木谷实_中盘胜.sgf", i)), i) // the same games
	}
	for i := 11; i <= 40; i++ {
		gameFile(t, filepath.Join(years, fmt.Sprintf("1938-%02d-01_执白_桥本宇太郎_负2目.sgf", i)), i)
	}
	gameFile(t, filepath.Join(games, "吴清源", "10_其他", "x.sgf"), 60)
	gameFile(t, filepath.Join(games, "柯洁", "2017-05-23_执黑_AlphaGo_负0.5目.sgf"), 50)
	h.tap("library:rescan")
	h.settle()
	h.want(!exists(filepath.Join(h.dir, "Books", "Go")), "the empty folder ReaderOS made gave way to the one that was copied")

	lv := &h.app.lib
	h.tap("category:go")
	h.want(h.state().LibraryCount == 2 && lv.folder.Dirs[0].Label == "吴清源" && lv.folder.Dirs[0].Count == 51 && !h.has("folder:up") && !h.has("library:next"),
		"the shelf lists its folders: %+v", lv.folder)
	h.shot("go-folders-root")
	h.tap("folder:dir:0")
	h.want(h.app.dirOf(core.TypeGo) == "吴清源" && h.has("folder:up") && h.state().LibraryCount == 3, "inside the folder of a player: %+v", lv.folder)
	labels := ""
	for _, d := range lv.folder.Dirs {
		labels += d.Label + " "
	}
	h.want(labels == "十番棋 全部对局 其他 ", "the numbers in front of the folders order them and are not shown: %q", labels)
	h.shot("go-folders-player")
	h.tap("folder:dir:1")
	h.tap("folder:dir:0")
	h.want(h.app.dirOf(core.TypeGo) == "吴清源/2_全部对局/1930年代" && h.state().LibraryCount == 40 && h.has("library:next"), "a folder of 40 games: %q %+v", h.app.dirOf(core.TypeGo), h.state())
	_, per := lv.folderRows(h.app)
	h.want(per >= 10 && per < 40 && lv.pages(h.app) == (40+per-1)/per, "%d rows on a page", per)
	first := lv.folder.Files[0]
	h.want(first.Label == "1938-11-01 执白 桥本宇太郎 负2目" && h.has("book:"+first.ID), "the rows are the names of the files: %+v", first)
	h.shot("go-folders-list")

	// the page keys turn the pages of the list; the last page is not full
	for i := 1; i < lv.pages(h.app); i++ {
		h.key(hal.KeyNext)
	}
	last := lv.folder.Files[39]
	h.want(lv.page == lv.pages(h.app)-1 && h.has("book:"+last.ID) && !h.has("book:"+first.ID) && !h.has("library:next"), "the last page: %d", lv.page)
	h.key(hal.KeyNext)
	h.want(lv.page == lv.pages(h.app)-1, "no page after the last")

	// a game opens on its board at once, under the name of its row
	h.tap("book:" + last.ID)
	gv := &h.app.gv
	h.want(h.state().View == "reader" && gv.open && gv.card.Title == "1939-10-01 执黑 木谷实 中盘胜", "the game of the row: %+v %q", h.state(), gv.card.Title)
	h.key(hal.KeyNext)
	h.key(hal.KeyNext)
	h.shot("go-folders-game")
	h.key(hal.KeyHome)
	h.want(h.state().View == "library" && lv.page == lv.pages(h.app)-1 && h.has("book:"+last.ID), "back from the board: the same page of the same folder: %+v page %d", h.state(), lv.page)
	h.want(lv.rowNote(h.app, last) != "", "the row says how far the game was looked at")
	h.shot("go-folders-read")

	// up, and into the other folder: the same game under its other name,
	// with the position it has
	h.tap("folder:up")
	h.want(h.app.dirOf(core.TypeGo) == "吴清源/2_全部对局" && lv.page == 0, "one folder up: %q", h.app.dirOf(core.TypeGo))
	h.tap("folder:up")
	h.tap("folder:dir:0")
	h.tap("folder:dir:0")
	h.want(h.app.dirOf(core.TypeGo) == "吴清源/1_十番棋/1939_木谷实_镰仓" && h.state().LibraryCount == 10, "the folder of the match: %q", h.app.dirOf(core.TypeGo))
	c := crumbs(h.app.dirOf(core.TypeGo), fBody, 1000)
	h.want(c == "吴清源 › 十番棋 › 1939 木谷实 镰仓", "the path above the list: %q", c)
	h.want(strings.HasPrefix(crumbs(h.app.dirOf(core.TypeGo), fBody, 420), "… › "), "a path that does not fit keeps its end: %q", crumbs(h.app.dirOf(core.TypeGo), fBody, 420))
	twin := lv.folder.Files[9]
	h.want(twin.ID == last.ID && twin.Label == "1939-10-01 第10局", "the same game in the folder of the match: %+v", twin)
	h.tap("book:" + twin.ID)
	h.want(gv.step == 2 && gv.card.Title == "1939-10-01 第10局", "one position for the game of two folders: step %d, %q", gv.step, gv.card.Title)
	h.key(hal.KeyHome)

	// the folder is remembered over a restart, and one that is gone leads
	// to the folder above it
	h.stop()
	h2 := newHarness(t, hopts{dir: h.dir})
	h2.want(h2.app.settings.Category == core.TypeGo && h2.app.dirOf(core.TypeGo) == "吴清源/1_十番棋/1939_木谷实_镰仓" && h2.state().LibraryCount == 10, "after a restart: %q %+v", h2.app.dirOf(core.TypeGo), h2.state())
	h2.want(os.RemoveAll(filepath.Join(games, "吴清源", "1_十番棋")) == nil, "remove the folder")
	h2.tap("library:rescan")
	h2.settle()
	h2.want(h2.app.dirOf(core.TypeGo) == "吴清源" && h2.state().LibraryCount == 2, "the folder is gone: %q %+v", h2.app.dirOf(core.TypeGo), h2.state())

	// the shelf of the books has no folders here: its covers
	h2.tap("category:book")
	h2.want(!h2.has("folder:up") && !h2.has("folder:dir:0") && h2.state().LibraryCount > 0, "the shelf of the books: %+v", h2.state())

	// landscape: fewer rows, nothing off the screen
	h2.tap("category:go")
	h2.tap("folder:dir:0")
	h2.tap("folder:dir:0")
	h2.tap("tab:settings")
	h2.tap("display:rotate")
	h2.tap("tab:library")
	_, perL := h2.app.lib.folderRows(h2.app)
	h2.want(h2.state().Width == 1680 && perL >= 4 && perL < per, "landscape: %d rows", perL)
	for id, r := range h2.app.Hits() {
		h2.want(r[0] >= 0 && r[1] >= 0 && r[2] <= 1680 && r[3] <= 1264, "landscape: %s is off screen: %v", id, r)
	}
	h2.shot("go-folders-landscape")
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Every shelf shows the folders of the storage: a tile for each folder,
// with its picture when it has one, then the books with their covers. Into
// a folder and out of it; each shelf remembers where it was.
func TestShelvesShowFoldersWithPictures(t *testing.T) {
	h := newHarness(t, hopts{extras: true})
	books := filepath.Join(h.dir, "Books")
	src := filepath.Join(repoRoot(t), "fixtures")
	pdf, err := os.ReadFile(filepath.Join(src, "books", "The Lighthouse Ledger - Mara Quill.pdf"))
	h.want(err == nil, "fixture: %v", err)
	put := func(rel string, n int) { // the same book with another content id
		path := filepath.Join(books, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		h.want(os.WriteFile(path, append(append([]byte{}, pdf...), []byte(fmt.Sprintf("\n%%%% copy %d\n", n))...), 0o644) == nil, "write %s", rel)
		old := time.Now().Add(-time.Hour)
		_ = os.Chtimes(path, old, old)
	}
	picture := func(rel string) {
		ents, _ := os.ReadDir(filepath.Join(src, "covers"))
		for _, e := range ents {
			if core.IsImageName(e.Name()) {
				data, _ := os.ReadFile(filepath.Join(src, "covers", e.Name()))
				path := filepath.Join(books, filepath.FromSlash(rel)+filepath.Ext(e.Name()))
				_ = os.MkdirAll(filepath.Dir(path), 0o755)
				h.want(os.WriteFile(path, data, 0o644) == nil, "write %s", rel)
				return
			}
		}
		t.Fatal("no picture among the fixtures")
	}
	put("01_书架/陀思妥耶夫斯基/1_中文/罪与罚.pdf", 1)
	put("01_书架/陀思妥耶夫斯基/2_英文/Crime and Punishment.pdf", 2)
	put("01_书架/陀思妥耶夫斯基/2_英文/The Idiot.pdf", 3)
	put("01_书架/中国古典/红楼梦.pdf", 4)
	picture("01_书架/陀思妥耶夫斯基/封面")
	put("02_钢琴谱/肖邦/夜曲/夜曲 Op.9.pdf", 5)
	picture("02_钢琴谱/肖邦/cover")
	gameFile(t, filepath.Join(books, "04_围棋", "吴清源", "1_十番棋", "a.sgf"), 1)
	picture("04_围棋/吴清源/封面")
	h.tap("library:rescan")
	h.settle()

	lv := &h.app.lib
	loose := len(lv.folder.Files)
	h.want(len(lv.folder.Dirs) == 2 && loose > 0 && h.state().LibraryCount == 2+loose && !h.has("folder:up") && !h.has("sections:manage") && !h.has("section:all"),
		"the shelf of the books: its folders, then the books that lie in none: %+v", lv.folder)
	h.want(lv.folder.Dirs[0].Label == "中国古典" && lv.folder.Dirs[0].Picture == "" && lv.folder.Dirs[1].Label == "陀思妥耶夫斯基" && lv.folder.Dirs[1].Count == 3 && lv.folder.Dirs[1].Picture != "",
		"the folders, one with its picture: %+v", lv.folder.Dirs)
	h.want(h.app.folderImage(lv.folder.Dirs[1].Picture) != nil, "the picture of the folder is prepared")
	for _, c := range h.lib.List() {
		h.want(!core.IsFolderPictureName(c.FileName), "the picture of a folder is not a book: %+v", c.Book)
	}
	h.shot("shelf-folders")
	h.tap("folder:dir:1")
	h.want(h.app.dirOf(core.TypeBook) == "陀思妥耶夫斯基" && h.has("folder:up") && h.state().LibraryCount == 2 && lv.folder.Dirs[0].Label == "中文" && lv.folder.Dirs[1].Label == "英文",
		"inside the folder of the writer: %+v", lv.folder)
	h.tap("folder:dir:1")
	h.want(h.state().LibraryCount == 2 && len(lv.folder.Dirs) == 0, "the English editions: %+v", lv.folder)
	idiot := lv.folder.Files[1]
	h.want(idiot.Label == "The Idiot" && h.has("book:"+idiot.ID), "the books of the folder with their covers: %+v", lv.folder.Files)
	h.shot("shelf-folder-books")
	h.tap("book:" + idiot.ID)
	h.want(h.state().View == "detail" && h.state().BookID == idiot.ID && !h.has("detail:section"), "a book opens its page: %+v", h.state())
	h.tap("detail:back")
	h.want(h.state().View == "library" && h.app.dirOf(core.TypeBook) == "陀思妥耶夫斯基/2_英文", "back in the folder: %q", h.app.dirOf(core.TypeBook))

	// each shelf keeps its place; the chip of the shelf that is shown leads to its top
	h.tap("category:score")
	h.want(h.app.dirOf(core.TypeScore) == "" && lv.folder.Dirs[0].Label == "肖邦" && lv.folder.Dirs[0].Picture != "" && !h.has("folder:up"), "the shelf of the scores: %+v", lv.folder)
	h.tap("folder:dir:0")
	h.tap("folder:dir:0")
	h.want(h.app.dirOf(core.TypeScore) == "肖邦/夜曲" && h.state().LibraryCount == 1, "two folders down: %q", h.app.dirOf(core.TypeScore))
	h.tap("category:book")
	h.want(h.app.dirOf(core.TypeBook) == "陀思妥耶夫斯基/2_英文" && h.state().LibraryCount == 2, "the books are where they were left")
	h.tap("category:book")
	h.want(h.app.dirOf(core.TypeBook) == "" && !h.has("folder:up"), "the chip of the shelf leads to its top")
	h.tap("category:score")
	h.want(h.app.dirOf(core.TypeScore) == "肖邦/夜曲", "the scores too")
	h.tap("folder:up")
	h.want(h.app.dirOf(core.TypeScore) == "肖邦", "one folder up")

	// the game records: pictures on the shelf, a list inside a folder
	h.tap("category:go")
	h.want(!lv.listShelf(h.app) && lv.folder.Dirs[0].Label == "吴清源" && lv.folder.Dirs[0].Picture != "", "the players with their pictures: %+v", lv.folder)
	h.shot("shelf-go")
	h.tap("folder:dir:0")
	h.want(lv.listShelf(h.app) && h.has("folder:dir:0") && h.has("folder:up"), "inside the folder of a player: a list")

	// another picture takes the place of the first; without one the tile is plain
	h.want(os.Remove(filepath.Join(books, "04_围棋", "吴清源", "封面"+pictureExt(t, src))) == nil, "remove the picture")
	h.tap("library:rescan")
	h.settle()
	h.tap("folder:up")
	h.want(lv.folder.Dirs[0].Picture == "", "no picture any more: %+v", lv.folder.Dirs)
}

func pictureExt(t *testing.T, fixtures string) string {
	ents, _ := os.ReadDir(filepath.Join(fixtures, "covers"))
	for _, e := range ents {
		if core.IsImageName(e.Name()) {
			return filepath.Ext(e.Name())
		}
	}
	t.Fatal("no picture among the fixtures")
	return ""
}

// Grouping on the device: the page of a book puts it into a folder of its
// shelf or into a new group; a group made on the device is renamed and
// dissolved from inside it. No file moves.
func TestGroupingOnTheBookPage(t *testing.T) {
	h := newHarness(t, hopts{extras: true})
	books := filepath.Join(h.dir, "Books")
	src := filepath.Join(repoRoot(t), "fixtures")
	pdf, err := os.ReadFile(filepath.Join(src, "books", "The Lighthouse Ledger - Mara Quill.pdf"))
	h.want(err == nil, "fixture: %v", err)
	put := func(rel string, n int) {
		path := filepath.Join(books, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		h.want(os.WriteFile(path, append(append([]byte{}, pdf...), []byte(fmt.Sprintf("\n%%%% copy %d\n", n))...), 0o644) == nil, "write %s", rel)
		old := time.Now().Add(-time.Hour)
		_ = os.Chtimes(path, old, old)
	}
	put("02_钢琴谱/肖邦/夜曲/夜曲.pdf", 1)
	put("02_钢琴谱/Serenade.pdf", 2)
	gameFile(t, filepath.Join(books, "04_围棋", "吴清源", "a.sgf"), 1)
	h.tap("library:rescan")
	h.settle()
	h.tap("category:score")

	lv := &h.app.lib
	file := func(label string) string {
		for _, f := range lv.folder.Files {
			if f.Label == label {
				return f.ID
			}
		}
		return ""
	}
	dir := func(label string) (int, library.FolderDir) {
		for i, d := range lv.folder.Dirs {
			if d.Label == label {
				return i, d
			}
		}
		return -1, library.FolderDir{}
	}
	loose := len(lv.folder.Files)
	id := file("Serenade")
	h.want(id != "" && len(lv.folder.Dirs) == 1, "the shelf of the scores: %+v", lv.folder)

	// a new group, from the page of the book
	h.tap("book:" + id)
	h.want(h.has("detail:group"), "the page of a book offers to group it")
	h.tap("detail:group")
	h.waitOverlay("group")
	h.want(h.has("group:to-0") && h.has("group:new") && !h.has("group:none"), "the folders of the shelf, a new group; nothing to take back yet")
	h.shot("group-choose")
	h.tap("group:new")
	h.waitOverlay("group-new")
	h.typeText("group-new", "Lieder")
	h.tap("group-new:key:submit")
	h.want(h.state().View == "detail", "still on the page of the book: %+v", h.state())
	h.tap("detail:back")
	i, g := dir("Lieder")
	h.want(i >= 0 && g.Made && g.Count == 1 && len(lv.folder.Dirs) == 2 && len(lv.folder.Files) == loose-1 && file("Serenade") == "",
		"the group is on the shelf with the book in it: %+v", lv.folder)
	h.want(exists(filepath.Join(books, "02_钢琴谱", "Serenade.pdf")), "the file was not moved")

	// a folder of the storage has nothing to edit; the group has
	j, _ := dir("肖邦")
	h.tap(fmt.Sprintf("folder:dir:%d", j))
	h.want(h.has("folder:up") && !h.has("folder:edit"), "a folder of the storage is not edited on the device")
	h.tap("folder:up")
	h.tap(fmt.Sprintf("folder:dir:%d", i))
	h.want(h.app.dirOf(core.TypeScore) == "Lieder" && h.has("folder:edit") && h.has("book:"+id), "inside the group: %+v", lv.folder)
	h.shot("group-inside")
	h.tap("folder:edit")
	h.waitOverlay("group-edit")
	h.tap("group-edit:rename")
	h.waitOverlay("group-rename")
	h.typeText("group-rename", "s")
	h.tap("group-rename:key:submit")
	i, g = dir("Lieders")
	h.want(h.app.dirOf(core.TypeScore) == "" && i >= 0 && g.Count == 1, "the group with its new name, seen from the shelf: %+v", lv.folder.Dirs)

	// into a folder of the storage, and back to where the file lies
	h.tap(fmt.Sprintf("folder:dir:%d", i))
	h.tap("book:" + id)
	h.tap("detail:group")
	h.waitOverlay("group")
	h.want(h.has("group:none"), "a book that was put somewhere can be put back")
	j = -1 // the chooser lists the folders of the shelf, not of the group that is shown
	for k, d := range h.lib.Folder(core.TypeScore, "").Dirs {
		if d.Label == "肖邦" {
			j = k
		}
	}
	h.tap(fmt.Sprintf("group:to-%d", j))
	h.tap("detail:back")
	_, chopin := dir("肖邦")
	h.want(h.app.dirOf(core.TypeScore) == "" && len(lv.folder.Dirs) == 1 && chopin.Count == 2 && !chopin.Made, "the book is in the folder, the empty group is gone: %+v", lv.folder)
	h.tap("folder:dir:0")
	h.tap("book:" + id)
	h.tap("detail:group")
	h.waitOverlay("group")
	h.tap("group:none")
	h.tap("detail:back")
	h.tap("folder:up")
	h.want(file("Serenade") == id && len(lv.folder.Files) == loose, "back where its file lies: %+v", lv.folder)

	// a group is dissolved; its book goes back
	h.tap("book:" + id)
	h.tap("detail:group")
	h.waitOverlay("group")
	h.tap("group:new")
	h.waitOverlay("group-new")
	h.typeText("group-new", "Tmp")
	h.tap("group-new:key:submit")
	h.tap("detail:back")
	i, _ = dir("Tmp")
	h.tap(fmt.Sprintf("folder:dir:%d", i))
	h.tap("folder:edit")
	h.waitOverlay("group-edit")
	h.tap("group-edit:dissolve")
	h.want(h.app.dirOf(core.TypeScore) == "" && len(lv.folder.Dirs) == 1 && file("Serenade") == id, "the group is dissolved: %+v", lv.folder)

	// a game record is found by its folders only
	h.tap("category:go")
	h.tap("folder:dir:0")
	game := lv.folder.Files[0]
	h.want(h.lib.SetBookSection(game.ID, "名局") == nil, "set")
	h.tap("category:go")
	h.want(len(lv.folder.Dirs) == 1 && lv.folder.Dirs[0].Label == "吴清源", "the shelf of the game records keeps its folders: %+v", lv.folder)
}
