package ui

import (
	"fmt"
	"image"
	"strings"
	"time"

	"readeros/internal/core"
	"readeros/internal/dict"
	"readeros/internal/gfx"
	"readeros/internal/hal"
	"readeros/internal/i18n"
	"readeros/internal/library"
)

// ---- library ------------------------------------------------------------------------

type libraryView struct {
	all  int
	page int

	// the folder of the shelf that is shown (see folderlist.go)
	folder    library.Folder
	dirPages  map[string]int           // the page each folder was left on
	rowStates map[string]library.State // of the rows drawn since the last reload
	cardOf    map[string]library.Card  // of the covers drawn since the last reload
	opened    library.FolderFile       // the file the reader was last opened with
}

func (v *libraryView) enter(a *App) { v.reload(a) }

func (v *libraryView) reload(a *App) {
	if a.env.Lib == nil {
		return
	}
	v.all = a.env.Lib.Count("")
	v.reloadFolder(a)
}

func (v *libraryView) grid(a *App) (cols, rows int) {
	if a.w > a.h {
		return 5, 1
	}
	return 3, 3
}

func (v *libraryView) pages(a *App) int {
	per := 0
	if v.listShelf(a) {
		_, per = v.folderRows(a)
	} else {
		cols, rows := v.grid(a)
		per = cols * rows
	}
	return max(1, (v.count(a)+per-1)/per)
}

func (v *libraryView) clamp(a *App) { v.page = min(max(0, v.page), v.pages(a)-1) }

func (v *libraryView) pageBy(a *App, dir int) {
	old := v.page
	v.page += dir
	v.clamp(a)
	if v.page != old {
		a.invalidate()
	}
}

// The shelves of the library, one per type of content, in the order of
// their chips.
var (
	categoryLabels = []string{"阅读", "琴谱", "字帖", "棋谱", "素描"}
	categoryTypes  = []string{core.TypeBook, core.TypeScore, core.TypeCopybook, core.TypeGo, core.TypeDrawing}
)

// categoryLabel is the name of the shelf of a type.
func categoryLabel(typ string) string {
	for i, t := range categoryTypes {
		if t == typ {
			return TC("list", categoryLabels[i])
		}
	}
	return T(core.TypeLabel(typ))
}

func (v *libraryView) draw(a *App, c gfx.Canvas) {
	area := a.contentRect()
	y := area.Min.Y + 24
	c.TextIn(image.Rect(margin, y, a.w-margin, y+70), TC("tab", "书架"), fTitle, gfx.Black, gfx.Left)
	a.button(c, image.Rect(a.w-margin-200, y, a.w-margin, y+70), "library:rescan", T("刷新"), btnNormal, func() {
		a.Rescan("manual")
		a.Toast(T("正在扫描 Books 文件夹…"))
	})
	y += 90
	a.chips(c, margin, y, "category", categoryLabels, categoryTypes, a.settings.Category, func(val string) {
		if a.settings.Category != val {
			a.settings.Category = val
			a.saveSettings()
			v.page = v.dirPages[val+"/"+a.dirOf(val)]
			v.reload(a)
			a.invalidate()
		} else if a.dirOf(val) != "" { // the shelf that is shown: back to its first folder
			v.enterDir(a, "", false)
		}
	})
	v.drawWayOut(a, c, y+96)
	if v.count(a) == 0 {
		msg := T("这个分类里还没有内容。")
		if v.all == 0 {
			msg = T("书架是空的。\n用电脑把文件放进设备的 Books 文件夹，这里会自动出现。")
		}
		c.Paragraph(margin, v.bodyTop(a)+40, a.w-2*margin, msg, fBody, gfx.Black, 10)
		return
	}
	if v.listShelf(a) {
		v.drawList(a, c)
	} else {
		v.drawGrid(a, c)
	}
}

// pager draws "previous / n of m / next" controls.
func (a *App) pager(c gfx.Canvas, y int, id string, page, pages int, turn func(dir int)) {
	if pages <= 1 {
		return
	}
	prev, next := btnNormal, btnNormal
	if page == 0 {
		prev = btnDisabled
	}
	if page >= pages-1 {
		next = btnDisabled
	}
	a.button(c, image.Rect(margin, y, margin+220, y+76), id+":prev", T("上一页"), prev, func() { turn(-1) })
	a.button(c, image.Rect(a.w-margin-220, y, a.w-margin, y+76), id+":next", T("下一页"), next, func() { turn(1) })
	c.TextIn(image.Rect(margin+240, y, a.w-margin-240, y+76), fmt.Sprintf("%d / %d", page+1, pages), fSmall, gfx.Black, gfx.Center)
}

// ---- detail ---------------------------------------------------------------------------

type detailView struct {
	card    library.Card
	found   bool
	picking bool // a cover is being chosen from the gallery
	gallery galleryGrid
}

func (v *detailView) enter(a *App) {
	v.picking = false
	v.reload(a)
}

func (v *detailView) reload(a *App) {
	if a.env.Lib == nil {
		v.found = false
		return
	}
	card, err := a.env.Lib.Card(a.nav.Params.BookID)
	v.card, v.found = card, err == nil && !card.Missing
}

