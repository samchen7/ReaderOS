package ui

import (
	"fmt"
	"image"
	"strings"

	"readeros/internal/core"
	"readeros/internal/gfx"
	"readeros/internal/library"
)

// A shelf shows the folders the user made on the computer. The library has
// four shelves (reading, scores, copybooks, game records); a tap on one
// shows what its folder holds: the folders in it first, each with its
// picture (the portrait of the composer, of the player) or a plain tile,
// then the books with their covers. A tap on a folder goes into it, the
// arrow above goes out again, to the page that was left. There is nothing
// to sort on the device: the folders are the order.
//
// Inside a folder of the game records the shelf is a list, not a grid of
// covers. A collection of games has hundreds of files that look alike, and
// what tells them apart is the name the user gave them: one row for each
// folder and each file, in the order of their names. A game opens on its
// board at once, and back from the board is this list on the page it was
// left.

const folderRowH = 92

// dirOf is the folder of a shelf that is shown, "" = the shelf itself.
func (a *App) dirOf(typ string) string { return a.settings.Dirs[typ] }

func (a *App) setDir(typ, dir string) {
	if a.settings.Dirs[typ] == dir {
		return
	}
	if a.settings.Dirs == nil {
		a.settings.Dirs = map[string]string{}
	}
	if dir == "" {
		delete(a.settings.Dirs, typ)
	} else {
		a.settings.Dirs[typ] = dir
	}
	a.saveSettings()
}

// listShelf reports whether what is shown is a list of rows (a folder of
// the game records) and not a grid of covers.
func (v *libraryView) listShelf(a *App) bool {
	return a.settings.Category == core.TypeGo && a.dirOf(core.TypeGo) != ""
}

// count is what the screen of the library lists: the folders and the files
// of the folder that is shown.
func (v *libraryView) count(a *App) int { return len(v.folder.Dirs) + len(v.folder.Files) }

func parentDir(dir string) string {
	if i := strings.LastIndex(dir, "/"); i >= 0 {
		return dir[:i]
	}
	return ""
}

func (v *libraryView) reloadFolder(a *App) {
	lib, typ := a.env.Lib, a.settings.Category
	v.rowStates = map[string]library.State{}
	v.cardOf = map[string]library.Card{}
	was := a.dirOf(typ)
	dir := was
	for {
		v.folder = lib.Folder(typ, dir)
		if dir == "" || len(v.folder.Dirs)+len(v.folder.Files) > 0 {
			break
		}
		dir = parentDir(dir) // the folder is gone: the one above it
	}
	if dir != was {
		a.setDir(typ, dir)
		v.page = v.dirPages[typ+"/"+dir]
	}
	v.clamp(a)
}

// enterDir shows another folder of the shelf: one inside the folder that is
// shown (on its first page), or one above it (on the page it was left).
func (v *libraryView) enterDir(a *App, dir string, down bool) {
	typ := a.settings.Category
	if v.dirPages == nil {
		v.dirPages = map[string]int{}
	}
	v.dirPages[typ+"/"+a.dirOf(typ)] = v.page
	a.setDir(typ, dir)
	v.page = 0
	if !down {
		v.page = v.dirPages[typ+"/"+dir]
	}
	v.reloadFolder(a)
	a.invalidate()
}

// card is the book of a file of the folder, read once for each reload.
func (v *libraryView) card(a *App, id string) (library.Card, bool) {
	if c, ok := v.cardOf[id]; ok {
		return c, c.ID != ""
	}
	c, err := a.env.Lib.Card(id)
	if err != nil {
		c = library.Card{}
	}
	v.cardOf[id] = c
	return c, c.ID != ""
}

// bodyTop is where the folders and files begin: below the shelves and,
// inside a folder, below the way out of it.
func (v *libraryView) bodyTop(a *App) int {
	y := a.contentRect().Min.Y + 24 + 90 + 96
	if a.dirOf(a.settings.Category) != "" {
		y += 88
	}
	return y
}

