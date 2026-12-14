package ui

import (
	"fmt"
	"image"
	"path"

	"readeros/internal/core"
	"readeros/internal/gfx"
	"readeros/internal/hal"
	"readeros/internal/library"
)

// galleryGrid shows one folder of the gallery as a grid with pages: its
// folders first, then its pictures. It is used twice: in the settings, where
// a picture is looked at and can be removed, and from the page of a book,
// where one is chosen as the cover.
type galleryGrid struct {
	page int
	per  int // tiles on a page, known after the first drawing
	n    int
	// dir is the folder shown, as a path inside the gallery; "" is the
	// gallery itself. above holds the pages of the folders on the way to it.
	dir   string
	above []int
	// plain: the grid of the cover picker. Locked folders are not there.
	plain bool
}

// galleryItem is one picture of the folder shown.
type galleryItem struct {
	rel  string // the path of its file inside the Books folder
	name string
	key  string // of its prepared copy; "" for a picture of a locked folder
	ok   bool
}

// galleryListing is what the grid shows of its folder.
type galleryListing struct {
	dirs   []library.GalleryDir
	items  []galleryItem
	locked bool // a locked folder, open
}

// galleryVault is what the interface holds of the locked folders of the
// gallery while they are open. All of it lives in memory only, and
// forgetGallery drops all of it: when the device goes to sleep, when the
// screen is locked, when the gallery is left, and on the "锁上" control.
// Nothing of it goes into the settings, the state or the log.
type galleryVault struct {
	password string                             // as typed last: tried first on the next folder
	keys     map[string]library.VaultKey        // by the path of the folder inside the gallery
	lists    map[string][]library.LockedPicture // the pictures of the open folders
	thumbs   map[string]*image.Gray             // decoded small pictures, by the path of the file
	gen      int                                // counts the forgetting: a late answer is dropped
	busy     string                             // the folder that is being unlocked, "" when none is
}

// forgetGallery locks every locked folder of the gallery again: the keys,
// the password typed and the pictures opened with them are dropped, and
// whatever shows one of those pictures is closed.
func (a *App) forgetGallery() {
	held := len(a.vault.keys) > 0 || a.vault.password != "" || a.vault.busy != ""
	a.vault = galleryVault{gen: a.vault.gen + 1}
	if a.viewer != nil && a.viewer.locked {
		a.closeOverlay("viewer")
	}
	a.closeOverlay("gallery-pass")
	if held {
		// The grid leaves the folder when it is drawn next. A full refresh:
		// no shadow of a locked picture stays on the panel.
		a.invalidateWith(hal.RefreshFull)
	}
}

func (g *galleryGrid) pages() int {
	if g.per <= 0 {
		return 1
	}
	return max(1, (g.n+g.per-1)/g.per)
}

func (g *galleryGrid) pageBy(a *App, dir int) {
	next := min(max(0, g.page+dir), g.pages()-1)
	if next != g.page {
		g.page = next
		a.Metrics.PageTurns++
		a.invalidate()
	}
}

// enter shows a folder of the folder shown.
func (g *galleryGrid) enter(a *App, dir string) {
	g.above = append(g.above, g.page)
	g.dir, g.page = dir, 0
	a.invalidate()
}

// pop goes to the folder above, to the page it was left on.
func (g *galleryGrid) pop() {
	if g.dir == "" {
		return
	}
	if g.dir = path.Dir(g.dir); g.dir == "." {
		g.dir = ""
	}
	g.page = 0
	if n := len(g.above); n > 0 {
		g.page, g.above = g.above[n-1], g.above[:n-1]
	}
}

func (g *galleryGrid) up(a *App) {
	if g.dir != "" {
		g.pop()
		a.invalidate()
	}
}