func (v *detailView) draw(a *App, c gfx.Canvas) {
	if v.picking && v.found {
		v.drawPicker(a, c)
		return
	}
	y := a.header(c, 32, T("详情"), "detail:back", a.goBack)
	if !v.found {
		c.Paragraph(margin, y+20, a.w-2*margin, T("这本书的文件已不在设备上。把同一个 PDF 放回 Books 文件夹后，阅读进度和笔记都会恢复。"), fBody, gfx.Black, 6)
		return
	}
	card := v.card
	copybook := core.IsPictureBook(card.Type, card.File) // a copybook or a picture of a drawing
	drawing := card.Type == core.TypeDrawing
	record := core.IsSGFName(card.File) // a game record: it has moves, not pages
	coverW := min(432, a.w/3)
	cover := image.Rect(margin, y, margin+coverW, y+coverW*4/3)
	a.drawCover(c, cover, card)
	tx := cover.Max.X + 40
	ty := y
	for _, line := range gfx.Wrap(card.Title, fTitle, a.w-margin-tx, 3) {
		c.Text(tx, ty+fTitle, line, fTitle, gfx.Black)
		ty += 62
	}
	ty += 10
	info := []string{}
	switch {
	case card.Author == "":
	case core.IsSGFName(card.File): // the event or the date of the game: it has no author
		info = append(info, card.Author)
	default:
		info = append(info, T("作者：")+card.Author)
	}
	info = append(info, T("类型：")+T(core.TypeLabel(card.Type)))
	if record {
		info = append(info, fmt.Sprintf(T("手数：%d"), card.PageCount-1))
	} else {
		info = append(info, fmt.Sprintf(T("页数：%d"), card.PageCount))
	}
	switch {
	case copybook || record:
	case card.Indexing || !card.Indexed:
		info = append(info, T("文字层：正在检查…"))
	case card.TextLayer:
		info = append(info, T("文字层：有（可搜索、可高亮）"))
	default:
		info = append(info, T("文字层：无（扫描件，可手写标注）"))
	}
	switch {
	case card.State.LastOpenedAt == "":
		info = append(info, T("进度：尚未开始"))
	case record:
		info = append(info, fmt.Sprintf(T("上次看到：第 %d 手"), card.State.Page-1))
	case copybook:
		info = append(info, fmt.Sprintf(T("上次看到：第 %d 页"), card.State.Page))
	default:
		info = append(info, fmt.Sprintf(T("进度：第 %d 页 · %d%%"), card.State.Page, card.State.Percent))
	}
	if !copybook && !record {
		info = append(info, fmt.Sprintf(T("高亮 %d · 笔记 %d · 书签 %d · 手写 %d 页"), card.Counts.Highlights, card.Counts.Notes, card.Counts.Bookmarks, card.Counts.Ink))
	}
	for _, l := range info {
		c.TextIn(image.Rect(tx, ty, a.w-margin, ty+46), l, fSmall, gfx.Black, gfx.Left)
		ty += 50
	}
	c.TextIn(image.Rect(tx, ty+6, a.w-margin, ty+44), card.File, fTiny, gfx.Dark, gfx.Left)

	by := max(cover.Max.Y, ty+60) + 40
	full := image.Rect(margin, by, a.w-margin, by+rowH)
	readLabel := T("开始阅读")
	switch {
	case record && card.State.LastOpenedAt != "":
		readLabel = fmt.Sprintf(T("继续看棋谱（第 %d 手）"), card.State.Page-1)
	case record:
		readLabel = T("打开棋谱")
	case drawing && card.State.LastOpenedAt != "":
		readLabel = fmt.Sprintf(T("继续看素描（第 %d 页）"), card.State.Page)
	case drawing:
		readLabel = T("打开素描")
	case copybook && card.State.LastOpenedAt != "":
		readLabel = fmt.Sprintf(T("继续临帖（第 %d 页）"), card.State.Page)
	case copybook:
		readLabel = T("打开字帖")
	case card.State.LastOpenedAt != "":
		readLabel = fmt.Sprintf(T("继续阅读（第 %d 页）"), card.State.Page)
	}
	a.button(c, full, "detail:read", readLabel, btnPrimary, func() { a.dispatch(core.NavEvent{Type: core.EvRead, Segment: -1}) })
	by += rowH + 20

	// the other actions, two to a row
	type action struct {
		id, label string
		fn        func()
	}
	actions := []action{{"restart", T("从头阅读"), func() { a.dispatch(core.NavEvent{Type: core.EvRead, Page: 1, Segment: 0, Restart: true}) }}}
	if record {
		actions[0].label = T("从第一手开始")
	} else if copybook {
		actions[0].label = T("从第一页开始")
	} else {
		actions = append(actions, action{"notes", fmt.Sprintf(T("查看笔记（%d）"), card.Counts.Highlights+card.Counts.Notes+card.Counts.Bookmarks+card.Counts.Ink), func() {
			a.dispatch(core.NavEvent{Type: core.EvViewBookNotes})
		}})
	}
	if card.Type != core.TypeGo { // a game is shown by its name in a list, not by a cover
		actions = append(actions, action{"cover", T("更换封面"), func() { v.chooseCover(a) }})
		actions = append(actions, action{"group", T("分组"), func() { v.chooseGroup(a, 0) }})
	}
	actions = append(actions, action{"delete", T("删除"), func() { v.confirmDelete(a) }})
	half := (a.w - 2*margin - 24) / 2
	for i, act := range actions {
		x := margin + (i%2)*(half+24)
		a.button(c, image.Rect(x, by, x+half, by+rowH), "detail:"+act.id, act.label, btnNormal, act.fn)
		if i%2 == 1 {
			by += rowH + 20
		}
	}
}

// confirmDelete asks before the file of the book is removed from the device,
// and then for the screen passcode when there is one: a book is not deleted
// by whoever happens to hold the device.
func (v *detailView) confirmDelete(a *App) {
	card := v.card
	text := T("文件会从设备里删除，无法恢复。")
	if card.HasNotes || card.State.LastOpenedAt != "" {
		text += T("\n阅读进度和笔记会保留：以后把同一个文件放回来，它们会恢复。")
	}
	a.confirm("book-delete", fmt.Sprintf(T("删除《%s》？"), gfx.Ellipsize(card.Title, fTitle-8, 620)), text, T("删除"), func() {
		a.withPasscode(T("输入密码以删除"), func() { v.deleteBook(a, card) })
	})
}

func (v *detailView) deleteBook(a *App, card library.Card) {
	lib := a.env.Lib
	a.async(func() any { return lib.DeleteBook(card.ID) }, func(res any) {
		if err, _ := res.(error); err != nil {
			a.logError("library", "cannot delete book", "error", err.Error())
			a.Toast(userMessage(err))
			return
		}
		a.libSig = "" // the folder changed: the next check compares anew
		if a.nav.Mode == core.ModeReaderOS && a.nav.View == core.ViewDetail && a.nav.Params.BookID == card.ID {
			a.dispatch(core.NavEvent{Type: core.EvBack})
		} else {
			a.libraryChanged()
		}
		a.Toast(fmt.Sprintf(T("已删除《%s》"), gfx.Ellipsize(card.Title, fSmall, 700)))
	})
}

