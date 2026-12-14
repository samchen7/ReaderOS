package core

import (
	"encoding/json"
	"math"
	"sort"
	"strings"
	"testing"
)

func TestNavMainPathAndBack(t *testing.T) {
	s := InitialNav()
	r := Transition(s, NavEvent{Type: EvOpenBook, BookID: "b1"})
	if !r.Accepted || r.State.View != ViewDetail {
		t.Fatalf("open book: %+v", r)
	}
	r = Transition(r.State, NavEvent{Type: EvRead, Segment: -1})
	if r.State.View != ViewReader || r.State.Params.BookID != "b1" {
		t.Fatalf("read: %+v", r)
	}
	r = Transition(r.State, NavEvent{Type: EvBack})
	if r.State.View != ViewDetail || r.State.Params.BookID != "b1" {
		t.Fatalf("back from reader: %+v", r)
	}
	r = Transition(r.State, NavEvent{Type: EvBack})
	if r.State.View != ViewLibrary {
		t.Fatalf("back from detail: %+v", r)
	}
	r = Transition(r.State, NavEvent{Type: EvBack})
	if r.Changed || r.Reason != "at-root" || r.State.Mode != ModeReaderOS {
		t.Fatalf("back at root must stay in ReaderOS: %+v", r)
	}
}

func TestNavNeverLeavesWithoutConfirmation(t *testing.T) {
	s := InitialNav()
	for _, ev := range []NavEvent{{Type: EvExit}, {Type: EvExit, Confirmed: true}} {
		if r := Transition(s, ev); r.Accepted {
			t.Fatalf("exit from library accepted: %+v", r)
		}
	}
	s = Transition(s, NavEvent{Type: EvTab, Tab: ViewSettings}).State
	if r := Transition(s, NavEvent{Type: EvExit}); r.Accepted {
		t.Fatal("unconfirmed exit accepted")
	}
	r := Transition(s, NavEvent{Type: EvExit, Confirmed: true})
	if !r.Accepted || r.State.Mode != ModeRecovery {
		t.Fatalf("confirmed exit: %+v", r)
	}
	if rr := Transition(r.State, NavEvent{Type: EvTab, Tab: ViewNotes}); rr.Accepted {
		t.Fatal("tabs must be dead in recovery")
	}
	if rr := Transition(r.State, NavEvent{Type: EvBoot}); rr.State.Mode != ModeReaderOS || rr.State.View != ViewLibrary {
		t.Fatalf("boot from recovery: %+v", rr)
	}
}

func TestNavErrorsAndIllegal(t *testing.T) {
	s := NavState{Mode: ModeReaderOS, View: ViewReader, Params: NavParams{BookID: "x"}}
	if r := Transition(s, NavEvent{Type: EvError}); r.State.View != ViewLibrary || !r.Changed {
		t.Fatalf("error: %+v", r)
	}
	if r := Transition(s, NavEvent{Type: EvTab, Tab: ViewNotes}); r.Accepted {
		t.Fatal("tab switch inside the reader must be rejected")
	}
	if r := Transition(InitialNav(), NavEvent{Type: EvRead}); r.Accepted {
		t.Fatal("read from library must be rejected")
	}
	if r := Transition(InitialNav(), NavEvent{Type: "NOPE"}); r.Reason != "unknown-event" {
		t.Fatalf("unknown: %+v", r)
	}
}

func TestScoreLayoutThreeOverlappingParts(t *testing.T) {
	// A4 on the 1264x1680 panel.
	l := ScoreLayout(Dims{PageW: 595, PageH: 842, ViewW: 1264, ViewH: 1680}, DefaultScoreOptions)
	if len(l.Segments) < 2 {
		t.Fatalf("segments: %d", len(l.Segments))
	}
	first, last := l.Segments[0], l.Segments[len(l.Segments)-1]
	if first.Top != 0 || math.Abs(last.Top+last.Height-l.ScaledH) > 0.01 {
		t.Fatalf("coverage: first %+v last %+v scaled %v", first, last, l.ScaledH)
	}
	for i := 1; i < len(l.Segments); i++ {
		if l.Segments[i].OverlapPrev < 0.08*1680 {
			t.Fatalf("segment %d overlap too small: %v", i, l.Segments[i].OverlapPrev)
		}
	}
	// US Letter in landscape view: three parts.
	l = ScoreLayout(Dims{PageW: 612, PageH: 792, ViewW: 1680, ViewH: 1264}, DefaultScoreOptions)
	if len(l.Segments) != 3 {
		t.Fatalf("landscape letter segments: %d", len(l.Segments))
	}
	// A wide page fits on one screen.
	l = ScoreLayout(Dims{PageW: 842, PageH: 595, ViewW: 1264, ViewH: 1680}, DefaultScoreOptions)
	if len(l.Segments) != 1 || l.Segments[0].OffsetY <= 0 {
		t.Fatalf("wide page: %+v", l)
	}
}