// list returns what the grid shows. A folder that is gone, and a locked
// folder whose key is not held (any more), is left for the one above it.
func (g *galleryGrid) list(a *App) galleryListing {
	lib := a.env.Lib
	if lib == nil {
		return galleryListing{}
	}
	for {
		var out galleryListing
		l := lib.GalleryFolder(g.dir)
		if l.Locked {
			if _, open := a.vault.keys[g.dir]; open && !g.plain {
				out.locked = true
				for _, p := range a.vault.lists[g.dir] {
					out.items = append(out.items, galleryItem{rel: p.Rel, name: p.Name, ok: p.OK})
				}
				return out
			}
		} else {
			for _, d := range l.Dirs {
				if g.plain {
					if d.Locked || d.Plain == 0 {
						continue
					}
					d.Count = d.Plain
				}
				out.dirs = append(out.dirs, d)
			}
			for _, p := range l.Pictures {
				out.items = append(out.items, galleryItem{rel: p.Rel, name: p.Name, key: p.Key, ok: p.OK})
			}
			if g.dir == "" || len(out.dirs)+len(out.items) > 0 {
				return out
			}
		}
		g.pop()
	}
}

// open is a tap on a folder: into it, after its password when it is locked.
// A key that is held opens it at once; the password typed last is tried
// before one is asked for.
func (g *galleryGrid) open(a *App, d library.GalleryDir) {
	if _, held := a.vault.keys[d.Path]; !d.Locked || held {
		g.enter(a, d.Path)
		return
	}
	switch {
	case g.plain || a.vault.busy != "":
	case a.vault.password != "":
		g.unlock(a, d, a.vault.password, true)
	default:
		g.askPassword(a, d)
	}
}

func (g *galleryGrid) askPassword(a *App, d library.GalleryDir) {
	a.promptLatin("gallery-pass", TC("folder", "输入密码"), "", fmt.Sprintf(T("“%s”的密码"), d.Label), 128, func(s string) {
		if s != "" {
			g.unlock(a, d, s, false)
		}
	})
}

// unlock tries a password on a locked folder, which takes seconds, and goes
// into the folder when it fits. quiet: the password was typed for another
// folder; when it does not fit this one, the user is asked.
func (g *galleryGrid) unlock(a *App, d library.GalleryDir, password string, quiet bool) {
	type opened struct {
		key  library.VaultKey
		list []library.LockedPicture
		err  error
	}
	lib, gen := a.env.Lib, a.vault.gen
	a.vault.busy = d.Path
	a.invalidate()
	a.async(func() any {
		key, err := lib.OpenLocked(d.Path, password)
		if err != nil {
			return opened{err: err}
		}
		return opened{key: key, list: lib.LockedPictures(d.Path, key)}
	}, func(res any) {
		if gen != a.vault.gen { // locked again meanwhile: nothing of the answer is kept
			return
		}
		a.vault.busy = ""
		a.invalidate()
		o, ok := res.(opened)
		switch {
		case !ok:
			a.Toast(T("这个加密文件夹无法打开"))
			return
		case o.err != nil && quiet:
			g.askPassword(a, d)
			return
		case o.err != nil:
			a.Toast(userMessage(o.err))
			return
		}
		if a.vault.keys == nil {
			a.vault.keys, a.vault.lists = map[string]library.VaultKey{}, map[string][]library.LockedPicture{}
		}
		a.vault.password, a.vault.keys[d.Path], a.vault.lists[d.Path] = password, o.key, o.list
		if parent := path.Dir(d.Path); a.galleryShown() == g && (parent == g.dir || parent == "." && g.dir == "") {
			g.enter(a, d.Path)
		}
	})
}

// relistLocked reads the lists of the open locked folders again, after the
// storage changed.
func (a *App) relistLocked() {
	lib, gen := a.env.Lib, a.vault.gen
	for dir, key := range a.vault.keys {
		a.async(func() any { return lib.LockedPictures(dir, key) }, func(res any) {
			list, ok := res.([]library.LockedPicture)
			if _, held := a.vault.keys[dir]; !ok || !held || gen != a.vault.gen {
				return
			}
			a.vault.lists[dir] = list
			a.invalidate()
		})
	}
}

// galleryImage returns the prepared copy of a picture, decoded once.
func (a *App) galleryImage(key string) *image.Gray {
	if a.env.Lib == nil {
		return nil
	}
	if img, ok := a.pictures[key]; ok {
		return img
	}
	if a.pictures == nil || len(a.pictures) >= 16 { // bounded: about two pages
		a.pictures = map[string]*image.Gray{}
	}
	img := a.env.Lib.GalleryImage(key)
	a.pictures[key] = img
	return img
}