// chooseGroup puts the book into a group of its shelf: one of the folders
// the shelf shows, or a new group. That moves no file: the library remembers
// where the book is to be shown (see library.Folder). from is the first of
// the groups that are offered, for a shelf with more than fit.
func (v *detailView) chooseGroup(a *App, from int) {
	const per = 8
	card, lib := v.card, a.env.Lib
	dirs := lib.Folder(card.Type, "").Dirs
	if from >= len(dirs) {
		from = 0
	}
	put := func(work func() error) {
		if err := work(); err != nil {
			a.Toast(userMessage(err))
			return
		}
		v.reload(a)
		a.invalidate()
	}
	var buttons []dialogButton
	for i := from; i < len(dirs) && i < from+per; i++ {
		d := dirs[i]
		label := gfx.Ellipsize(d.Label, fBody, 700)
		if strings.EqualFold(card.Section, d.Label) {
			label += T("（当前）")
		}
		buttons = append(buttons, dialogButton{id: fmt.Sprintf("to-%d", i), label: label, fn: func() {
			put(func() error { return lib.SetBookSection(card.ID, d.Label) })
		}})
	}
	if len(dirs) > per {
		buttons = append(buttons, dialogButton{id: "more", label: T("更多…"), fn: func() { v.chooseGroup(a, from+per) }})
	}
	buttons = append(buttons, dialogButton{id: "new", label: T("新建分组…"), fn: func() {
		a.prompt("group-new", T("新分组的名称"), "", "", 30, false, func(name string) {
			put(func() error { return lib.SetBookSection(card.ID, name) })
		})
	}})
	if card.SectionSet {
		buttons = append(buttons, dialogButton{id: "none", label: T("放回原来的文件夹"), fn: func() {
			put(func() error { return lib.ClearBookSection(card.ID) })
		}})
	}
	buttons = append(buttons, dialogButton{id: "cancel", label: T("取消")})
	a.dialog("group", fmt.Sprintf(T("《%s》的分组"), gfx.Ellipsize(card.Title, fTitle-8, 560)), "", buttons, nil)
}

func (v *detailView) chooseCover(a *App) {
	card := v.card
	buttons := []dialogButton{{id: "gallery", label: T("从图库选择"), primary: true, fn: func() {
		v.picking, v.gallery = true, galleryGrid{plain: true}
		a.invalidate()
	}}}
	for i, name := range library.CoverStyles {
		buttons = append(buttons, dialogButton{id: fmt.Sprintf("style-%d", i), label: T("样式：") + T(name), fn: func() {
			if err := a.env.Lib.SetCoverStyle(card.ID, i); err != nil {
				a.Toast(userMessage(err))
			}
			v.reload(a)
			a.invalidate()
		}})
	}
	if page := max(1, card.State.Page); !core.IsSGFName(card.File) {
		buttons = append(buttons, dialogButton{id: "page", label: fmt.Sprintf(T("使用第 %d 页作为封面"), page), fn: func() {
			v.coverJob(a, func(lib *library.Library) error { return lib.SetCoverFromPage(card.ID, page) })
		}})
	}
	buttons = append(buttons, dialogButton{id: "cancel", label: T("取消")})
	a.dialog("cover", T("更换封面"), "", buttons, nil)
}

// coverJob makes a cover picture in the background.
func (v *detailView) coverJob(a *App, work func(lib *library.Library) error) {
	lib := a.env.Lib
	a.Toast(T("正在生成封面…"))
	a.async(func() any { return work(lib) }, func(res any) {
		if err, _ := res.(error); err != nil {
			a.Toast(T("无法生成封面：") + err.Error())
			return
		}
		v.reload(a)
		a.Toast(T("封面已更新"))
	})
}

// ---- search ---------------------------------------------------------------------------

type searchRow struct {
	head, body string
	open       func()
}

type searchView struct {
	query   string
	scope   string
	rows    []searchRow
	page    int
	busy    bool
	summary string
	seq     int
	noDict  bool // the dictionary was asked and there is none
}

func (v *searchView) enter(a *App) {
	if v.scope == "" {
		v.scope = "all"
	}
	if v.query != "" { // notes may have changed since the last visit
		v.run(a, v.query)
	}
}

const searchRowH = 132

func (v *searchView) perPage(a *App) int {
	return max(1, (a.contentRect().Dy()-24-90-96-96-60-96)/searchRowH)
}

func (v *searchView) pages(a *App) int { return max(1, (len(v.rows)+v.perPage(a)-1)/v.perPage(a)) }

func (v *searchView) pageBy(a *App, dir int) {
	old := v.page
	v.page = min(max(0, v.page+dir), v.pages(a)-1)
	if v.page != old {
		a.invalidate()
	}
}

// Search runs a query (also used when searching selected text).
func (v *searchView) run(a *App, query string) {
	v.query = core.NormalizeQuery(query)
	v.page = 0
	v.rows = nil
	v.summary = ""
	v.noDict = false
	if v.query == "" || a.env.Lib == nil {
		a.invalidate()
		return
	}
	v.busy = true
	v.seq++
	seq, lib, scope := v.seq, a.env.Lib, v.scope
	q := v.query
	a.invalidate()
	type found struct {
		lib  library.SearchResult
		dict dictHit
	}
	set := a.env.Dict
	a.async(func() any {
		var f found
		if set != nil && (scope == "all" || scope == "dict") {
			f.dict = dictSearch(set, q, scope == "dict")
		}
		if scope != "dict" {
			f.lib = lib.Search(q, scope, "", 120)
		}
		return f
	}, func(res any) {
		if seq != v.seq {
			return
		}
		v.busy = false
		f := res.(found)
		r := f.lib
		v.noDict = scope == "dict" && (set == nil || f.dict.none)
		for _, d := range append([]dict.Result{f.dict.res}, f.dict.suggest...) {
			if !d.Found() {
				continue
			}
			d := d
			v.rows = append(v.rows, searchRow{head: T("词典 · ") + d.Word, body: firstLines(d), open: func() { a.showArticle(d) }})
		}
		for _, b := range r.Books {
			id := b.ID
			v.rows = append(v.rows, searchRow{head: T("书名 · ") + b.Title, body: strings.TrimSpace(b.Author + "  " + T(core.TypeLabel(b.Type))), open: func() {
				a.dispatch(core.NavEvent{Type: core.EvOpenBook, BookID: id})
			}})
		}
		for _, h := range r.Body {
			h := h
			v.rows = append(v.rows, searchRow{head: fmt.Sprintf(T("正文 · %s · 第 %d 页（%d 处）"), h.BookTitle, h.Page, h.Count), body: h.Snippet.Before + "【" + h.Snippet.Match + "】" + h.Snippet.After, open: func() {
				a.dispatch(core.NavEvent{Type: core.EvOpenPage, BookID: h.BookID, Page: h.Page, Segment: -1, Focus: q})
			}})
		}
		for _, n := range r.Notes {
			n := n
			v.rows = append(v.rows, searchRow{head: fmt.Sprintf(T("%s · %s · 第 %d 页"), T(core.KindLabel(n.Kind)), n.BookTitle, n.Page), body: n.Snippet.Before + "【" + n.Snippet.Match + "】" + n.Snippet.After, open: func() {
				a.dispatch(core.NavEvent{Type: core.EvOpenPage, BookID: n.BookID, Page: n.Page, Segment: -1, Focus: n.ID})
			}})
		}
		for _, n := range r.Bookmarks {
			n := n
			v.rows = append(v.rows, searchRow{head: fmt.Sprintf(T("书签 · %s · 第 %d 页"), n.BookTitle, n.Page), body: n.Label, open: func() {
				a.dispatch(core.NavEvent{Type: core.EvOpenPage, BookID: n.BookID, Page: n.Page, Segment: n.Segment})
			}})
		}
		v.summary = fmt.Sprintf(T("共 %d 条结果"), len(v.rows))
		if r.Truncated {
			v.summary += T("（正文结果较多，只显示前 120 页）")
		}
		if r.Indexing {
			v.summary += T(" · 仍有书籍在建立索引")
		}
		a.invalidate()
	})
}