func TestStepAndZones(t *testing.T) {
	segs := func(int) int { return 3 }
	s := StepPosition(Position{1, 0}, +1, 2, segs)
	if s.Page != 1 || s.Segment != 1 || s.PageChanged {
		t.Fatalf("%+v", s)
	}
	s = StepPosition(Position{1, 2}, +1, 2, segs)
	if s.Page != 2 || s.Segment != 0 || !s.PageChanged {
		t.Fatalf("%+v", s)
	}
	s = StepPosition(Position{2, 2}, +1, 2, segs)
	if s.Moved || s.Edge != "last" {
		t.Fatalf("%+v", s)
	}
	s = StepPosition(Position{2, 0}, -1, 2, segs)
	if s.Page != 1 || s.Segment != 2 {
		t.Fatalf("%+v", s)
	}
	s = StepPosition(Position{1, 0}, -1, 2, segs)
	if s.Moved || s.Edge != "first" {
		t.Fatalf("%+v", s)
	}
	if TapZone("book", 0.1, 0.5) != "prev" || TapZone("book", 0.9, 0.5) != "next" || TapZone("book", 0.5, 0.5) != "menu" {
		t.Fatal("book zones")
	}
	if TapZone("score", 0.5, 0.5) != "menu" || TapZone("score", 0.9, 0.9) != "next" || TapZone("score", 0.1, 0.1) != "prev" {
		t.Fatal("score zones")
	}
	// the middle third opens the menu from top to bottom, as in a book
	if TapZone("score", 0.5, 0.03) != "menu" || TapZone("score", 0.4, 0.95) != "menu" || TapZone("score", 0.3, 0.03) != "prev" || TapZone("score", 0.7, 0.97) != "next" {
		t.Fatal("score menu zone")
	}
	if ProgressPercent(Position{2, 2}, 2, 3) != 100 || ProgressPercent(Position{1, 0}, 4, 1) != 25 {
		t.Fatal("progress")
	}
}

func TestClassify(t *testing.T) {
	for name, want := range map[string]bool{"a.pdf": false, "._a.pdf": true, ".DS_Store": true, "a.pdf.part": true, "a.txt": true, "~$a.pdf": true, "A.PDF": false, "a.png": false, "a.JPG": false, "a.jpeg": false, "a.gif": true} {
		if ShouldIgnore(name) != want {
			t.Errorf("ShouldIgnore(%q) != %v", name, want)
		}
	}
	// The folder decides, never the name.
	for path, want := range map[string]string{
		"钢琴谱 - C大调练习曲.pdf":                TypeBook,
		"Sonatina in G - Piano Score.pdf": TypeBook,
		"Chopin_Op.9_No.2.pdf":            TypeBook,
		"纸上的光 - 林默.pdf":                   TypeBook,
		"novels/deep/a.pdf":               TypeBook,
		"Scores/anything.pdf":             TypeScore,
		"scores/sub/anything.pdf":         TypeScore,
		"钢琴谱/夜曲.pdf":                      TypeScore,
		"Scores/picture.png":              "",
		"Copybooks/a.pdf":                 TypeCopybook,
		"06_素描/人像/a.jpg":                  TypeDrawing,
		"Drawings/book.pdf":               TypeDrawing,
		"素描/x.sgf":                        "",
		"copybooks/a.PNG":                 TypeCopybook,
		"字帖/兰亭序.jpg":                      TypeCopybook,
		"Copybooks/notes.txt":             "",
		"Covers/a.png":                    KindCover,
		"封面/a.jpeg":                       KindCover,
		"Covers/a.pdf":                    "",
		"picture.png":                     "",
		"other/Scores/a.pdf":              TypeBook,
		"Scores/._a.pdf":                  "",
		"Copybooks/a.png.part":            "",
	} {
		if got := Classify(path); got != want {
			t.Errorf("Classify(%q) = %q, want %q", path, got, want)
		}
	}
	if BaseName("兰亭序.PNG") != "兰亭序" || BaseName("a.b.pdf") != "a.b" || BaseName("x.jpeg") != "x" {
		t.Error("BaseName")
	}
	if TypeLabel(TypeCopybook) != "字帖" || TypeLabel(TypeScore) != "琴谱" || TypeLabel(TypeGo) != "棋谱" || TypeLabel(TypeBook) != "书籍" {
		t.Error("TypeLabel")
	}
	title, author := ParseTitleAuthor("纸上的光 - 林默.pdf")
	if title != "纸上的光" || author != "林默" {
		t.Errorf("got %q / %q", title, author)
	}
	title, author = ParseTitleAuthor("[Mara Quill] The_Lighthouse_Ledger.pdf")
	if title != "The Lighthouse Ledger" || author != "Mara Quill" {
		t.Errorf("got %q / %q", title, author)
	}
	title, author = ParseTitleAuthor("钢琴谱 - C大调练习曲.pdf")
	if title != "C大调练习曲" || author != "" {
		t.Errorf("got %q / %q", title, author)
	}
}

