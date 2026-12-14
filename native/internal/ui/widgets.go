package ui

import (
	"fmt"
	"image"
	"strings"

	"readeros/internal/core"
	"readeros/internal/gfx"
	"readeros/internal/hal"
	"readeros/internal/i18n"
	"readeros/internal/library"
	"readeros/internal/pinyin"
)

// T returns interface text in the language of the settings (see i18n); TC
// is for the few words that read differently as a tab or in a row of choices.
var (
	T  = i18n.T
	TC = i18n.TC
)

// Font sizes and common metrics for the 1264x1680 panel (about 300 dpi).
const (
	fTitle = 46
	fBody  = 34
	fSmall = 28
	fTiny  = 23

	statusH = 64
	tabH    = 112
	margin  = 40
	rowH    = 96

	// The look of every control: a thin outline with rounded corners, no
	// shadow. lineW is the outline and rule thickness, corner the largest
	// corner radius.
	lineW  = 2
	corner = 24
)

// radiusFor is the corner radius of a control of this size: a quarter of its
// shorter side, up to corner.
func radiusFor(r image.Rectangle) int { return min(corner, min(r.Dx(), r.Dy())/4) }

// outline draws the thin rounded frame of a field, a row or a box.
func outline(c gfx.Canvas, r image.Rectangle, v uint8) { c.RoundBox(r, radiusFor(r), lineW, v) }

type btnStyle int

const (
	btnNormal btnStyle = iota
	btnPrimary
	btnFlat
	btnDisabled
)

func (a *App) hit(r image.Rectangle, id string, fn func()) {
	a.hits = append(a.hits, hit{r: r, id: id, fn: fn})
}

// hitDrag registers a region the finger can be dragged on (a slider): fn gets
// every position while the finger is down, and end = true with the last one.
// A plain tap arrives as one position followed by its end.
func (a *App) hitDrag(r image.Rectangle, id string, fn func(x, y int, end bool)) {
	a.hits = append(a.hits, hit{r: r, id: id, fn: func() {}, drag: fn})
}

// button draws a button and registers its hit region.
func (a *App) button(c gfx.Canvas, r image.Rectangle, id, label string, style btnStyle, fn func()) {
	fg := gfx.Black
	switch style {
	case btnPrimary:
		c.RoundFill(r, radiusFor(r), gfx.Black)
		fg = gfx.White
	case btnNormal:
		c.RoundFill(r, radiusFor(r), gfx.White)
		outline(c, r, gfx.Black)
	case btnFlat:
		c.RoundFill(r, radiusFor(r), gfx.White)
	case btnDisabled:
		c.RoundFill(r, radiusFor(r), gfx.White)
		outline(c, r, gfx.Mid)
		fg = gfx.Mid
	}
	size := fBody
	if r.Dy() < 80 {
		size = fSmall
	}
	for size > fTiny && gfx.TextWidth(label, size) > r.Dx()-20 { // narrow buttons (landscape columns) shrink the label
		size -= 3
	}
	c.TextIn(r.Inset(8), label, size, fg, gfx.Center)
	if style != btnDisabled && fn != nil {
		a.hit(r, id, fn)
	}
}

// chips draws a row of exclusive choices and returns the x after the last
// one. The labels are given in Chinese and translated here.
func (a *App) chips(c gfx.Canvas, x, y int, idPrefix string, labels, values []string, current string, pick func(string)) int {
	for i, label := range labels {
		label = TC("list", label)
		w := gfx.TextWidth(label, fSmall) + 56
		r := image.Rect(x, y, x+w, y+72)
		v := values[i]
		style := btnNormal
		if v == current {
			style = btnPrimary
		}
		a.button(c, r, idPrefix+":"+v, label, style, func() { pick(v) })
		x += w + 16
	}
	return x
}

func (a *App) header(c gfx.Canvas, y int, title string, backID string, onBack func()) int {
	if onBack != nil {
		a.button(c, image.Rect(margin, y, margin+160, y+80), backID, T("‹ 返回"), btnNormal, onBack)
		c.TextIn(image.Rect(margin+190, y, a.w-margin, y+80), title, fTitle-6, gfx.Black, gfx.Left)
	} else {
		c.TextIn(image.Rect(margin, y, a.w-margin, y+80), title, fTitle, gfx.Black, gfx.Left)
	}
	c.Fill(image.Rect(margin, y+96, a.w-margin, y+96+lineW), gfx.Black)
	return y + 120
}

// ---- status and tab bars ------------------------------------------------------------