func (v *searchView) draw(a *App, c gfx.Canvas) {
	area := a.contentRect()
	y := area.Min.Y + 24
	c.TextIn(image.Rect(margin, y, a.w-margin, y+70), TC("tab", "搜索"), fTitle, gfx.Black, gfx.Left)
	y += 90
	field := image.Rect(margin, y, a.w-margin, y+88)
	outline(c, field, gfx.Black)
	if v.query == "" {
		c.TextIn(field.Inset(20), T("点这里输入要搜索的内容"), fBody, gfx.Mid, gfx.Left)
	} else {
		c.TextIn(field.Inset(20), v.query, fBody, gfx.Black, gfx.Left)
	}
	a.hit(field, "search:field", func() {
		a.prompt("search-input", T("搜索书名、正文、笔记、书签和词典"), v.query, T("输入关键词"), 80, false, func(s string) { v.run(a, s) })
	})
	y += 108
	a.chips(c, margin, y, "scope", []string{"全部", "书名", "正文", "笔记", "书签", "词典"}, []string{"all", "title", "body", "notes", "bookmarks", "dict"}, v.scope, func(val string) {
		if v.scope != val {
			v.scope = val
			v.run(a, v.query)
		}
	})
	y += 96
	switch {
	case v.busy:
		c.TextIn(image.Rect(margin, y, a.w-margin, y+60), T("正在搜索…"), fBody, gfx.Black, gfx.Left)
		return
	case v.query == "":
		c.Paragraph(margin, y+10, a.w-2*margin, T("按键盘上的“中”键可以用拼音输入中文。也可以在阅读时长按选中文字，然后点“搜索”。"), fSmall, gfx.Dark, 4)
		return
	case v.noDict:
		c.Paragraph(margin, y+10, a.w-2*margin, T("还没有词典。")+T("把 StarDict 格式的词典文件用电脑放进存储里的 Dictionaries 文件夹，这里就能查词。"), fSmall, gfx.Dark, 4)
		return
	case len(v.rows) == 0:
		c.TextIn(image.Rect(margin, y, a.w-margin, y+60), fmt.Sprintf(T("没有找到“%s”"), v.query), fBody, gfx.Black, gfx.Left)
		return
	}
	c.TextIn(image.Rect(margin, y, a.w-margin, y+44), v.summary, fSmall, gfx.Dark, gfx.Left)
	y += 60
	per := v.perPage(a)
	for i := v.page * per; i < len(v.rows) && i < (v.page+1)*per; i++ {
		row := v.rows[i]
		r := image.Rect(margin, y, a.w-margin, y+searchRowH-12)
		outline(c, r, gfx.Black)
		c.TextIn(image.Rect(r.Min.X+20, r.Min.Y+8, r.Max.X-20, r.Min.Y+56), row.head, fSmall, gfx.Black, gfx.Left)
		c.TextIn(image.Rect(r.Min.X+20, r.Min.Y+60, r.Max.X-20, r.Max.Y-8), row.body, fSmall, gfx.Dark, gfx.Left)
		a.hit(r, fmt.Sprintf("search:row:%d", i), row.open)
		y += searchRowH
	}
	a.pager(c, area.Max.Y-88, "search", v.page, v.pages(a), func(d int) { v.pageBy(a, d) })
}

// ---- notes ------------------------------------------------------------------------------

type notesView struct {
	items  []core.Annotation
	all    []core.Annotation
	filter string
	page   int
}

func (v *notesView) enter(a *App) {
	if v.filter == "" {
		v.filter = "all"
	}
	v.page = 0
	v.reload(a)
}

func (v *notesView) reload(a *App) {
	v.items = v.items[:0]
	if a.env.Lib == nil {
		return
	}
	v.all = a.env.Lib.AllAnnotations(a.nav.Params.BookID)
	for _, it := range v.all {
		switch v.filter {
		case "all":
		case "note": // notes: standalone notes and highlights that carry a note
			if it.Kind != "note" && !(it.Kind == "highlight" && it.Note != "") {
				continue
			}
		default:
			if it.Kind != v.filter {
				continue
			}
		}
		v.items = append(v.items, it)
	}
	v.page = min(max(0, v.page), v.pages(a)-1)
}

const noteRowH = 150

func (v *notesView) perPage(a *App) int {
	return max(1, (a.contentRect().Dy()-24-90-96-70-96)/noteRowH)
}

func (v *notesView) pages(a *App) int { return max(1, (len(v.items)+v.perPage(a)-1)/v.perPage(a)) }

func (v *notesView) pageBy(a *App, dir int) {
	old := v.page
	v.page = min(max(0, v.page+dir), v.pages(a)-1)
	if v.page != old {
		a.invalidate()
	}
}

func noteSummary(it core.Annotation) string {
	switch it.Kind {
	case "highlight":
		if it.Note != "" {
			return it.Text + T(" ／ 笔记：") + it.Note
		}
		return it.Text
	case "note":
		return it.Note
	case "bookmark":
		return it.Label
	case "ink":
		return inkSummary(it.StrokeCount, it.Note)
	}
	return ""
}