// folderRows is the y of the first row and the number of rows on a page.
func (v *libraryView) folderRows(a *App) (y, per int) {
	y = v.bodyTop(a)
	return y, max(1, (a.contentRect().Max.Y-96-y)/folderRowH)
}

// crumbs is the path of the folder that is shown, as wide as fits: the
// folders nearest to it, with "…" for those left out.
func crumbs(dir string, size, maxW int) string {
	parts := strings.Split(dir, "/")
	for i := range parts {
		parts[i] = core.FolderLabel(parts[i])
	}
	const sep = " › "
	for from := 0; from < len(parts); from++ {
		s := strings.Join(parts[from:], sep)
		if from > 0 {
			s = "…" + sep + s
		}
		if gfx.TextWidth(s, size) <= maxW || from == len(parts)-1 {
			return gfx.Ellipsize(s, size, maxW)
		}
	}
	return ""
}

// drawWayOut is the row above the content of a folder: the arrow that goes
// out of it, and where it is.
func (v *libraryView) drawWayOut(a *App, c gfx.Canvas, top int) {
	dir := a.dirOf(a.settings.Category)
	if dir == "" {
		return
	}
	a.iconButton(c, image.Rect(margin, top, margin+96, top+72), "folder:up", "back", btnNormal, func() { v.enterDir(a, parentDir(dir), false) })
	right := a.w - margin
	if v.folder.Made {
		// a group made on the device can be renamed and dissolved here; a
		// folder of the storage is looked after on the computer
		right -= 96 + 20
		a.iconButton(c, image.Rect(right+20, top, right+20+96, top+72), "folder:edit", "pen", btnNormal, func() { v.editGroup(a, dir) })
	}
	c.TextIn(image.Rect(margin+96+20, top, right, top+72), crumbs(dir, fBody, right-margin-96-20), fBody, gfx.Black, gfx.Left)
}

// editGroup renames or dissolves a group that was made on the device. Its
// books are kept either way; no file is touched.
func (v *libraryView) editGroup(a *App, name string) {
	lib, typ := a.env.Lib, a.settings.Category
	done := func(err error) {
		if err != nil {
			a.Toast(userMessage(err))
			return
		}
		v.enterDir(a, "", false) // the group has another name or is gone: the shelf
	}
	a.dialog("group-edit", fmt.Sprintf(T("分组“%s”"), gfx.Ellipsize(name, fTitle-8, 560)), T("解散后，里面的书回到原来的文件夹。文件不会被移动或删除。"), []dialogButton{
		{id: "rename", label: T("重命名"), fn: func() {
			a.prompt("group-rename", T("分组的新名称"), name, "", 30, false, func(to string) { done(lib.RenameSection(typ, name, to)) })
		}},
		{id: "dissolve", label: T("解散分组"), fn: func() { done(lib.DissolveSection(typ, name)) }},
		{id: "cancel", label: T("取消")},
	}, nil)
}

// open opens a file of the folder: a game on its board at once, anything
// else on the page of the book.
func (v *libraryView) open(a *App, f library.FolderFile) {
	if !core.IsSGFName(f.Name) {
		a.dispatch(core.NavEvent{Type: core.EvOpenBook, BookID: f.ID})
		return
	}
	v.opened = f
	a.dispatch(core.NavEvent{Type: core.EvOpenPage, BookID: f.ID, Segment: -1})
}