// lockedThumb returns the small picture of a picture of an open locked
// folder, opened once and kept in memory until the folder is locked again.
func (a *App) lockedThumb(dir, rel string) *image.Gray {
	key, open := a.vault.keys[dir]
	if !open || a.env.Lib == nil {
		return nil
	}
	if img, ok := a.vault.thumbs[rel]; ok {
		return img
	}
	if a.vault.thumbs == nil || len(a.vault.thumbs) >= 16 {
		a.vault.thumbs = map[string]*image.Gray{}
	}
	img := a.env.Lib.LockedImage(rel, key, library.LockedThumb)
	a.vault.thumbs[rel] = img
	return img
}

// galleryCount says what a folder of the gallery holds.
func galleryCount(dirs, pictures int) string {
	switch {
	case dirs > 0 && pictures > 0:
		return fmt.Sprintf(T("%d 个文件夹 · %d 张图片"), dirs, pictures)
	case dirs > 0:
		return fmt.Sprintf(T("%d 个文件夹"), dirs)
	}
	return fmt.Sprintf(T("%d 张图片"), pictures)
}

// drawGalleryFolder is a folder of the gallery: sheets like a folder of a
// shelf, with the number of its pictures, and a lock on one that is locked.
func (a *App) drawGalleryFolder(c gfx.Canvas, r image.Rectangle, d library.GalleryDir) {
	front, radius, px := folderSheets(c, r)
	inner := front.Inset(px(30))
	side := max(36, px(64))
	icon := "folder"
	lines := []string{fmt.Sprintf(T("%d 张图片"), d.Count)}
	switch {
	case d.Locked && a.vault.busy == d.Path:
		icon, lines = "lock", []string{T("正在解锁…")}
	case d.Locked:
		icon, lines = "lock", append([]string{T("已加密")}, lines...)
	}
	drawIcon(c, image.Rect(inner.Min.X, inner.Min.Y, inner.Min.X+side, inner.Min.Y+side), icon, gfx.Black)
	size := max(fTiny, px(38))
	y := inner.Min.Y + side + px(36)
	for i, line := range lines {
		ink := gfx.Dark
		if i == 0 && d.Locked {
			ink = gfx.Black
		}
		c.Text(inner.Min.X, y+size, gfx.Ellipsize(line, size, inner.Dx()), size, ink)
		y += size * 3 / 2
	}
	c.RoundBox(front, radius, lineW, gfx.Black)
}

// draw lays the folders and the pictures of l out in area. empty is shown
// when the gallery holds nothing. A tap on a folder goes into it; a tap on a
// picture calls pick with the pictures of the folder and its place in them.
func (g *galleryGrid) draw(a *App, c gfx.Canvas, area image.Rectangle, id, empty string, l galleryListing, pick func(items []galleryItem, i int)) {
	g.n = len(l.dirs) + len(l.items)
	if g.n == 0 {
		if g.dir != "" {
			empty = T("这个文件夹里还没有图片。图片需要用电脑添加。")
		}
		c.Paragraph(area.Min.X, area.Min.Y+20, area.Dx(), empty, fBody, gfx.Black, 6)
		return
	}
	const gap, nameH, footer = 28, 56, 96
	cols := 4
	if a.w > a.h {
		cols = 6
	}
	cw := (area.Dx() - (cols-1)*gap) / cols
	th := cw * 4 / 3
	rows := max(1, (area.Dy()-footer+gap)/(th+nameH+gap))
	if rows*(th+nameH+gap)-gap > area.Dy()-footer { // one row that has to shrink (landscape)
		th = area.Dy() - footer - nameH
		cw2 := th * 3 / 4
		cols = max(1, (area.Dx()+gap)/(cw2+gap))
		cw = (area.Dx() - (cols-1)*gap) / cols
	}
	tw := min(cw, th*3/4)
	g.per = cols * rows
	g.page = min(g.page, g.pages()-1)
	for i := 0; i < g.per && g.page*g.per+i < g.n; i++ {
		at := g.page*g.per + i
		x := area.Min.X + (i%cols)*(cw+gap)
		y := area.Min.Y + (i/cols)*(th+nameH+gap)
		r := image.Rect(x+(cw-tw)/2, y, x+(cw-tw)/2+tw, y+th)
		cell := image.Rect(x, y, x+cw, y+th+nameH)
		name := ""
		if at < len(l.dirs) {
			d := l.dirs[at]
			a.drawGalleryFolder(c, r, d)
			name = d.Label
			a.hit(cell, id+":dir:"+d.Name, func() { g.open(a, d) })
		} else {
			n := at - len(l.dirs)
			p := l.items[n]
			img := a.galleryImage(p.key)
			if l.locked {
				img = a.lockedThumb(g.dir, p.rel)
			}
			if p.ok && img != nil {
				c.BlitScaled(img, r)
				c.RoundClip(r, radiusFor(r), gfx.White)
			} else {
				c.TextIn(r, T("无法读取"), fTiny, gfx.Dark, gfx.Center)
			}
			outline(c, r, gfx.Black)
			name = p.name
			a.hit(cell, id+":"+path.Base(p.rel), func() { pick(l.items, n) })
		}
		c.TextIn(image.Rect(x, r.Max.Y+6, x+cw, r.Max.Y+nameH-6), gfx.Ellipsize(name, fTiny, cw), fTiny, gfx.Black, gfx.Center)
	}
	a.pager(c, area.Max.Y-footer+12, id, g.page, g.pages(), func(d int) { g.pageBy(a, d) })
}