func (v *notesView) draw(a *App, c gfx.Canvas) {
	area := a.contentRect()
	y := area.Min.Y + 24
	title := TC("tab", "笔记")
	if id := a.nav.Params.BookID; id != "" && a.env.Lib != nil {
		if card, err := a.env.Lib.Card(id); err == nil {
			title = T("笔记 · ") + card.Title
		}
	}
	c.TextIn(image.Rect(margin, y, a.w-margin, y+70), title, fTitle, gfx.Black, gfx.Left)
	y += 90
	a.chips(c, margin, y, "filter", []string{"全部", "高亮", "笔记", "书签", "手写"}, []string{"all", "highlight", "note", "bookmark", "ink"}, v.filter, func(val string) {
		v.filter, v.page = val, 0
		v.reload(a)
		a.invalidate()
	})
	y += 96
	sub := fmt.Sprintf(T("%d 条"), len(v.items))
	if a.nav.Params.BookID != "" {
		sub += T(" · 只显示这本书（再点一次“笔记”标签显示全部）")
	}
	c.TextIn(image.Rect(margin, y, a.w-margin, y+44), sub, fSmall, gfx.Dark, gfx.Left)
	y += 60
	if len(v.items) == 0 {
		c.Paragraph(margin, y+20, a.w-2*margin, T("还没有内容。阅读时长按文字可以高亮，点屏幕中间打开工具栏可以加书签、写笔记或手写。"), fBody, gfx.Black, 6)
		return
	}
	per := v.perPage(a)
	for i := v.page * per; i < len(v.items) && i < (v.page+1)*per; i++ {
		it := v.items[i]
		r := image.Rect(margin, y, a.w-margin, y+noteRowH-14)
		outline(c, r, gfx.Black)
		head := fmt.Sprintf(T("%s · %s · 第 %d 页"), T(core.KindLabel(it.Kind)), it.BookTitle, it.Page)
		c.TextIn(image.Rect(r.Min.X+20, r.Min.Y+8, r.Max.X-260, r.Min.Y+54), head, fSmall, gfx.Black, gfx.Left)
		c.TextIn(image.Rect(r.Max.X-250, r.Min.Y+8, r.Max.X-20, r.Min.Y+54), core.FormatTime(it.CreatedAt), fTiny, gfx.Dark, gfx.Right)
		lines := gfx.Wrap(noteSummary(it), fSmall, r.Dx()-40, 2)
		for li, l := range lines {
			c.Text(r.Min.X+20, r.Min.Y+62+fSmall+li*38-6, l, fSmall, gfx.Dark)
		}
		a.hit(r, "note:"+it.ID, func() { v.openItem(a, it) })
		y += noteRowH
	}
	a.pager(c, area.Max.Y-88, "notes", v.page, v.pages(a), func(d int) { v.pageBy(a, d) })
}

func (v *notesView) openItem(a *App, it core.Annotation) {
	buttons := []dialogButton{{id: "goto", label: fmt.Sprintf(T("跳转到第 %d 页"), it.Page), primary: true, fn: func() {
		a.dispatch(core.NavEvent{Type: core.EvOpenPage, BookID: it.BookID, Page: it.Page, Segment: it.Segment, Focus: it.ID})
	}}}
	if it.Kind == "ink" {
		// the pen opens on that page: strokes can be added or rubbed out
		buttons = append(buttons, dialogButton{id: "redraw", label: T("修改笔迹"), fn: func() {
			a.dispatch(core.NavEvent{Type: core.EvOpenPage, BookID: it.BookID, Page: it.Page, Segment: it.Segment, Focus: "edit:" + it.ID})
		}})
	}
	{
		label := T("编辑笔记")
		if it.Kind == "bookmark" {
			label = T("重命名书签")
		}
		buttons = append(buttons, dialogButton{id: "edit", label: label, fn: func() {
			initial := it.Note
			if it.Kind == "bookmark" {
				initial = it.Label
			}
			a.prompt("note-edit", label, initial, "", 400, false, func(s string) {
				if err := a.env.Lib.UpdateAnnotation(it.BookID, it.ID, s); err != nil {
					a.Toast(userMessage(err))
				}
				v.reload(a)
				a.invalidate()
			})
		}})
	}
	buttons = append(buttons, dialogButton{id: "delete", label: T("删除"), fn: func() {
		a.confirm("note-delete", fmt.Sprintf(T("删除这条%s？"), T(core.KindLabel(it.Kind))), T("删除后无法恢复。"), T("删除"), func() {
			if err := a.env.Lib.DeleteAnnotation(it.BookID, it.ID); err != nil {
				a.Toast(userMessage(err))
			}
			v.reload(a)
			a.invalidate()
		})
	}}, dialogButton{id: "close", label: T("关闭")})
	a.dialog("note-item", fmt.Sprintf(T("%s · 第 %d 页"), T(core.KindLabel(it.Kind)), it.Page), noteSummary(it), buttons, nil)
}

// ---- settings ---------------------------------------------------------------------------

// The settings are four pages, chosen with the row of choices under the
// title: what the screen looks like, how the device is connected, the device
// itself, and the gallery of pictures.
const (
	setDisplay = "display"
	setNetwork = "network"
	setDevice  = "device"
	setGallery = "gallery"
)

type settingsView struct {
	group    string
	networks []hal.Network
	scanning bool
	wifiMsg  string
	gallery  galleryGrid
}

func (v *settingsView) enter(a *App) {
	if v.group == "" {
		v.group = setDisplay
	}
	a.refreshHardwareAsync()
}

// settingsRows lays out a group of settings as rows inside one rounded frame,
// with a thin rule between two rows.
type settingsRows struct {
	a      *App
	c      gfx.Canvas
	x0, x1 int
	top, y int
}

const (
	setRowH = 124
	setPad  = 28
)

func (a *App) settingsRows(c gfx.Canvas, x0, x1, y int) *settingsRows {
	return &settingsRows{a: a, c: c, x0: x0, x1: x1, top: y, y: y}
}

// next returns the area of the next row, h pixels high.
func (s *settingsRows) next(h int) image.Rectangle {
	if s.y > s.top {
		s.c.Fill(image.Rect(s.x0+setPad, s.y, s.x1-setPad, s.y+1), gfx.Mid)
	}
	r := image.Rect(s.x0, s.y, s.x1, s.y+h)
	s.y += h
	return r
}

type rowButton struct {
	id, label string
	style     btnStyle
	fn        func()
}