func (a *App) drawStatusBar(c gfx.Canvas) {
	r := image.Rect(0, 0, a.w, statusH)
	c.Fill(r, gfx.White)
	c.Fill(image.Rect(0, statusH-lineW, a.w, statusH), gfx.Black)
	c.TextIn(image.Rect(margin, 0, 300, statusH-2), a.clock, fSmall, gfx.Black, gfx.Left)
	right := a.w - margin
	if a.hwErr != "" {
		c.TextIn(image.Rect(right-520, 0, right, statusH-2), T("硬件服务未连接"), fSmall, gfx.Black, gfx.Right)
		return
	}
	// battery: outline with a fill proportional to the charge
	bw, bh := 58, 28
	by := (statusH - bh) / 2
	br := image.Rect(right-bw, by, right, by+bh)
	c.RoundBox(br, 7, lineW, gfx.Black)
	c.RoundFill(image.Rect(br.Max.X+1, by+8, br.Max.X+5, by+bh-8), 2, gfx.Black)
	fill := (bw - 10) * a.hw.Battery.Percent / 100
	c.RoundFill(image.Rect(br.Min.X+5, by+5, br.Min.X+5+fill, by+bh-5), 3, gfx.Black)
	label := fmt.Sprintf("%d%%", a.hw.Battery.Percent)
	if a.hw.Battery.Charging {
		label = T("充电 ") + label
	}
	tw := gfx.TextWidth(label, fSmall)
	c.Text(br.Min.X-16-tw, statusH/2+10, label, fSmall, gfx.Black)
	wifi := T("Wi-Fi 关")
	switch a.hw.Wifi.State {
	case "connected":
		wifi = "Wi-Fi " + gfx.Ellipsize(a.hw.Wifi.SSID, fSmall, 260)
	case "connecting":
		wifi = T("Wi-Fi 连接中")
	case "disconnected":
		wifi = T("Wi-Fi 未连接")
	}
	ww := gfx.TextWidth(wifi, fSmall)
	c.Text(br.Min.X-16-tw-40-ww, statusH/2+10, wifi, fSmall, gfx.Black)
}

var tabLabels = map[string]string{core.ViewLibrary: "书架", core.ViewSearch: "搜索", core.ViewNotes: "笔记", core.ViewSettings: "设置"}

func (a *App) drawTabBar(c gfx.Canvas) {
	y := a.h - tabH
	c.Fill(image.Rect(0, y, a.w, a.h), gfx.White)
	c.Fill(image.Rect(0, y, a.w, y+lineW), gfx.Black)
	w := a.w / len(core.Tabs)
	for i, tab := range core.Tabs {
		r := image.Rect(i*w, y+3, (i+1)*w, a.h)
		if tab == a.nav.View {
			sel := image.Rect(r.Min.X+24, r.Min.Y+14, r.Max.X-24, r.Max.Y-14)
			c.RoundFill(sel, radiusFor(sel), gfx.Black)
			c.TextIn(r, TC("tab", tabLabels[tab]), fBody, gfx.White, gfx.Center)
		} else {
			c.TextIn(r, TC("tab", tabLabels[tab]), fBody, gfx.Black, gfx.Center)
		}
		a.hit(r, "tab:"+tab, func() { a.dispatch(core.NavEvent{Type: core.EvTab, Tab: tab}) })
	}
}

// contentRect is the area between the status bar and the tab bar.
func (a *App) contentRect() image.Rectangle {
	return image.Rect(0, statusH, a.w, a.h-tabH)
}

func (a *App) drawToast(c gfx.Canvas) {
	lines := gfx.Wrap(a.toast, fSmall, a.w-4*margin, 3)
	h := len(lines)*42 + 36
	bottom := a.h - 40
	if a.statusBarVisible() {
		bottom = a.h - tabH - 24
	}
	r := image.Rect(margin, bottom-h, a.w-margin, bottom)
	c.RoundFill(r, corner, gfx.Black)
	for i, l := range lines {
		c.TextIn(image.Rect(r.Min.X+24, r.Min.Y+18+i*42, r.Max.X-24, r.Min.Y+18+(i+1)*42), l, fSmall, gfx.White, gfx.Center)
	}
}

// Toast shows a transient message; the next tap dismisses it.
func (a *App) Toast(msg string) {
	a.toast = msg
	a.invalidate()
}

// ---- dialogs ----------------------------------------------------------------------------

type dialogButton struct {
	id, label string
	primary   bool
	fn        func()
}