// drawGallery is the gallery page of the settings: the folders and the
// pictures, to look at them and to remove one. Pictures and folders are
// made with a computer; a locked folder asks for its password.
func (v *settingsView) drawGallery(a *App, c gfx.Canvas, y int) {
	area := a.contentRect()
	g := &v.gallery
	l := g.list(a)
	line := ""
	switch {
	case a.vault.busy != "":
		line = T("正在解锁…")
	case len(l.items) > 0:
		line = galleryCount(len(l.dirs), len(l.items)) + T(" · 点一张可以查看")
	case len(l.dirs) > 0:
		line = galleryCount(len(l.dirs), 0)
	}
	if g.dir != "" {
		const h = 72
		a.button(c, image.Rect(margin, y, margin+160, y+h), "gallery:up", T("‹ 返回"), btnNormal, func() { g.up(a) })
		right := a.w - margin
		if l.locked {
			a.button(c, image.Rect(right-160, y, right, y+h), "gallery:lock", T("锁上"), btnNormal, a.forgetGallery)
			right -= 184
		}
		if line == "" {
			line = galleryCount(0, 0)
		}
		line = core.FolderLabel(path.Base(g.dir)) + " · " + line
		c.TextIn(image.Rect(margin+184, y, right, y+h), gfx.Ellipsize(line, fSmall, right-margin-184), fSmall, gfx.Dark, gfx.Left)
		y += h + 16
	} else if line != "" {
		c.TextIn(image.Rect(margin, y, a.w-margin, y+44), line, fSmall, gfx.Dark, gfx.Left)
		y += 64
	}
	g.draw(a, c, image.Rect(margin, y, a.w-margin, area.Max.Y), "gallery", T("图库是空的。图片需要用电脑添加。"), l, func(items []galleryItem, i int) {
		a.openViewer(g.dir, items, i)
	})
}

// drawPicker is the page of a book while a cover is chosen from the gallery.
// The locked folders of the gallery are not offered.
func (v *detailView) drawPicker(a *App, c gfx.Canvas) {
	g := &v.gallery
	g.plain = true
	l := g.list(a)
	title := T("选择封面")
	if g.dir != "" {
		title = core.FolderLabel(path.Base(g.dir))
	}
	y := a.header(c, 32, gfx.Ellipsize(title, fTitle-6, a.w-2*margin-190), "picker:back", func() {
		if g.dir != "" {
			g.up(a)
			return
		}
		v.picking = false
		a.invalidate()
	})
	c.TextIn(image.Rect(margin, y, a.w-margin, y+44), gfx.Ellipsize(fmt.Sprintf(T("点一张图片，把它设为《%s》的封面"), v.card.Title), fSmall, a.w-2*margin), fSmall, gfx.Dark, gfx.Left)
	y += 64
	card := v.card
	g.draw(a, c, image.Rect(margin, y, a.w-margin, a.h-24), "picker", T("图库是空的。图片需要用电脑添加。"), l, func(items []galleryItem, i int) {
		rel := items[i].rel
		v.picking = false
		v.coverJob(a, func(lib *library.Library) error { return lib.SetCoverFromGallery(card.ID, rel) })
	})
}