// row is the usual row: a name, what it is set to now in gray under it, and
// its buttons on the right.
func (s *settingsRows) row(title, value string, buttons ...rowButton) {
	r := s.next(setRowH)
	x := r.Max.X - setPad
	for i := len(buttons) - 1; i >= 0; i-- {
		b := buttons[i]
		w := max(150, gfx.TextWidth(b.label, fSmall)+52)
		br := image.Rect(x-w, r.Min.Y+(setRowH-72)/2, x, r.Min.Y+(setRowH-72)/2+72)
		s.a.button(s.c, br, b.id, b.label, b.style, b.fn)
		x -= w + 16
	}
	text := image.Rect(r.Min.X+setPad, r.Min.Y, x-8, r.Max.Y)
	if value == "" {
		s.c.TextIn(text, title, fBody, gfx.Black, gfx.Left)
		return
	}
	s.c.TextIn(image.Rect(text.Min.X, r.Min.Y+18, text.Max.X, r.Min.Y+66), title, fBody, gfx.Black, gfx.Left)
	s.c.TextIn(image.Rect(text.Min.X, r.Min.Y+66, text.Max.X, r.Max.Y-16), gfx.Ellipsize(value, fSmall, text.Dx()), fSmall, gfx.Dark, gfx.Left)
}

// end closes the frame and returns the y under it.
func (s *settingsRows) end() int {
	if s.y > s.top {
		outline(s.c, image.Rect(s.x0, s.top, s.x1, s.y), gfx.Black)
	}
	return s.y + 28
}

// hwCall runs a hardware operation in the background and refreshes the state.
func (a *App) hwCall(what string, op func(hw Hardware) error, done func(err error)) {
	hw := a.env.HW
	if hw == nil {
		a.Toast(T("硬件服务未连接"))
		return
	}
	a.async(func() any { return op(hw) }, func(res any) {
		err, _ := res.(error)
		if err != nil {
			a.logError("hardware", what+" failed", "error", err.Error())
		}
		if done != nil {
			done(err)
		}
		a.refreshHardwareAsync()
		a.invalidate()
	})
}

// flFrameGap is the shortest time between two pictures of the brightness
// bar. A quick row of taps would otherwise queue one e-ink update per tap on
// the same spot, and the panel would show them one after another for seconds.
const flFrameGap = 300 * time.Millisecond

// setBrightness changes the front light. The light follows at once; the bar
// and the hardware get the newest level only: taps that arrive while a call
// is on its way or a picture was just shown are not queued behind it.
func (a *App) setBrightness(level int) {
	level = min(a.hw.FrontlightMax, max(0, level))
	if level == a.hw.Frontlight {
		return
	}
	if a.env.HW == nil {
		a.Toast(T("硬件服务未连接"))
		return
	}
	a.hw.Frontlight = level // optimistic: the bar follows the finger
	a.flGen++
	a.flWant = level
	a.flShow()
	if a.flBusy == 0 {
		a.flSend()
	}
}

// flSend hands the wanted level to the hardware service, one call at a time.
func (a *App) flSend() {
	hw, level := a.env.HW, a.flWant
	a.flBusy = 1
	a.async(func() any { return hw.SetFrontlight(level) }, func(res any) {
		a.flBusy = 0
		if err, _ := res.(error); err != nil {
			a.logError("hardware", "frontlight failed", "error", err.Error())
			a.flGen++ // the level on the screen is not the real one: read it again
			a.Toast(T("无法调节亮度：") + err.Error())
			a.refreshHardwareAsync()
			return
		}
		if a.flWant != level {
			a.flSend() // the level moved on while this call was under way
		}
	})
}

// flShow redraws the bar now, or when flFrameGap has passed since its last
// picture. The bar is black and white: it is shown with the fast waveform.
func (a *App) flShow() {
	wait := flFrameGap - time.Since(a.flShown)
	if wait <= 0 {
		a.flShown = time.Now()
		a.invalidateWith(hal.RefreshFast)
		return
	}
	if a.flTimer {
		return
	}
	a.flTimer = true
	time.AfterFunc(wait, func() {
		a.Post(func() {
			a.flTimer = false
			a.flShown = time.Now()
			a.invalidateWith(hal.RefreshFast)
		})
	})
}

// drawLight draws the brightness control into r (196 pixels high): the
// level, "-" and "+", and one cell per level between them.
func (a *App) drawLight(c gfx.Canvas, r image.Rectangle) {
	c.TextIn(image.Rect(r.Min.X+setPad, r.Min.Y+18, r.Max.X-setPad, r.Min.Y+66), T("亮度"), fBody, gfx.Black, gfx.Left)
	c.TextIn(image.Rect(r.Min.X+setPad, r.Min.Y+18, r.Max.X-setPad, r.Min.Y+66), fmt.Sprintf("%d / %d", a.hw.Frontlight, a.hw.FrontlightMax), fSmall, gfx.Dark, gfx.Right)
	x0, x1, y := r.Min.X+setPad, r.Max.X-setPad, r.Min.Y+88
	a.button(c, image.Rect(x0, y, x0+110, y+80), "brightness:down", "-", btnNormal, func() { a.setBrightness(a.hw.Frontlight - 1) })
	a.button(c, image.Rect(x1-110, y, x1, y+80), "brightness:up", "+", btnNormal, func() { a.setBrightness(a.hw.Frontlight + 1) })
	// One cell per level: black up to the current one. Tapping a cell
	// jumps to its level; "-" goes down to 0 (light off).
	bar := image.Rect(x0+134, y+16, x1-134, y+64)
	steps := a.hw.FrontlightMax
	for i := 1; i <= steps; i++ {
		cx0 := bar.Min.X + bar.Dx()*(i-1)/steps
		cx1 := bar.Min.X + bar.Dx()*i/steps
		cell := image.Rect(cx0+2, bar.Min.Y, cx1-2, bar.Max.Y)
		if i <= a.hw.Frontlight {
			c.RoundFill(cell, radiusFor(cell), gfx.Black)
		} else {
			outline(c, cell, gfx.Black)
		}
		a.hit(image.Rect(cx0, y, cx1, y+80), fmt.Sprintf("brightness:set:%d", i), func() { a.setBrightness(i) })
	}
}