// dialog opens a modal box with a title, a message and buttons. Buttons close
// the dialog before running their action; tapping outside closes it too.
func (a *App) dialog(id, title, message string, buttons []dialogButton, onClose func()) {
	if onClose == nil {
		onClose = func() {}
	}
	a.openOverlay(&overlay{id: id, onClose: onClose, draw: func(c gfx.Canvas) {
		bw := min(a.w-2*margin, 1000)
		lines := gfx.Wrap(message, fBody, bw-96, 12)
		if message == "" {
			lines = nil
		}
		vertical := len(buttons) > 2
		btnArea := 104
		if vertical {
			btnArea = len(buttons) * 104
		}
		bh := 60 + 70 + len(lines)*52 + 36 + btnArea + 40
		x0, y0 := (a.w-bw)/2, (a.h-bh)/2
		r := image.Rect(x0, y0, x0+bw, y0+bh)
		a.hit(c.Rect, id+":outside", func() { a.closeOverlay(id) })
		drawPanel(c, r)
		a.hit(r, id+":box", func() {})
		c.TextIn(image.Rect(x0+48, y0+36, x0+bw-48, y0+36+70), title, fTitle-8, gfx.Black, gfx.Left)
		y := y0 + 36 + 70 + 16
		for _, l := range lines {
			c.Text(x0+48, y+fBody, l, fBody, gfx.Black)
			y += 52
		}
		y = r.Max.Y - 40 - btnArea + 16
		press := func(b dialogButton) func() {
			return func() {
				a.closeOverlay(id)
				if b.fn != nil {
					b.fn()
				}
			}
		}
		style := func(b dialogButton) btnStyle {
			if b.primary {
				return btnPrimary
			}
			return btnNormal
		}
		if vertical {
			for _, b := range buttons {
				a.button(c, image.Rect(x0+48, y, x0+bw-48, y+88), id+":"+b.id, b.label, style(b), press(b))
				y += 104
			}
		} else {
			n := len(buttons)
			w := (bw - 96 - (n-1)*24) / max(1, n)
			for i, b := range buttons {
				bx := x0 + 48 + i*(w+24)
				a.button(c, image.Rect(bx, y, bx+w, y+88), id+":"+b.id, b.label, style(b), press(b))
			}
		}
	}})
}

// drawPanel draws the box of a dialog: white, with a clear margin around its
// thin rounded outline so that it stands off the page behind it.
func drawPanel(c gfx.Canvas, r image.Rectangle) {
	const radius = 32
	c.RoundFill(r.Inset(-8), radius+8, gfx.White)
	c.RoundBox(r, radius, lineW, gfx.Black)
}

func (a *App) message(id, title, text string) {
	a.dialog(id, title, text, []dialogButton{{id: "ok", label: T("好"), primary: true}}, nil)
}

func (a *App) confirm(id, title, text, yes string, fn func()) {
	a.dialog(id, title, text, []dialogButton{{id: "cancel", label: T("取消")}, {id: "ok", label: yes, primary: true, fn: fn}}, nil)
}

// ---- on-screen keyboard and text prompt ---------------------------------------------------

var (
	kbLetters = []string{"qwertyuiop", "asdfghjkl", "zxcvbnm"}
	kbSymbols = []string{"1234567890", "-/:;()@\"'!", "#+=_&%?*~"}
	// the symbols of the Chinese mode
	kbSymbolsZh = []string{"1234567890", "、；：？！（）“”…", "《》—·-/@#~"}
)

type promptState struct {
	title   string
	value   []rune
	max     int
	shift   bool
	symbols bool
	numeric bool
	latin   bool // letters stay letters: passwords
	hint    string
	submit  func(string)
	// Chinese mode: the pinyin typed and not yet turned into characters,
	// where the row of candidates starts, and where it started before
	code     string
	candOff  int
	candPrev []int
}

// prompt opens a text field with the on-screen keyboard. The keyboard types
// Latin letters and, after its "中" key, Chinese by pinyin (see drawPrompt).
func (a *App) prompt(id, title, initial, hint string, maxLen int, numeric bool, submit func(string)) {
	a.openPrompt(id, &promptState{title: title, value: []rune(initial), max: maxLen, numeric: numeric, hint: hint, submit: submit, symbols: numeric})
}

// promptLatin is prompt without the Chinese mode, for passwords.
func (a *App) promptLatin(id, title, initial, hint string, maxLen int, submit func(string)) {
	a.openPrompt(id, &promptState{title: title, value: []rune(initial), max: maxLen, latin: true, hint: hint, submit: submit})
}