// ---- looking at a picture -------------------------------------------------------------

// pictureViewer shows the pictures of one folder of the gallery, one at a
// time and as large as the screen. A picture of a locked folder is opened
// in memory, with the key of the folder, and gone when the viewer closes.
type pictureViewer struct {
	dir     string
	items   []galleryItem
	at      int
	locked  bool
	key     library.VaultKey
	img     *image.Gray // what is shown: the picture, or the one before it while the next is prepared
	loading bool
	seq     int // counts the pictures asked for: a late one is dropped
}

const viewerBar = 96 // the height of the bar below the picture

// openViewer shows the picture at of the pictures of the folder dir.
func (a *App) openViewer(dir string, items []galleryItem, at int) {
	if at < 0 || at >= len(items) {
		return
	}
	v := &pictureViewer{dir: dir, items: append([]galleryItem(nil), items...), at: at}
	v.key, v.locked = a.vault.keys[dir]
	a.viewer = v
	a.openOverlay(&overlay{id: "viewer", draw: func(c gfx.Canvas) { v.draw(a, c) }, onClose: func() {
		if a.viewer == v {
			a.viewer = nil
		}
		v.img, v.key = nil, library.VaultKey{}
		a.invalidateWith(hal.RefreshFull) // a gray picture leaves the panel
	}, onKey: func(k hal.Key) bool {
		switch k {
		case hal.KeyNext:
			v.turn(a, 1)
		case hal.KeyPrev:
			v.turn(a, -1)
		default:
			return false
		}
		return true
	}})
	v.load(a)
}

func (v *pictureViewer) area(a *App) image.Rectangle { return image.Rect(0, 0, a.w, a.h-viewerBar) }

// load prepares the picture at v.at in the background and shows it with a
// full refresh, which is what a picture in gray needs.
func (v *pictureViewer) load(a *App) {
	v.seq++
	seq, it, lib, key, locked := v.seq, v.items[v.at], a.env.Lib, v.key, v.locked
	size := v.area(a).Size()
	v.loading = true
	a.async(func() any {
		if locked {
			return lib.LockedImage(it.rel, key, library.LockedScreen)
		}
		if !it.ok {
			return nil
		}
		img, err := lib.GalleryPicture(it.rel, size.X, size.Y)
		if err != nil {
			return nil
		}
		return img
	}, func(res any) {
		if a.viewer != v || seq != v.seq {
			return
		}
		v.img, _ = res.(*image.Gray)
		v.loading = false
		a.invalidateWith(hal.RefreshFull)
	})
}

func (v *pictureViewer) turn(a *App, dir int) {
	next := v.at + dir
	if next < 0 || next >= len(v.items) {
		return
	}
	v.at = next
	a.Metrics.PageTurns++
	v.load(a)
	a.invalidate()
}

// fitInto places a picture of w x h in the middle of area, as large as fits
// and not more than twice its size.
func fitInto(area image.Rectangle, w, h int) image.Rectangle {
	if w <= 0 || h <= 0 {
		return image.Rectangle{}
	}
	k := min(float64(area.Dx())/float64(w), float64(area.Dy())/float64(h), 2)
	dw, dh := max(1, int(float64(w)*k)), max(1, int(float64(h)*k))
	x, y := area.Min.X+(area.Dx()-dw)/2, area.Min.Y+(area.Dy()-dh)/2
	return image.Rect(x, y, x+dw, y+dh)
}