// openLight shows the brightness control over what is being read: a panel
// at the foot of the screen, closed by a tap beside it.
func (a *App) openLight() {
	const id = "light"
	if a.hw.FrontlightMax <= 0 {
		a.Toast(T("此设备没有可调节的前光。"))
		return
	}
	a.refreshHardwareAsync() // the level may have been read long ago
	a.openOverlay(&overlay{id: id, onClose: func() {}, draw: func(c gfx.Canvas) {
		w := min(a.w-2*margin, 1184)
		box := image.Rect((a.w-w)/2, a.h-margin-196, (a.w+w)/2, a.h-margin)
		a.hit(c.Rect, id+":outside", func() { a.closeOverlay(id) })
		drawPanel(c, box)
		a.hit(box, id+":box", func() {})
		a.drawLight(c, box)
	}})
}

func (v *settingsView) draw(a *App, c gfx.Canvas) {
	area := a.contentRect()
	y := area.Min.Y + 24
	c.TextIn(image.Rect(margin, y, a.w-margin, y+70), TC("tab", "设置"), fTitle, gfx.Black, gfx.Left)
	y += 90
	a.chips(c, margin, y, "settings", []string{"显示", "连接", "设备", "图库"}, []string{setDisplay, setNetwork, setDevice, setGallery}, v.group, func(val string) {
		if v.group != val {
			if v.group == setGallery {
				a.forgetGallery() // the locked folders are locked again
			}
			v.group = val
			a.invalidate()
		}
	})
	y += 100
	if v.group == setGallery {
		v.drawGallery(a, c, y)
		return
	}
	rows := a.settingsRows(c, margin, a.w-margin, y)
	switch v.group {
	case setNetwork:
		v.drawNetwork(a, c, rows)
	case setDevice:
		v.drawDevice(a, rows)
	default:
		v.drawDisplay(a, c, rows)
	}
	rows.end()
}

// drawDisplay: brightness, orientation, language, ghost cleaning.
func (v *settingsView) drawDisplay(a *App, c gfx.Canvas, rows *settingsRows) {
	if a.hw.FrontlightMax > 0 {
		a.drawLight(c, rows.next(196))
	} else {
		rows.row(T("亮度"), T("此设备没有可调节的前光。"))
	}

	rot := T("竖屏")
	if a.env.Display.Rotation()%180 != 0 {
		rot = T("横屏")
	}
	rows.row(T("屏幕方向"), rot, rowButton{id: "display:rotate", label: T("切换横竖屏"), fn: func() { a.rotate() }})

	// the button names the other language, in that language
	now, other, otherName := "中文", i18n.English, "English"
	if a.settings.Language == i18n.English {
		now, other, otherName = "English", i18n.Chinese, "中文"
	}
	rows.row(T("语言"), now, rowButton{id: "display:language", label: otherName, fn: func() { a.setLanguage(other) }})

	rows.row(T("清除残影"), T("屏幕上留下淡淡的旧内容时用"), rowButton{id: "display:clean", label: T("立即全刷"), fn: func() { a.invalidateWith(hal.RefreshFull) }})
}

// drawNetwork: Wi-Fi, what the USB socket is used for, SSH.
func (v *settingsView) drawNetwork(a *App, c gfx.Canvas, rows *settingsRows) {
	w := a.hw.Wifi
	state := map[string]string{"disabled": T("已关闭"), "disconnected": T("未连接"), "connecting": T("连接中…"), "connected": fmt.Sprintf(T("已连接 %s"), w.SSID)}[w.State]
	if w.State == "connected" && w.IP != "" {
		state += " · " + w.IP
	}
	if w.Enabled {
		scan := T("扫描网络")
		if v.scanning {
			scan = T("扫描中…")
		}
		buttons := []rowButton{{id: "wifi:scan", label: scan, fn: func() { v.scan(a) }}}
		if w.State == "connected" {
			buttons = append(buttons, rowButton{id: "wifi:disconnect", label: T("断开连接"), fn: func() {
				a.hwCall("wifi disconnect", func(hw Hardware) error { return hw.WifiDisconnect() }, nil)
			}})
		}
		buttons = append(buttons, rowButton{id: "wifi:toggle", label: T("关闭 Wi-Fi"), fn: func() {
			a.hwCall("wifi off", func(hw Hardware) error { return hw.WifiEnable(false) }, func(error) { v.networks = nil })
		}})
		rows.row("Wi-Fi", state, buttons...)
	} else {
		rows.row("Wi-Fi", state, rowButton{id: "wifi:toggle", label: T("打开 Wi-Fi"), fn: func() {
			a.hwCall("wifi on", func(hw Hardware) error { return hw.WifiEnable(true) }, func(err error) {
				if err != nil {
					a.Toast(T("无法打开 Wi-Fi：") + err.Error())
				}
			})
		}})
	}
	if v.wifiMsg != "" {
		r := rows.next(76)
		c.TextIn(image.Rect(r.Min.X+setPad, r.Min.Y, r.Max.X-setPad, r.Max.Y), v.wifiMsg, fSmall, gfx.Black, gfx.Left)
	}
	for i, n := range v.networks {
		if i >= 4 {
			break
		}
		r := rows.next(84)
		lock := T("开放")
		if n.Secured {
			lock = T("加密")
		}
		if n.Known {
			lock += T(" · 已保存")
		}
		if w.State == "connected" && w.SSID == n.SSID {
			lock = T("已连接")
		}
		c.TextIn(image.Rect(r.Min.X+setPad+20, r.Min.Y, r.Max.X-380, r.Max.Y), n.SSID, fSmall, gfx.Black, gfx.Left)
		c.TextIn(image.Rect(r.Max.X-370, r.Min.Y, r.Max.X-setPad, r.Max.Y), fmt.Sprintf(T("%s · 信号 %d%%"), lock, n.Signal), fTiny, gfx.Dark, gfx.Right)
		a.hit(r, "wifi:net:"+n.SSID, func() { v.join(a, n) })
	}

	usb := map[string]string{hal.USBNetwork: T("网络（SSH）"), hal.USBStorage: T("存储（复制文件）"), hal.USBNone: T("仅充电")}[a.hw.USB.Mode]
	if a.hw.USB.Address != "" {
		usb += " · " + a.hw.USB.Address
	}
	mode := func(m string) btnStyle {
		if a.hw.USB.Mode == m {
			return btnPrimary
		}
		return btnNormal
	}
	rows.row("USB", usb,
		rowButton{id: "usb:network", label: T("用于网络"), style: mode(hal.USBNetwork), fn: func() { v.usb(a, hal.USBNetwork) }},
		rowButton{id: "usb:storage", label: T("用于存储"), style: mode(hal.USBStorage), fn: func() { v.usb(a, hal.USBStorage) }})

	if a.env.SSHInfo != nil {
		r := rows.next(setRowH)
		c.TextIn(image.Rect(r.Min.X+setPad, r.Min.Y+18, r.Max.X-setPad, r.Min.Y+66), "SSH", fBody, gfx.Black, gfx.Left)
		info := strings.TrimPrefix(a.env.SSHInfo(a.hw), T("SSH："))
		c.TextIn(image.Rect(r.Min.X+setPad, r.Min.Y+66, r.Max.X-setPad, r.Max.Y-16), gfx.Ellipsize(info, fSmall, r.Dx()-2*setPad), fSmall, gfx.Dark, gfx.Left)
	}
}