func (a *App) openPrompt(id string, st *promptState) {
	a.openOverlay(&overlay{id: id, onClose: func() {}, draw: func(c gfx.Canvas) { a.drawPrompt(c, id, st) }})
}

// drawPrompt draws the field and the keyboard.
//
// In Chinese mode the letter keys spell pinyin into a row above the keys,
// which shows what the letters can stand for, most used first: a tap on a
// candidate (or the space key, for the first one) puts it into the field.
// A candidate may take only the beginning of the letters; the rest stays to
// be chosen next. The mode is remembered in the settings.
func (a *App) drawPrompt(c gfx.Canvas, id string, st *promptState) {
	keyH := 104
	if a.h < 1400 {
		keyH = 88
	}
	chinese := a.settings.KeyboardChinese && !st.numeric && !st.latin
	candH := 0
	if chinese {
		candH = 98
	}
	kbH := 4*keyH + 5*10
	panelH := kbH + 236 + candH
	top := a.h - panelH
	a.hit(c.Rect, id+":outside", func() { a.closeOverlay(id) })
	panel := image.Rect(0, top, a.w, a.h)
	c.Fill(panel, gfx.White)
	c.Fill(image.Rect(0, top, a.w, top+lineW), gfx.Black)
	a.hit(panel, id+":panel", func() {})
	c.TextIn(image.Rect(margin, top+14, a.w-margin, top+64), st.title, fSmall, gfx.Black, gfx.Left)
	field := image.Rect(margin, top+72, a.w-margin, top+72+92)
	outline(c, field, gfx.Black)
	text := string(st.value)
	if text == "" {
		c.TextIn(field.Inset(20), st.hint, fBody, gfx.Mid, gfx.Left)
	} else {
		// keep the end of long input visible
		shown := []rune(text)
		for gfx.TextWidth(string(shown), fBody) > field.Dx()-60 && len(shown) > 1 {
			shown = shown[1:]
		}
		w := c.Text(field.Min.X+20, field.Min.Y+62, string(shown), fBody, gfx.Black)
		c.Fill(image.Rect(field.Min.X+24+w, field.Min.Y+18, field.Min.X+27+w, field.Max.Y-18), gfx.Black) // caret
	}
	typed := func() { a.invalidateWith(hal.RefreshFast) }
	add := func(s string) {
		if len(st.value)+len([]rune(s)) <= st.max {
			st.value = append(st.value, []rune(s)...)
		}
	}
	var cands []pinyin.Candidate
	if !chinese {
		st.code = ""
	} else if st.code != "" {
		cands = pinyin.Candidates(st.code, 240)
	}
	spell := func(code string) {
		st.code, st.candOff, st.candPrev = code, 0, nil
	}
	take := func(cd pinyin.Candidate) {
		add(cd.Text)
		spell(st.code[cd.Used:])
	}
	// settle ends the pinyin in waiting before something else is typed: with
	// the first candidates, or as the letters themselves.
	settle := func(best bool) {
		for best && st.code != "" {
			first := pinyin.Candidates(st.code, 1)
			if len(first) == 0 {
				break
			}
			take(first[0])
		}
		add(st.code)
		spell("")
	}
	insert := func(s string) func() {
		return func() {
			settle(true)
			add(s)
			st.shift = false // shift applies to one letter
			typed()
		}
	}
	letter := func(s string) func() {
		if !chinese || st.symbols || st.shift {
			return insert(s)
		}
		return func() {
			if len(st.code) < pinyin.MaxCode {
				spell(st.code + s)
			}
			typed()
		}
	}
	y := top + 180
	if chinese {
		row := image.Rect(20, y, a.w-20, y+candH-14)
		c.Fill(image.Rect(row.Min.X, row.Max.Y+2, row.Max.X, row.Max.Y+2+lineW), gfx.Black)
		if st.code == "" {
			c.TextIn(image.Rect(row.Min.X+8, row.Min.Y, row.Max.X, row.Max.Y), T("中文：用字母键输入拼音"), fSmall, gfx.Mid, gfx.Left)
		} else {
			x := row.Min.X + 8
			x += c.Text(x, row.Min.Y+56, st.code, fSmall, gfx.Black) + 20
			c.Fill(image.Rect(x, row.Min.Y+16, x+lineW, row.Max.Y-16), gfx.Black)
			x += 12
			const pagerW = 76
			limit := row.Max.X - 2*(pagerW+8)
			if st.candOff >= len(cands) {
				st.candOff, st.candPrev = 0, nil
			}
			end := st.candOff
			for i := st.candOff; i < len(cands); i++ {
				cd := cands[i]
				w := max(pagerW, gfx.TextWidth(cd.Text, fBody)+40)
				if x+w > limit && i > st.candOff {
					break
				}
				a.button(c, image.Rect(x, row.Min.Y, x+w, row.Max.Y), fmt.Sprintf("%s:cand:%d", id, i-st.candOff), cd.Text, btnFlat, func() { take(cd); typed() })
				x += w + 4
				end = i + 1
			}
			prev, next := btnNormal, btnNormal
			if st.candOff == 0 {
				prev = btnDisabled
			}
			if end >= len(cands) {
				next = btnDisabled
			}
			if prev != btnDisabled || next != btnDisabled {
				off := st.candOff
				a.iconButton(c, image.Rect(row.Max.X-2*pagerW-8, row.Min.Y+4, row.Max.X-pagerW-8, row.Max.Y-4), id+":cand:prev", "back", prev, func() {
					if n := len(st.candPrev); n > 0 {
						st.candOff, st.candPrev = st.candPrev[n-1], st.candPrev[:n-1]
					}
					typed()
				})
				a.iconButton(c, image.Rect(row.Max.X-pagerW, row.Min.Y+4, row.Max.X, row.Max.Y-4), id+":cand:next", "forward", next, func() {
					st.candPrev, st.candOff = append(st.candPrev, off), end
					typed()
				})
			}
		}
		y += candH
	}
	rows := kbLetters
	if st.symbols {
		rows = kbSymbols
		if chinese {
			rows = kbSymbolsZh
		}
	}
	keyW := (a.w - 2*20 - 9*8) / 10
	for ri, row := range rows {
		runes := []rune(row)
		kw := keyW
		rowW := len(runes)*keyW + (len(runes)-1)*8
		x := (a.w - rowW) / 2
		if ri == 2 {
			x = 20 + keyW + keyW/2 + 8
		}
		if ri == 2 && st.symbols {
			// no shift key on this row: its keys share the room up to the delete key
			x = 20
			kw = (a.w - 20 - keyW - keyW/2 - 8 - x - (len(runes)-1)*8) / len(runes)
		}
		if ri == 2 && !st.symbols {
			label := T("大写")
			style := btnNormal
			if st.shift {
				style = btnPrimary
			}
			a.button(c, image.Rect(20, y, 20+keyW+keyW/2, y+keyH), id+":key:shift", label, style, func() { st.shift = !st.shift; typed() })
		}
		for _, ch := range runes {
			s := string(ch)
			if st.shift && !st.symbols {
				s = strings.ToUpper(s)
			}
			if st.numeric && (ch < '0' || ch > '9') {
				x += kw + 8
				continue
			}
			a.button(c, image.Rect(x, y, x+kw, y+keyH), id+":key:"+s, s, btnNormal, letter(s))
			x += kw + 8
		}
		if ri == 2 {
			a.button(c, image.Rect(a.w-20-keyW-keyW/2, y, a.w-20, y+keyH), id+":key:backspace", T("删除"), btnNormal, func() {
				if n := len(st.code); n > 0 { // the pinyin in waiting goes first
					spell(st.code[:n-1])
				} else if n := len(st.value); n > 0 {
					st.value = st.value[:n-1]
				}
				typed()
			})
		}
		y += keyH + 10
	}
	// bottom row
	x := 20
	wide := keyW*2 + 8
	if !st.numeric {
		label := "123"
		if st.symbols {
			label = "ABC"
		}
		modeW := wide
		if !st.latin {
			modeW = keyW // room for the language key
		}
		a.button(c, image.Rect(x, y, x+modeW, y+keyH), id+":key:mode", label, btnNormal, func() { st.symbols = !st.symbols; typed() })
		x += modeW + 8
		if !st.latin {
			style := btnNormal
			if chinese {
				style = btnPrimary
			}
			a.button(c, image.Rect(x, y, x+keyW, y+keyH), id+":key:chinese", TC("key", "中"), style, func() {
				settle(false)
				a.settings.KeyboardChinese = !a.settings.KeyboardChinese
				a.saveSettings()
				st.shift, st.symbols = false, false
				a.invalidate() // the panel changes its height
			})
			x += keyW + 8
		}
		comma, stop := ",", "."
		if chinese {
			comma, stop = "，", "。"
		}
		a.button(c, image.Rect(x, y, x+keyW, y+keyH), id+":key:"+comma, comma, btnNormal, insert(comma))
		x += keyW + 8
		spaceW := a.w - 20 - x - (keyW + 8) - 2*(wide+8)
		a.button(c, image.Rect(x, y, x+spaceW, y+keyH), id+":key:space", T("空格"), btnNormal, func() {
			switch {
			case st.code == "":
				add(" ")
			case len(cands) > 0: // the first candidate
				take(cands[0])
			default:
				settle(false)
			}
			st.shift = false
			typed()
		})
		x += spaceW + 8
		a.button(c, image.Rect(x, y, x+keyW, y+keyH), id+":key:"+stop, stop, btnNormal, insert(stop))
		x += keyW + 8
	} else {
		x = a.w - 20 - 2*wide - 8
	}
	a.button(c, image.Rect(x, y, x+wide, y+keyH), id+":key:hide", T("收起"), btnNormal, func() { a.closeOverlay(id) })
	x += wide + 8
	a.button(c, image.Rect(x, y, a.w-20, y+keyH), id+":key:submit", T("完成"), btnPrimary, func() {
		settle(false) // letters not turned into characters are kept as letters
		v := string(st.value)
		a.closeOverlay(id)
		st.submit(v)
	})
}