func (v *pictureViewer) draw(a *App, c gfx.Canvas) {
	c.Fill(c.Rect, gfx.White)
	area := v.area(a)
	it := v.items[v.at]
	switch {
	case v.img != nil:
		b := v.img.Bounds()
		if r := fitInto(area, b.Dx(), b.Dy()); r.Size() == b.Size() {
			c.Blit(v.img, r.Min, b.Min, r)
		} else {
			c.BlitScaled(v.img, r)
		}
	case v.loading:
		c.TextIn(area, T("正在打开…"), fBody, gfx.Dark, gfx.Center)
	default:
		c.TextIn(area, T("无法读取这张图片"), fBody, gfx.Dark, gfx.Center)
	}
	mid := (area.Min.X + area.Max.X) / 2
	a.hit(image.Rect(area.Min.X, area.Min.Y, mid, area.Max.Y), "viewer:prev", func() { v.turn(a, -1) })
	a.hit(image.Rect(mid, area.Min.Y, area.Max.X, area.Max.Y), "viewer:next", func() { v.turn(a, 1) })

	bar := image.Rect(0, area.Max.Y, a.w, a.h)
	c.Fill(image.Rect(0, bar.Min.Y, a.w, bar.Min.Y+lineW), gfx.Black)
	a.hit(bar, "viewer:bar", func() {})
	by := bar.Min.Y + 14
	a.button(c, image.Rect(margin, by, margin+160, by+68), "viewer:back", T("‹ 返回"), btnNormal, func() { a.closeOverlay("viewer") })
	a.button(c, image.Rect(a.w-margin-160, by, a.w-margin, by+68), "viewer:delete", T("删除"), btnNormal, func() { v.remove(a) })
	name := it.name
	if name == "" {
		name = T("无法读取")
	}
	pos := fmt.Sprintf("%d / %d", v.at+1, len(v.items))
	text := image.Rect(margin+184, by, a.w-margin-184, by+68)
	room := text.Dx() - gfx.TextWidth(pos, fSmall) - 32
	c.TextIn(text, gfx.Ellipsize(name, fSmall, room), fSmall, gfx.Black, gfx.Left)
	c.TextIn(text, pos, fSmall, gfx.Dark, gfx.Right)
	if a.toast != "" {
		a.drawToast(c)
	}
}

// remove deletes the picture shown, after asking.
func (v *pictureViewer) remove(a *App) {
	it := v.items[v.at]
	name, message := it.name, T("删除后，已经用它做封面的书不受影响。")
	if name == "" {
		name = T("无法读取")
	}
	if v.locked {
		message = T("这张图片会从加密文件夹里删除，无法恢复。")
	}
	dir, gen := v.dir, a.vault.gen
	a.dialog("picture", gfx.Ellipsize(name, fTitle-8, 800), message, []dialogButton{
		{id: "delete", label: T("删除这张图片"), fn: func() {
			lib := a.env.Lib
			a.async(func() any { return lib.DeletePicture(it.rel) }, func(res any) {
				if err, _ := res.(error); err != nil {
					a.logError("gallery", "cannot delete picture", "error", err.Error())
					a.Toast(userMessage(err))
					return
				}
				a.libSig = "" // the folder changed: the next check compares anew
				if list, held := a.vault.lists[dir]; held && gen == a.vault.gen {
					kept := list[:0:0]
					for _, p := range list {
						if p.Rel != it.rel {
							kept = append(kept, p)
						}
					}
					a.vault.lists[dir] = kept
					delete(a.vault.thumbs, it.rel)
				}
				if a.viewer == v {
					v.drop(a, it.rel)
				}
				a.Toast(T("已删除图片"))
				a.invalidate()
			})
		}},
		{id: "cancel", label: T("取消")},
	}, nil)
}

// drop takes a picture that was deleted out of the viewer, which shows the
// next one, or closes after the last.
func (v *pictureViewer) drop(a *App, rel string) {
	for i, it := range v.items {
		if it.rel != rel {
			continue
		}
		v.items = append(v.items[:i:i], v.items[i+1:]...)
		if len(v.items) == 0 {
			a.closeOverlay("viewer")
			return
		}
		if i < v.at || v.at >= len(v.items) {
			v.at--
		}
		v.img = nil
		v.load(a)
		return
	}
}