// drawDevice: power, screen lock, version. What needs more
// than that (recovery, rollback, the stock system) is done from a computer.
func (v *settingsView) drawDevice(a *App, rows *settingsRows) {
	bat := fmt.Sprintf("%d%%", a.hw.Battery.Percent)
	if a.hw.Battery.Charging {
		bat += T(" · 正在充电")
	}
	if !a.hw.Battery.Present {
		bat = T("未检测到电池")
	}
	rows.row(T("电池"), bat,
		rowButton{id: "power:sleep", label: T("立即休眠"), fn: a.sleep},
		rowButton{id: "system:shutdown", label: T("关机"), fn: func() {
			a.confirm("shutdown", T("关机？"), T("设备将关闭。"), T("关机"), func() { a.systemAction("shutdown") })
		}})

	if a.env.LockFile != "" {
		if a.passcodeSet() {
			rows.row(T("密码锁"), T("已开启 · 开机和唤醒时需要输入密码"),
				rowButton{id: "lock:change", label: T("修改密码"), fn: a.changePasscode},
				rowButton{id: "lock:off", label: T("关闭密码锁"), fn: a.removePasscode})
		} else {
			rows.row(T("密码锁"), T("未开启"), rowButton{id: "lock:change", label: T("设置密码"), fn: a.changePasscode})
		}
	}

	rows.row(T("版本"), a.env.Version)
}

func (v *settingsView) scan(a *App) {
	if v.scanning {
		return
	}
	hw := a.env.HW
	if hw == nil {
		a.Toast(T("硬件服务未连接"))
		return
	}
	v.scanning, v.wifiMsg = true, ""
	a.invalidate()
	a.async(func() any {
		nets, err := hw.WifiScan()
		if err != nil {
			return err
		}
		return nets
	}, func(res any) {
		v.scanning = false
		if err, ok := res.(error); ok {
			v.wifiMsg = T("扫描失败：") + err.Error()
			a.logError("wifi", "scan failed", "error", err.Error())
		} else {
			v.networks = res.([]hal.Network)
			if len(v.networks) == 0 {
				v.wifiMsg = T("没有发现网络")
			}
		}
		a.invalidate()
	})
}

func (v *settingsView) join(a *App, n hal.Network) {
	connect := func(pass string) {
		v.wifiMsg = fmt.Sprintf(T("正在连接 %s…"), n.SSID)
		a.invalidate()
		a.hwCall("wifi connect", func(hw Hardware) error { return hw.WifiConnect(n.SSID, pass) }, func(err error) {
			switch {
			case err == nil:
				v.wifiMsg = fmt.Sprintf(T("已连接 %s"), n.SSID)
			case err == hal.ErrWifiAuth:
				v.wifiMsg = fmt.Sprintf(T("无法连接 %s：密码错误或信号太弱"), n.SSID)
			default:
				v.wifiMsg = fmt.Sprintf(T("无法连接 %s：%s"), n.SSID, err.Error())
			}
		})
	}
	if !n.Secured || n.Known {
		connect("")
		return
	}
	a.promptLatin("wifi-password", fmt.Sprintf(T("输入 %s 的密码"), n.SSID), "", "", 63, func(pass string) {
		if len(pass) < 8 {
			v.wifiMsg = T("密码至少 8 位")
			a.invalidate()
			return
		}
		connect(pass)
	})
}

func (v *settingsView) usb(a *App, mode string) {
	if mode == hal.USBStorage {
		a.confirm("usb-storage", T("USB 用于存储？"), T("切换后电脑可以直接复制 PDF 到 Books 文件夹，但 USB 网络上的 SSH 会断开（Wi-Fi 上的 SSH 不受影响）。"), T("切换"), func() {
			a.hwCall("usb storage", func(hw Hardware) error { return hw.USBSetMode(mode) }, func(err error) {
				if err != nil {
					a.Toast(T("无法切换 USB：") + err.Error())
				}
			})
		})
		return
	}
	a.hwCall("usb network", func(hw Hardware) error { return hw.USBSetMode(mode) }, func(err error) {
		if err != nil {
			a.Toast(T("无法切换 USB：") + err.Error())
		}
	})
}

// setLanguage switches the interface language. Every text on the screen
// changes: the panel gets a full refresh.
func (a *App) setLanguage(lang string) {
	if lang != i18n.English {
		lang = i18n.Chinese
	}
	a.settings.Language = lang
	i18n.Set(lang)
	a.saveSettings()
	a.scopeChanged()
	a.invalidateWith(hal.RefreshFull)
}

// rotate toggles between portrait and landscape.
func (a *App) rotate() {
	next := 0
	if a.env.Display.Rotation()%180 == 0 {
		next = landscapeDeg
	}
	if err := a.env.Display.SetRotation(next); err != nil {
		a.Toast(T("无法旋转屏幕：") + err.Error())
		return
	}
	a.settings.Rotation = next
	a.saveSettings()
	a.resize()
	a.lib.clamp(a)
	a.rd.relayout(a)
	a.cb.relayout(a)
	a.scopeChanged()
	a.invalidateWith(hal.RefreshFull)
}

// restoreRotation returns to the user's orientation after a score was read
// in landscape.
func (a *App) restoreRotation() {
	if a.stopping.Load() || a.env.Display.Rotation() == a.settings.Rotation {
		return
	}
	if err := a.env.Display.SetRotation(a.settings.Rotation); err != nil {
		a.logError("display", "cannot restore rotation", "error", err.Error())
		return
	}
	a.resize()
	a.lib.clamp(a)
}