// ---- covers -------------------------------------------------------------------------------

// drawCover paints a book cover into r: either the cached page image or one
// of the generated designs.
func (a *App) drawCover(c gfx.Canvas, r image.Rectangle, card library.Card) {
	c.Fill(r, gfx.White)
	scale := float64(r.Dx()) / 360
	px := func(v int) int { return int(float64(v) * scale) }
	// The cover is drawn square and then rounded off: like a book, a little.
	frame := func() {
		radius := max(6, px(14))
		c.RoundClip(r, radius, gfx.White)
		c.RoundBox(r, radius, lineW, gfx.Black)
	}
	if card.Cover.Kind != "default" {
		if img := a.coverImage(card); img != nil {
			c.BlitScaled(img, r.Inset(lineW))
			frame()
			return
		}
	}
	titleSize := max(20, px(34))
	inner := r.Inset(px(26))
	style := card.Cover.Style % len(library.CoverStyles)
	titleTop := r.Min.Y + px(120)
	titleColor := gfx.Black
	switch style {
	case 0: // frame
		c.RoundBox(r.Inset(px(14)), max(4, px(8)), lineW, gfx.Black)
	case 1: // band
		band := image.Rect(r.Min.X, r.Min.Y+px(70), r.Max.X, r.Min.Y+px(270))
		c.Fill(band, gfx.Black)
		titleTop, titleColor = band.Min.Y+px(30), gfx.White
	case 2: // grid
		for x := r.Min.X; x < r.Max.X; x += max(8, px(30)) {
			c.Fill(image.Rect(x, r.Min.Y, x+1, r.Max.Y), gfx.Light)
		}
		for y := r.Min.Y; y < r.Max.Y; y += max(8, px(30)) {
			c.Fill(image.Rect(r.Min.X, y, r.Max.X, y+1), gfx.Light)
		}
		box := image.Rect(inner.Min.X, r.Min.Y+px(100), inner.Max.X, r.Min.Y+px(290))
		c.RoundFill(box, max(4, px(10)), gfx.White)
		c.RoundBox(box, max(4, px(10)), lineW, gfx.Black)
		titleTop = box.Min.Y + px(20)
		inner = box.Inset(px(14))
	case 3: // stripes
		top := image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+px(100))
		for i := -top.Dy(); i < top.Dx(); i += max(6, px(22)) {
			for t := 0; t < top.Dy(); t++ {
				x := top.Min.X + i + t
				c.Fill(image.Rect(x, top.Min.Y+t, x+max(2, px(8)), top.Min.Y+t+1).Intersect(top), gfx.Black)
			}
		}
		c.Fill(image.Rect(r.Min.X, top.Max.Y, r.Max.X, top.Max.Y+lineW), gfx.Black)
		titleTop = top.Max.Y + px(34)
	}
	y := titleTop
	for _, line := range gfx.Wrap(card.Title, titleSize, inner.Dx(), 3) {
		c.Text(inner.Min.X, y+titleSize, line, titleSize, titleColor)
		y += titleSize * 4 / 3
	}
	if card.Author != "" {
		c.TextIn(image.Rect(inner.Min.X, r.Max.Y-px(120), inner.Max.X, r.Max.Y-px(80)), card.Author, max(16, px(24)), gfx.Black, gfx.Left)
	}
	switch card.Type {
	case core.TypeScore: // a small staff marks piano scores
		for i := 0; i < 5; i++ {
			yy := r.Max.Y - px(66) + i*max(3, px(8))
			c.Fill(image.Rect(inner.Min.X, yy, inner.Max.X, yy+max(1, px(2))), gfx.Black)
		}
	case core.TypeCopybook: // a practice square marks copybooks
		sq := image.Rect(inner.Min.X, r.Max.Y-px(76), inner.Min.X+px(48), r.Max.Y-px(28))
		c.Box(sq, max(1, px(2)), gfx.Black)
		c.Fill(image.Rect(sq.Min.X, (sq.Min.Y+sq.Max.Y)/2, sq.Max.X, (sq.Min.Y+sq.Max.Y)/2+1), gfx.Mid)
		c.Fill(image.Rect((sq.Min.X+sq.Max.X)/2, sq.Min.Y, (sq.Min.X+sq.Max.X)/2+1, sq.Max.Y), gfx.Mid)
	case core.TypeDrawing: // a few strokes of hatching mark drawings
		x0, y0, s := float64(inner.Min.X), float64(r.Max.Y-px(76)), float64(px(48))
		for i := 0; i < 4; i++ {
			d := s * float64(i) / 3
			c.Line(x0+d*0.6, y0+s, x0+d*0.6+s*0.4, y0, max(1.5, float64(px(2))), gfx.Black)
		}
	case core.TypeGo: // a corner of a board with two stones marks game records
		g, x0, y0 := max(6, px(16)), inner.Min.X+max(2, px(4)), r.Max.Y-px(78)
		for i := 0; i < 4; i++ {
			c.Fill(image.Rect(x0+i*g, y0, x0+i*g+max(1, px(2)), y0+3*g+max(1, px(2))), gfx.Black)
			c.Fill(image.Rect(x0, y0+i*g, x0+3*g+max(1, px(2)), y0+i*g+max(1, px(2))), gfx.Black)
		}
		c.Disc(float64(x0+g)+0.5, float64(y0+g)+0.5, float64(g)*0.46, gfx.Black)
		c.Disc(float64(x0+2*g)+0.5, float64(y0+2*g)+0.5, float64(g)*0.46, gfx.Black)
		c.Disc(float64(x0+2*g)+0.5, float64(y0+2*g)+0.5, float64(g)*0.46-max(1.5, float64(px(2))), gfx.White)
	default:
		c.TextIn(image.Rect(inner.Min.X, r.Max.Y-px(70), inner.Max.X, r.Max.Y-px(34)), "PDF", max(14, px(20)), gfx.Dark, gfx.Left)
	}
	frame()
}