// drawList is a folder of the game records: one row for each folder and file.
func (v *libraryView) drawList(a *App, c gfx.Canvas) {
	area := a.contentRect()
	dir := a.dirOf(a.settings.Category)
	y, per := v.folderRows(a)
	rows := len(v.folder.Dirs) + len(v.folder.Files)
	for i := v.page * per; i < rows && i < (v.page+1)*per; i++ {
		r := image.Rect(margin, y, a.w-margin, y+folderRowH-12)
		outline(c, r, gfx.Black)
		text := image.Rect(r.Min.X+24, r.Min.Y, r.Max.X-24, r.Max.Y)
		if i < len(v.folder.Dirs) {
			d := v.folder.Dirs[i]
			drawIcon(c, image.Rect(text.Min.X, r.Min.Y, text.Min.X+48, r.Max.Y), "folder", gfx.Black)
			note := fmt.Sprintf("%d", d.Count)
			nw := gfx.TextWidth(note, fSmall)
			c.TextIn(image.Rect(text.Max.X-nw, r.Min.Y, text.Max.X, r.Max.Y), note, fSmall, gfx.Dark, gfx.Right)
			lr := image.Rect(text.Min.X+48+20, r.Min.Y, text.Max.X-nw-24, r.Max.Y)
			c.TextIn(lr, gfx.Ellipsize(d.Label, fBody, lr.Dx()), fBody, gfx.Black, gfx.Left)
			a.hit(r, fmt.Sprintf("folder:dir:%d", i), func() { v.enterDir(a, strings.TrimPrefix(dir+"/"+d.Name, "/"), true) })
		} else {
			f := v.folder.Files[i-len(v.folder.Dirs)]
			note := v.rowNote(a, f)
			nw := gfx.TextWidth(note, fSmall)
			if note != "" {
				c.TextIn(image.Rect(text.Max.X-nw, r.Min.Y, text.Max.X, r.Max.Y), note, fSmall, gfx.Dark, gfx.Right)
				nw += 24
			}
			lr := image.Rect(text.Min.X, r.Min.Y, text.Max.X-nw, r.Max.Y)
			c.TextIn(lr, gfx.Ellipsize(f.Label, fBody, lr.Dx()), fBody, gfx.Black, gfx.Left)
			a.hit(r, "book:"+f.ID, func() { v.open(a, f) })
		}
		y += folderRowH
	}
	a.pager(c, area.Max.Y-96+8, "library", v.page, v.pages(a), func(d int) { v.pageBy(a, d) })
}

// drawGrid is a shelf, or a folder of one: the folders with their pictures,
// then the books with their covers.
func (v *libraryView) drawGrid(a *App, c gfx.Canvas) {
	area := a.contentRect()
	dir := a.dirOf(a.settings.Category)
	y := v.bodyTop(a)
	cols, rows := v.grid(a)
	per := cols * rows
	gap := 32
	footer := 96
	cw := (a.w - 2*margin - (cols-1)*gap) / cols
	cellH := (area.Max.Y - footer - y) / rows
	coverH := min(cw*4/3, cellH-104)
	coverW := coverH * 3 / 4
	n := len(v.folder.Dirs) + len(v.folder.Files)
	for i, at := 0, v.page*per; i < per && at+i < n; i++ {
		cx := margin + (i%cols)*(cw+gap)
		cy := y + (i/cols)*cellH
		cover := image.Rect(cx+(cw-coverW)/2, cy, cx+(cw-coverW)/2+coverW, cy+coverH)
		cell := image.Rect(cx, cy, cx+cw, cy+cellH-12)
		title, sub := "", ""
		if at+i < len(v.folder.Dirs) {
			d := v.folder.Dirs[at+i]
			a.drawFolderTile(c, cover, d)
			title, sub = d.Label, fmt.Sprintf(T("%d 项"), d.Count)
			a.hit(cell, fmt.Sprintf("folder:dir:%d", at+i), func() { v.enterDir(a, strings.TrimPrefix(dir+"/"+d.Name, "/"), true) })
		} else {
			f := v.folder.Files[at+i-len(v.folder.Dirs)]
			card, ok := v.card(a, f.ID)
			if !ok {
				continue
			}
			a.drawCover(c, cover, card)
			title, sub = card.Title, T("未读")
			switch {
			case card.Indexing:
				sub = T("正在建立索引…")
			case card.State.Finished:
				sub = T("已读完")
			case card.State.LastOpenedAt != "":
				sub = fmt.Sprintf(T("%d%% · 第 %d 页"), card.State.Percent, card.State.Page)
			}
			a.hit(cell, "book:"+f.ID, func() { v.open(a, f) })
		}
		c.TextIn(image.Rect(cx, cover.Max.Y+8, cx+cw, cover.Max.Y+48), gfx.Ellipsize(title, fSmall, cw), fSmall, gfx.Black, gfx.Center)
		c.TextIn(image.Rect(cx, cover.Max.Y+48, cx+cw, cover.Max.Y+84), sub, fTiny, gfx.Dark, gfx.Center)
	}
	a.pager(c, area.Max.Y-footer+8, "library", v.page, v.pages(a), func(d int) { v.pageBy(a, d) })
}