func TestSearchHelpers(t *testing.T) {
	hay := Fold("Light on Paper. The LIGHT returns; 纸上的光与光")
	hits := FindAll(hay, Fold("light"), 10)
	if len(hits) != 2 || hits[0] != 0 {
		t.Fatalf("hits %v", hits)
	}
	if got := FindAll(hay, Fold("光"), 10); len(got) != 2 {
		t.Fatalf("cjk hits %v", got)
	}
	sn := MakeSnippet([]rune("0123456789abcdefghij"), 10, 3, 4)
	if sn.Before != "…6789" || sn.Match != "abc" || sn.After != "defg…" {
		t.Fatalf("%+v", sn)
	}
	if NormalizeQuery("  a   b ") != "a b" {
		t.Fatal("normalize")
	}
}

func TestExportFormats(t *testing.T) {
	items := []Annotation{
		{ID: "a2", Kind: "note", Page: 3, Note: "second", CreatedAt: "2026-01-02T03:04:05Z", BookID: "b", BookTitle: "纸上的光", BookAuthor: "林默", BookType: "book"},
		{ID: "a1", Kind: "highlight", Page: 1, Text: "光 <b>", Note: "n1", CreatedAt: "2026-01-01T03:04:05Z", BookID: "b", BookTitle: "纸上的光", BookAuthor: "林默", BookType: "book"},
		{ID: "ink-2", Kind: "ink", Page: 2, StrokeCount: 4, CreatedAt: "2026-01-01T03:04:05Z", BookID: "s", BookTitle: "夜曲", BookType: "score"},
		{ID: "a3", Kind: "bookmark", Page: 5, Label: "第 5 页", CreatedAt: "2026-01-01T03:04:05Z", BookID: "s", BookTitle: "夜曲", BookType: "score"},
	}
	js, ext, err := ExportNotes(items, "json", "2026-02-01T00:00:00Z")
	if err != nil || ext != "json" {
		t.Fatal(err)
	}
	var doc jsonDoc
	if err := json.Unmarshal([]byte(js), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Format != "readeros-notes" || len(doc.Books) != 2 || !strings.Contains(js, "光 <b>") {
		t.Fatalf("json: %s", js)
	}
	md, _, _ := ExportNotes(items, "md", "2026-02-01T00:00:00Z")
	for _, want := range []string{"# ReaderOS 笔记导出", "## 纸上的光", "> 光 <b>", "**笔记：** n1", "### 手写标注 · 第 2 页", "### 书签 · 第 5 页"} {
		if !strings.Contains(md, want) {
			t.Errorf("md lacks %q", want)
		}
	}
	if strings.Contains(md, "\n\n\n") {
		t.Error("md has blank runs")
	}
	txt, _, _ := ExportNotes(items, "txt", "2026-02-01T00:00:00Z")
	for _, want := range []string{"书名：纸上的光", "作者：林默", "[高亮] 第 1 页", "高亮内容：光 <b>", "用户笔记：second", "类型：琴谱", "（4 笔）"} {
		if !strings.Contains(txt, want) {
			t.Errorf("txt lacks %q", want)
		}
	}
	if strings.Index(txt, "[高亮] 第 1 页") > strings.Index(txt, "[笔记] 第 3 页") {
		t.Error("items not in page order")
	}
	empty, _, _ := ExportNotes(nil, "txt", "2026-02-01T00:00:00Z")
	if !strings.Contains(empty, "（没有任何标注）") {
		t.Error("empty export")
	}
	if _, _, err := ExportNotes(nil, "docx", ""); err == nil {
		t.Error("unknown format accepted")
	}
}

// A number in front of a folder name only puts the folders in order: it is
// not part of the name, neither for sorting the files nor on the screen.
func TestFolderNumbers(t *testing.T) {
	for in, want := range map[string]string{
		"02_钢琴谱": "钢琴谱", "3_楷书": "楷书", "10-Chopin": "Chopin", "1. Bach": "Bach", "2、行书": "行书",
		"1939_镰仓十番棋": "1939 镰仓十番棋", // a year is not such a number
		"100 Years":  "100 Years",  // nor is a number that is a word of the name
		"1984":       "1984",
		"12_":        "12",
		"a__b_ c":    "a b c",
		"1930年代":     "1930年代",
		"001_first":  "first",
		"0001_first": "0001 first",
	} {
		if got := FolderLabel(in); got != want {
			t.Errorf("FolderLabel(%q) = %q, want %q", in, got, want)
		}
	}
	names := []string{"名局", "10_其他", "2_隶书", "1939_镰仓", "1_篆书", "1933_第一次"}
	sort.Slice(names, func(i, j int) bool { return FolderLess(names[i], names[j]) })
	if got := strings.Join(names, " "); got != "1_篆书 2_隶书 10_其他 1933_第一次 1939_镰仓 名局" {
		t.Errorf("the order of folders: %s", got)
	}
	if got := FileLabel("1939-12-26_执黑__木谷实_中盘胜.SGF"); got != "1939-12-26 执黑 木谷实 中盘胜" {
		t.Errorf("FileLabel: %q", got)
	}
	// a number in front of a file name gives the place and is not shown
	for in, want := range map[string]string{
		"03_红楼梦.pdf":        "红楼梦",
		"12_a_b.sgf":        "a b",
		"3-4 定式.sgf":        "3-4 定式",
		"10.5 练习.pdf":       "10.5 练习",
		"2026_年鉴.pdf":       "2026 年鉴",
		"7_.pdf":            "7",
		"1939-12-26_执黑.sgf": "1939-12-26 执黑",
	} {
		if got := FileLabel(in); got != want {
			t.Errorf("FileLabel(%q) = %q, want %q", in, got, want)
		}
	}
	if got := FileNameLabel("03_红楼梦.pdf"); got != "03 红楼梦" {
		t.Errorf("FileNameLabel: %q", got)
	}
	if title, author := ParseTitleAuthor("01_西厢记 - 金圣叹.pdf"); title != "西厢记" || author != "金圣叹" {
		t.Errorf("a numbered file: %q by %q", title, author)
	}
	files := []string{"b.pdf", "10_j.pdf", "02_z.pdf", "a.pdf", "1_y.pdf", "3-4 定式.pdf"}
	sort.Slice(files, func(i, j int) bool { return FileLess(files[i], files[j]) })
	if got := strings.Join(files, " | "); got != "1_y.pdf | 02_z.pdf | 10_j.pdf | 3-4 定式.pdf | a.pdf | b.pdf" {
		t.Errorf("the order of files: %s", got)
	}
	for path, want := range map[string]string{
		"02_钢琴谱/肖邦/夜曲/a.pdf":    TypeScore,
		"03_字帖/3_楷书/a.pdf":      TypeCopybook,
		"03_字帖/a.png":           TypeCopybook,
		"04_围棋/吴清源/a.sgf":       TypeGo,
		"4-go/a.SGF":            TypeGo,
		"01_书架/中国古典/a.pdf":      TypeBook,
		"01_书架/a.sgf":           "",
		"00_工具/a.py":            "",
		"05_图库/a.jpg":           KindCover,
		"05_图库/家人/a.jpg":        KindCover,
		"05_图库/家人/vault.json":   KindVault,
		"05_图库/家人/01_3f9a.rosp": KindLockedPicture,
		"05_图库/vault.json":      "", // the gallery itself is never a locked folder
		"05_图库/a.rosp":          "",
		"01_书架/vault.json":      "",
		"01_书架/甲/a.rosp":        "",
		"Gallery/x/notes.txt":   "",
		"2026_围棋/a.sgf":         "", // not a number that orders: another folder
		"钢琴谱 2/a.pdf":           TypeBook,
	} {
		if got := Classify(path); got != want {
			t.Errorf("Classify(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestGamesOpenFromTheLibrary(t *testing.T) {
	s := InitialNav()
	r := Transition(s, NavEvent{Type: EvOpenPage, BookID: "g", Segment: -1})
	if !r.Accepted || r.State.View != ViewReader || !r.State.Params.Direct {
		t.Fatalf("a list of the library opens the reader: %+v", r)
	}
	if back := Transition(r.State, NavEvent{Type: EvBack}); back.State.View != ViewLibrary || back.State.Params.BookID != "" {
		t.Fatalf("back from there is the library: %+v", back)
	}
	// from the page of a book, back is that page, as before
	d := Transition(s, NavEvent{Type: EvOpenBook, BookID: "b"}).State
	rd := Transition(d, NavEvent{Type: EvRead, Segment: -1}).State
	if back := Transition(rd, NavEvent{Type: EvBack}); back.State.View != ViewDetail || back.State.Params.BookID != "b" {
		t.Fatalf("back to the page of the book: %+v", back)
	}
}

func TestReadLayout(t *testing.T) {
	covers := func(l Layout, viewH float64) {
		t.Helper()
		first, last := l.Segments[0], l.Segments[len(l.Segments)-1]
		if first.Top != 0 || math.Abs(last.Top+last.Height-l.ScaledH) > 0.01 {
			t.Fatalf("the windows do not cover the page: first %+v last %+v scaled %v", first, last, l.ScaledH)
		}
		for i, s := range l.Segments {
			if s.Height != viewH || (i > 0 && s.OverlapPrev < 0.04*viewH-0.01) {
				t.Fatalf("window %d: %+v", i, s)
			}
		}
	}
	a4 := func(vw, vh float64) Dims { return Dims{PageW: 595, PageH: 842, ViewW: vw, ViewH: vh} }

	// upright, plain: the whole page, centred
	l := ReadLayout(a4(1264, 1680), 100, 0.5)
	if len(l.Segments) != 1 || math.Abs(l.ScaledH-1680) > 0.01 || l.OffsetX <= 0 || l.ScaledW > 1264 {
		t.Fatalf("upright: %+v", l)
	}
	// on its side: as wide as the screen, two windows
	l = ReadLayout(a4(1680, 1264), 100, 0.5)
	if len(l.Segments) != 2 || l.ScaledW != 1680 || l.OffsetX != 0 {
		t.Fatalf("landscape: %+v", l)
	}
	covers(l, 1264)
	// a page of the shape of the screen on its side: one window
	if l = ReadLayout(Dims{PageW: 1680, PageH: 1264, ViewW: 1680, ViewH: 1264}, 100, 0.5); len(l.Segments) != 1 {
		t.Fatalf("a wide page on a wide screen: %+v", l)
	}
	// a long page needs more than two
	if l = ReadLayout(Dims{PageW: 600, PageH: 1500, ViewW: 1680, ViewH: 1264}, 100, 0.5); len(l.Segments) < 4 {
		t.Fatalf("long page: %d windows", len(l.Segments))
	}
	covers(l, 1264)

	// enlarged: wider and taller than the screen
	l = ReadLayout(a4(1264, 1680), 180, 0.5)
	if math.Abs(l.ScaledH-1680*1.8) > 0.01 || l.ScaledW <= 1264 || len(l.Segments) != 2 {
		t.Fatalf("180%%: %+v", l)
	}
	covers(l, 1680)
	if want := -(l.ScaledW - 1264) / 2; math.Abs(l.OffsetX-want) > 0.01 {
		t.Fatalf("the middle of the page must be in the middle of the screen: %v, want %v", l.OffsetX, want)
	}
	// the edges of the page stop the window
	if l = ReadLayout(a4(1264, 1680), 180, 0); l.OffsetX != 0 {
		t.Fatalf("left edge: %v", l.OffsetX)
	}
	if l = ReadLayout(a4(1264, 1680), 180, 1); math.Abs(l.OffsetX+(l.ScaledW-1264)) > 0.01 {
		t.Fatalf("right edge: %v", l.OffsetX)
	}
	// out of range: the nearest allowed enlargement
	if a, b := ReadLayout(a4(1264, 1680), 0, 0.5), ReadLayout(a4(1264, 1680), 100, 0.5); a.Scale != b.Scale {
		t.Fatalf("zoom 0 must be the plain page")
	}
	if a, b := ReadLayout(a4(1264, 1680), 900, 0.5), ReadLayout(a4(1264, 1680), 180, 0.5); a.Scale != b.Scale {
		t.Fatalf("zoom 900 must be the largest allowed")
	}
	// never more pixels than the renderer takes
	l = ReadLayout(Dims{PageW: 600, PageH: 1500, ViewW: 1680, ViewH: 1264}, 180, 0.5)
	if l.ScaledW*l.ScaledH > 13e6+1 {
		t.Fatalf("%.0f pixels", l.ScaledW*l.ScaledH)
	}
	covers(l, 1264)
}