// coverImage returns the cover picture of a book (a page, or a picture from
// the Covers folder), or nil when it has none. The decoded pictures are kept:
// a library page shows nine of them on every frame.
func (a *App) coverImage(card library.Card) *image.Gray {
	if a.env.Lib == nil {
		return nil
	}
	key := fmt.Sprintf("%s/%d", card.ID, card.Cover.Rev)
	if img, ok := a.covers[key]; ok {
		return img
	}
	if a.covers == nil || len(a.covers) >= 20 { // bounded: about two library pages
		a.covers = map[string]*image.Gray{}
	}
	img := a.env.Lib.CoverImage(card.ID)
	a.covers[key] = img // nil too: a missing picture is not looked for again
	return img
}

// ---- sleep and recovery screens ---------------------------------------------------------------

// drawSleep is the picture that stays on the panel while the device sleeps:
// the logo page of the power-off screen, with a small padlock at the top so
// that a sleeping (locked) device can be told from one that is off.
func (a *App) drawSleep(c gfx.Canvas) {
	a.drawLogoPage(c)
	drawPadlock(c, a.w/2, sleepLockY)
}

// sleepLockY is the vertical centre of the padlock on the sleep screen.
const sleepLockY = 120

// drawPadlock draws a closed padlock, 40 pixels wide, centred on (cx, cy).
func drawPadlock(c gfx.Canvas, cx, cy int) {
	const (
		bodyW, bodyH = 40, 30
		shackleR     = 13 // outer radius
		shackleT     = 5  // thickness
	)
	top := cy - (bodyH+shackleR)/2 + shackleR // upper edge of the body
	// shackle: a ring whose lower half disappears behind the body
	fx, fy := float64(cx), float64(top)
	c.Disc(fx, fy, shackleR, gfx.Black)
	c.Disc(fx, fy, shackleR-shackleT, gfx.White)
	c.Fill(image.Rect(cx-shackleR, top, cx-shackleR+shackleT, top+4), gfx.Black)
	c.Fill(image.Rect(cx+shackleR-shackleT, top, cx+shackleR, top+4), gfx.Black)
	c.Fill(image.Rect(cx-bodyW/2, top+2, cx+bodyW/2, top+2+bodyH), gfx.Black)
	// keyhole
	c.Disc(fx, float64(top+2+bodyH/2-2), 4, gfx.White)
	c.Fill(image.Rect(cx-2, top+2+bodyH/2-2, cx+2, top+2+bodyH/2+7), gfx.White)
}