// folderSheets draws what tells a folder from a book or a picture: a white
// sheet with the edges of two more behind it. It returns the sheet in front
// (its outline is left to the caller, who draws into it first), the radius
// of its corners, and the measure of the tile: 360 units across.
func folderSheets(c gfx.Canvas, r image.Rectangle) (front image.Rectangle, radius int, px func(int) int) {
	scale := float64(r.Dx()) / 360
	px = func(v int) int { return int(float64(v) * scale) }
	step := max(5, px(12))
	radius = max(6, px(14))
	for i := 2; i >= 1; i-- {
		back := image.Rect(r.Min.X+i*step, r.Min.Y+(2-i)*step, r.Max.X-(2-i)*step, r.Max.Y-i*step)
		c.RoundFill(back, radius, gfx.White)
		c.RoundBox(back, radius, lineW, gfx.Black)
	}
	front = image.Rect(r.Min.X, r.Min.Y+2*step, r.Max.X-2*step, r.Max.Y)
	c.RoundFill(front, radius, gfx.White)
	return front, radius, px
}

// drawFolderTile is a folder on a shelf: its picture, or its name on a
// plain tile, with the edges of two more sheets behind it, which is what
// tells a folder from a book.
func (a *App) drawFolderTile(c gfx.Canvas, r image.Rectangle, d library.FolderDir) {
	front, radius, px := folderSheets(c, r)
	if img := a.folderImage(d.Picture); img != nil {
		c.BlitScaled(img, front.Inset(lineW))
		c.RoundClip(front, radius, gfx.White)
		c.RoundBox(front, radius, lineW, gfx.Black)
		return
	}
	inner := front.Inset(px(30))
	drawIcon(c, image.Rect(inner.Min.X, inner.Min.Y, inner.Min.X+max(36, px(64)), inner.Min.Y+max(36, px(64))), "folder", gfx.Black)
	size := max(24, px(46))
	y := inner.Min.Y + max(36, px(64)) + px(44)
	for _, line := range gfx.Wrap(d.Label, size, inner.Dx(), 3) {
		c.Text(inner.Min.X, y+size, line, size, gfx.Black)
		y += size * 4 / 3
	}
	c.RoundBox(front, radius, lineW, gfx.Black)
}

// folderImage returns the picture of a folder, or nil. The decoded pictures
// are kept, like the covers of the books.
func (a *App) folderImage(key string) *image.Gray {
	if key == "" || a.env.Lib == nil {
		return nil
	}
	if img, ok := a.folderPics[key]; ok {
		return img
	}
	if a.folderPics == nil || len(a.folderPics) >= 12 {
		a.folderPics = map[string]*image.Gray{}
	}
	img := a.env.Lib.FolderImage(key)
	a.folderPics[key] = img
	return img
}

// rowNote is what the end of the row of a file says: how far it was read.
func (v *libraryView) rowNote(a *App, f library.FolderFile) string {
	st, ok := v.rowStates[f.ID]
	if !ok {
		st = a.env.Lib.GetState(f.ID)
		v.rowStates[f.ID] = st
	}
	switch {
	case st.Finished:
		return T("已读完")
	case st.LastOpenedAt != "":
		return fmt.Sprintf("%d%%", st.Percent)
	case !core.IsSGFName(f.Name):
		return "PDF"
	}
	return ""
}