// drawRecovery is the minimal recovery screen. It only needs the display,
// the input and the system actions: no library, no PDF engine.
func (a *App) drawRecovery(c gfx.Canvas) {
	y := a.header(c, 48, T("ReaderOS 恢复模式"), "", nil)
	reason := a.env.RecoveryReason
	if reason == "" {
		reason = T("你已从设置进入恢复模式。阅读数据不会被修改。")
	}
	y = c.Paragraph(margin, y, a.w-2*margin, reason, fBody, gfx.Black, 6) + 20
	if a.env.SSHInfo != nil {
		y = c.Paragraph(margin, y, a.w-2*margin, a.env.SSHInfo(a.hw), fSmall, gfx.Black, 4) + 20
	}
	c.TextIn(image.Rect(margin, y, a.w-margin, y+44), T("版本 ")+a.env.Version, fSmall, gfx.Dark, gfx.Left)
	y += 70
	act := func(id, label, confirmText, action string) {
		a.button(c, image.Rect(margin, y, a.w-margin, y+rowH), "recovery:"+id, label, btnNormal, func() {
			a.confirm("confirm-"+id, label, confirmText, T("确定"), func() { a.systemAction(action) })
		})
		y += rowH + 20
	}
	if !a.env.RecoveryOnly {
		a.button(c, image.Rect(margin, y, a.w-margin, y+rowH), "recovery:return", T("返回 ReaderOS 书架"), btnPrimary, func() {
			a.dispatch(core.NavEvent{Type: core.EvBoot})
		})
		y += rowH + 20
	}
	act("restart-ui", T("重新启动 ReaderOS 界面"), T("界面服务将重新启动。"), "restart-ui")
	act("rollback", T("回滚到上一个版本"), T("将切换回上一个已安装的版本并重新启动界面。阅读数据不受影响。"), "rollback")
	act("stock", T("回到设备原厂系统"), T("ReaderOS 将停止，并且不再在开机时启动，设备回到原厂界面。阅读数据不受影响。之后可以用 readeros recovery enable 重新启用。"), "stock")
	if a.env.SystemAction != nil {
		act("rescue", T("救援模式：打开 Wi-Fi 上的 SSH"), T("将打开 Wi-Fi，并允许已登记的密钥从 Wi-Fi 登录 SSH，直到下次重启。平时只有 USB 网络可以登录。"), "rescue")
	}
	act("reboot", T("重新启动设备"), T("设备将重新启动。"), "reboot")
	act("shutdown", T("关机"), T("设备将关机。"), "shutdown")
	c.Paragraph(margin, y+10, a.w-2*margin, T("也可以通过 root SSH 登录后运行 readeros status / readeros recovery。"), fSmall, gfx.Dark, 3)
}

func (a *App) systemAction(action string) {
	a.logInfo("system", "system action requested", "action", action)
	if action == "reboot" || action == "shutdown" {
		a.powerOff(action)
		return
	}
	a.async(func() any {
		if a.env.SystemAction == nil {
			return fmt.Errorf("%s", T("此环境不支持该操作"))
		}
		return a.env.SystemAction(action)
	}, func(res any) {
		if err, _ := res.(error); err != nil {
			a.logError("system", "system action failed", "action", action, "error", err.Error())
			a.message("action-failed", T("操作失败"), err.Error())
			return
		}
		if action == "rescue" {
			a.refreshHardwareAsync()
			a.message("rescue-on", T("救援模式已打开"), T("Wi-Fi 已打开。连上网络后，这里会显示可用于 SSH 的地址。"))
			return
		}
		a.Toast(T("已执行：") + action)
	})
}
