package ui

import (
	"fmt"
	"image"
	"math"
	"strconv"
	"strings"

	"readeros/internal/core"
	"readeros/internal/gfx"
	"readeros/internal/hal"
	"readeros/internal/library"
)

// goView shows a game record of Go (an SGF file): the board after a number
// of moves, the players, and the comment of the move. The page keys, a swipe
// and a tap on the left or right half of the board step through the game;
// the buttons jump. Only the main line of the record is shown.
//
// A step changes a stone or two, so it is shown with the fast update (the
// board is black and white anyway); the text beside the board gets its gray
// levels back when the user stops (see App.shownFast).
type goView struct {
	open    bool
	card    library.Card
	game    *core.GoGame
	step    int // 0 = before the first move
	board   core.GoBoard
	numbers bool // the stones show the number of their move
	fast    int  // fast updates since the last full refresh
	saved   int  // the step that was last written to the reading state

	spanR int   // the radius the spans are for
	spans []int // half the width of a stone on each of its rows
}

// goFullEvery is the number of single steps between two full refreshes:
// captured stones leave a shadow that only a full refresh clears.
const goFullEvery = 40

func (a *App) isGoRecord(id string) bool {
	if a.env.Lib == nil {
		return false
	}
	card, err := a.env.Lib.Card(id)
	return err == nil && core.IsSGFName(card.File)
}

func (v *goView) enter(a *App) {
	lib := a.env.Lib
	card, err := lib.Card(a.nav.Params.BookID)
	if err != nil {
		a.fail("go", err)
		return
	}
	game, err := lib.GoGame(card.ID)
	if err != nil {
		a.fail("go", err)
		return
	}
	if f := a.lib.opened; f.ID == card.ID && a.nav.Params.Direct {
		card.Title = f.Label // the name it has in the list it was opened from
	}
	*v = goView{open: true, card: card, game: game, numbers: a.settings.GoNumbers}
	p := a.nav.Params
	step := card.State.Page - 1
	switch {
	case p.Restart:
		step = 0
	case p.Page > 0:
		step = p.Page - 1
	}
	v.step = min(max(0, step), game.Steps())
	v.saved = v.step
	v.board = game.Position(v.step)
	id := card.ID
	a.bg("reading state", func() error {
		_, err := lib.PatchState(id, library.StatePatch{Opened: true})
		return err
	})
}

func (v *goView) close(a *App) {
	if !v.open {
		return
	}
	v.persist(a)
	*v = goView{}
}

// persist writes the position to the reading state: "page" n+1 is the board
// after n steps.
func (v *goView) persist(a *App) {
	if !v.open || a.env.Lib == nil {
		return
	}
	lib, id := a.env.Lib, v.card.ID
	page, pages := v.step+1, v.game.Steps()+1
	pct := core.ProgressPercent(core.Position{Page: page}, pages, 1)
	v.saved = v.step
	a.bg("game position", func() error {
		_, err := lib.PatchState(id, library.StatePatch{Page: &page, Percent: &pct})
		return err
	})
}

// goTo shows the board after step steps.
func (v *goView) goTo(a *App, step int, mode hal.RefreshMode) {
	step = min(max(0, step), v.game.Steps())
	if !v.open || step == v.step {
		return
	}
	a.Metrics.PageTurns++
	v.step = step
	v.board = v.game.Position(step)
	if mode == hal.RefreshFast {
		if v.fast++; v.fast >= goFullEvery {
			mode = hal.RefreshFull
		}
	}
	if mode == hal.RefreshFull {
		v.fast = 0
	}
	a.invalidateWith(mode)
	if d := v.step - v.saved; d >= 20 || d <= -20 {
		v.persist(a)
	}
}

// turn steps one move forward (dir +1) or back: the page keys and swipes.
func (v *goView) turn(a *App, dir int) {
	switch step := v.step + dir; {
	case !v.open:
	case step < 0:
		a.Toast(T("已经是开局"))
	case step > v.game.Steps():
		a.Toast(T("已经是最后一手"))
	default:
		v.goTo(a, step, hal.RefreshFast)
	}
}

func (v *goView) gotoPrompt(a *App) {
	total := v.game.Steps()
	a.openJump(jumpSpec{id: "jump", cur: v.step, lo: 0, hi: total, promptI: "goto-move",
		ask:   fmt.Sprintf(T("跳到第几手（0 - %d）"), total),
		label: func(n int) string { return fmt.Sprintf(T("第 %d / %d 手"), n, total) },
		jump:  func(n int) { v.goTo(a, n, hal.RefreshFull) }})
}

// ---- drawing --------------------------------------------------------------------------

const (
	goEdge  = 24 // distance from the edge of the screen
	goBtn   = 96 // height of the buttons
	goLabel = 30 // room for the coordinates beside the board
)

// goColumns are the letters of the columns: there is no "I".
const goColumns = "ABCDEFGHJKLMNOPQRST"

func (v *goView) draw(a *App, c gfx.Canvas) {
	if !v.open || v.game == nil {
		return
	}
	if a.w > a.h { // landscape: the board on the left, everything else beside it
		side := a.h - 2*goEdge
		board := image.Rect(goEdge, goEdge, goEdge+side, goEdge+side)
		col := image.Rect(board.Max.X+goEdge, goEdge, a.w-goEdge, a.h-goEdge)
		v.drawHead(a, c, image.Rect(col.Min.X, col.Min.Y, col.Max.X, col.Min.Y+196), true)
		ctl := image.Rect(col.Min.X, col.Max.Y-2*goBtn-12, col.Max.X, col.Max.Y)
		v.drawBoard(a, c, board)
		v.drawInfo(a, c, image.Rect(col.Min.X, col.Min.Y+212, col.Max.X, ctl.Min.Y-16), true)
		v.drawControls(a, c, ctl, 4)
		return
	}
	head := image.Rect(goEdge, 20, a.w-goEdge, 20+88)
	ctl := image.Rect(goEdge, a.h-20-goBtn, a.w-goEdge, a.h-20)
	side := min(a.w-2*goEdge, ctl.Min.Y-head.Max.Y-12-250-12)
	board := image.Rect((a.w-side)/2, head.Max.Y+12, (a.w-side)/2+side, head.Max.Y+12+side)
	v.drawHead(a, c, head, false)
	v.drawBoard(a, c, board)
	v.drawInfo(a, c, image.Rect(goEdge, board.Max.Y+12, a.w-goEdge, ctl.Min.Y-12), false)
	v.drawControls(a, c, ctl, 8)
}

// drawHead draws the back button, the title and the line about the game.
func (v *goView) drawHead(a *App, c gfx.Canvas, r image.Rectangle, narrow bool) {
	a.iconButton(c, image.Rect(r.Min.X, r.Min.Y, r.Min.X+88, r.Min.Y+88), "go:back", "back", btnNormal, a.goBack)
	a.iconButton(c, image.Rect(r.Max.X-88, r.Min.Y, r.Max.X, r.Min.Y+88), "go:light", "light", btnNormal, a.openLight)
	g := v.game
	var about []string
	for _, s := range []string{g.Event, g.Date} {
		if s != "" {
			about = append(about, s)
		}
	}
	if g.Handicap > 1 {
		about = append(about, fmt.Sprintf(T("让 %d 子"), g.Handicap))
	}
	if g.Komi != "" {
		about = append(about, T("贴目 ")+g.Komi)
	}
	sub := strings.Join(about, " · ")
	if narrow {
		y := r.Min.Y + 88 + 12
		for _, line := range gfx.Wrap(v.card.Title, fSmall, r.Dx(), 2) {
			c.Text(r.Min.X, y+fSmall, line, fSmall, gfx.Black)
			y += fSmall * 3 / 2
		}
		c.TextIn(image.Rect(r.Min.X, y, r.Max.X, y+34), sub, fTiny, gfx.Dark, gfx.Left)
		return
	}
	text := image.Rect(r.Min.X+88+20, r.Min.Y, r.Max.X-88-20, r.Max.Y)
	if sub == "" {
		c.TextIn(text, v.card.Title, fBody, gfx.Black, gfx.Left)
		return
	}
	c.TextIn(image.Rect(text.Min.X, text.Min.Y, text.Max.X, text.Min.Y+52), v.card.Title, fBody, gfx.Black, gfx.Left)
	c.TextIn(image.Rect(text.Min.X, text.Min.Y+52, text.Max.X, text.Max.Y), sub, fTiny, gfx.Dark, gfx.Left)
}

// stone fills a circle of radius r around (cx, cy), row by row.
func (v *goView) stone(c gfx.Canvas, cx, cy, r int, ink uint8) {
	if r < 1 {
		return
	}
	if v.spanR != r || len(v.spans) != 2*r+1 {
		v.spanR, v.spans = r, make([]int, 2*r+1)
		for dy := -r; dy <= r; dy++ {
			v.spans[dy+r] = int(math.Sqrt(float64(r*r-dy*dy)) + 0.5)
		}
	}
	for dy := -r; dy <= r; dy++ {
		w := v.spans[dy+r]
		c.Fill(image.Rect(cx-w, cy+dy, cx+w+1, cy+dy+1), ink)
	}
}

// goStars returns the lines that carry the star points of a board.
func goStars(n int) []int {
	switch {
	case n >= 13 && n%2 == 1:
		return []int{3, n / 2, n - 4}
	case n >= 13:
		return []int{3, n - 4}
	case n >= 7 && n%2 == 1:
		return []int{2, n / 2, n - 3}
	}
	return nil
}

func (v *goView) drawBoard(a *App, c gfx.Canvas, r image.Rectangle) {
	b := &v.board
	n := b.Size
	if n < 2 || len(b.Cells) != n*n {
		return
	}
	cell := (r.Dx() - goLabel) / n
	span := cell * (n - 1)
	// the first line; what the division left over is shared by both sides
	ox := r.Min.X + goLabel + (r.Dx()-goLabel-cell*n)/2 + cell/2
	oy := r.Min.Y + goLabel + (r.Dy()-goLabel-cell*n)/2 + cell/2
	for i := 0; i < n; i++ {
		t := 1 // half the width of the line
		if i == 0 || i == n-1 {
			t = 2
		}
		x, y := ox+i*cell, oy+i*cell
		c.Fill(image.Rect(x-t, oy-2, x+t, oy+span+2), gfx.Black)
		c.Fill(image.Rect(ox-2, y-t, ox+span+2, y+t), gfx.Black)
		if i < len(goColumns) {
			c.TextIn(image.Rect(x-cell/2, oy-cell/2-goLabel, x+cell/2, oy-cell/2), goColumns[i:i+1], fTiny, gfx.Dark, gfx.Center)
		}
		c.TextIn(image.Rect(ox-cell/2-goLabel-8, y-cell/2, ox-cell/2, y+cell/2), strconv.Itoa(n-i), fTiny, gfx.Dark, gfx.Center)
	}
	stars := goStars(n)
	for _, sy := range stars {
		for _, sx := range stars {
			if (sx == n/2) != (sy == n/2) && n < 19 { // small boards: the corners and the middle only
				continue
			}
			v.stone(c, ox+sx*cell, oy+sy*cell, max(4, cell/10), gfx.Black)
		}
	}
	rr := cell/2 - 1
	for p, st := range b.Cells {
		if st == core.GoEmpty {
			continue
		}
		x, y := ox+(p%n)*cell, oy+(p/n)*cell
		ink, paper := uint8(gfx.Black), uint8(gfx.White)
		v.stone(c, x, y, rr, gfx.Black)
		if st == core.GoWhite {
			v.stone(c, x, y, rr-3, gfx.White)
			ink, paper = paper, ink
		}
		last := p%n == b.LastX && p/n == b.LastY
		no := 0
		if p < len(b.MoveNo) {
			no = int(b.MoveNo[p])
		}
		switch {
		case v.numbers && no > 0:
			if last { // a ring inside the stone marks the last move
				v.stone(c, x, y, rr-5, paper)
				v.stone(c, x, y, rr-8, ink)
			}
			size := cell * 46 / 100
			if no >= 100 {
				size = cell * 36 / 100
			}
			c.TextIn(image.Rect(x-cell/2, y-cell/2, x+cell/2, y+cell/2), strconv.Itoa(no), size, paper, gfx.Center)
		case last:
			v.stone(c, x, y, max(4, cell/6), paper)
		}
	}
	if v.step < len(v.game.Nodes) {
		for _, m := range v.game.Nodes[v.step].Marks {
			if m.X < 0 || m.Y < 0 || m.X >= n || m.Y >= n {
				continue
			}
			v.drawMark(c, m, ox+m.X*cell, oy+m.Y*cell, cell, b.Cells[m.Y*n+m.X])
		}
	}
	half := (r.Min.X + r.Max.X) / 2
	a.hit(image.Rect(r.Min.X, r.Min.Y, half, r.Max.Y), "go:board-prev", func() { v.turn(a, -1) })
	a.hit(image.Rect(half, r.Min.Y, r.Max.X, r.Max.Y), "go:board-next", func() { v.turn(a, 1) })
}

// drawMark draws a label or a mark of the record on a point.
func (v *goView) drawMark(c gfx.Canvas, m core.GoMark, x, y, cell int, st uint8) {
	ink := uint8(gfx.Black)
	switch st {
	case core.GoBlack:
		ink = gfx.White
	case core.GoEmpty: // the lines under the mark would make it unreadable
		d := cell * 3 / 10
		c.Fill(image.Rect(x-d, y-d, x+d+1, y+d+1), gfx.White)
	}
	fx, fy, d := float64(x), float64(y), float64(cell)*0.22
	switch m.Kind {
	case "label":
		c.TextIn(image.Rect(x-cell/2, y-cell/2, x+cell/2, y+cell/2), m.Text, cell*48/100, ink, gfx.Center)
	case "triangle":
		c.Line(fx, fy-d*1.15, fx+d, fy+d*0.7, 3, ink)
		c.Line(fx+d, fy+d*0.7, fx-d, fy+d*0.7, 3, ink)
		c.Line(fx-d, fy+d*0.7, fx, fy-d*1.15, 3, ink)
	case "square":
		c.Box(image.Rect(x-int(d), y-int(d), x+int(d)+1, y+int(d)+1), 3, ink)
	case "circle":
		paper := uint8(gfx.White)
		if st == core.GoBlack {
			paper = gfx.Black
		}
		v.stone(c, x, y, int(d)+2, ink)
		v.stone(c, x, y, int(d)-1, paper)
	case "cross":
		c.Line(fx-d, fy-d, fx+d, fy+d, 3, ink)
		c.Line(fx-d, fy+d, fx+d, fy-d, 3, ink)
	}
}

// moveText says what the step that is shown did.
func (v *goView) moveText() string {
	g := v.game
	if v.step == 0 || v.step >= len(g.Nodes) {
		return T("开局")
	}
	nd := g.Nodes[v.step]
	who := ""
	switch nd.Color {
	case core.GoBlack:
		who = T("黑")
	case core.GoWhite:
		who = T("白")
	default:
		return ""
	}
	if nd.Pass {
		return who + " " + T("停一手")
	}
	if nd.X < 0 || nd.X >= len(goColumns) {
		return who
	}
	return fmt.Sprintf("%s %s%d", who, goColumns[nd.X:nd.X+1], g.Size-nd.Y)
}

// drawInfo draws the players, where the game is, and the comment.
func (v *goView) drawInfo(a *App, c gfx.Canvas, r image.Rectangle, narrow bool) {
	g := v.game
	player := func(pr image.Rectangle, color int, name, rank string) {
		cx, cy := pr.Min.X+18, (pr.Min.Y+pr.Max.Y)/2
		v.stone(c, cx, cy, 16, gfx.Black)
		if color == core.GoWhite {
			v.stone(c, cx, cy, 13, gfx.White)
		}
		if name == "" {
			name = T("黑方")
			if color == core.GoWhite {
				name = T("白方")
			}
		}
		if rank != "" {
			name += " " + rank
		}
		caught := fmt.Sprintf(T("提 %d"), v.board.CapturedBy[color])
		cw := gfx.TextWidth(caught, fSmall)
		c.TextIn(image.Rect(pr.Min.X+48, pr.Min.Y, pr.Max.X-cw-16, pr.Max.Y), name, fSmall, gfx.Black, gfx.Left)
		c.TextIn(image.Rect(pr.Max.X-cw, pr.Min.Y, pr.Max.X, pr.Max.Y), caught, fSmall, gfx.Dark, gfx.Right)
	}
	y := r.Min.Y
	if narrow {
		player(image.Rect(r.Min.X, y, r.Max.X, y+48), core.GoBlack, g.Black, g.BlackRank)
		player(image.Rect(r.Min.X, y+52, r.Max.X, y+100), core.GoWhite, g.White, g.WhiteRank)
		y += 112
	} else {
		mid := (r.Min.X + r.Max.X) / 2
		player(image.Rect(r.Min.X, y, mid-20, y+48), core.GoBlack, g.Black, g.BlackRank)
		player(image.Rect(mid+20, y, r.Max.X, y+48), core.GoWhite, g.White, g.WhiteRank)
		y += 56
	}
	c.Fill(image.Rect(r.Min.X, y, r.Max.X, y+1), gfx.Mid)
	y += 8

	parts := []string{fmt.Sprintf(T("第 %d / %d 手"), v.step, g.Steps())}
	if s := v.moveText(); s != "" {
		parts = append(parts, s)
	}
	if v.step < len(g.Nodes) && g.Nodes[v.step].Variations > 0 {
		parts = append(parts, fmt.Sprintf(T("另有 %d 个变化未显示"), g.Nodes[v.step].Variations))
	}
	if v.step == g.Steps() && g.Result != "" {
		parts = append(parts, T("结果：")+g.Result)
	}
	lines := 1
	if narrow {
		lines = 3
	}
	for _, line := range gfx.Wrap(strings.Join(parts, " · "), fSmall, r.Dx(), lines) {
		c.Text(r.Min.X, y+fSmall, line, fSmall, gfx.Black)
		y += fSmall * 3 / 2
	}
	y += 4
	comment := ""
	if v.step < len(g.Nodes) {
		comment = strings.TrimSpace(g.Nodes[v.step].Comment)
	}
	if room := (r.Max.Y - y) / (fSmall * 3 / 2); comment != "" && room > 0 {
		all := gfx.Wrap(comment, fSmall, r.Dx(), 0)
		c.Paragraph(r.Min.X, y, r.Dx(), comment, fSmall, gfx.Dark, room)
		if len(all) > room { // the rest of a long comment: a tap shows it all
			a.hit(image.Rect(r.Min.X, y, r.Max.X, r.Max.Y), "go:comment", func() {
				a.message("go-comment", fmt.Sprintf(T("第 %d 手的解说"), v.step), comment)
			})
		}
	}
}

// drawControls draws the buttons, cols in a row.
func (v *goView) drawControls(a *App, c gfx.Canvas, r image.Rectangle, cols int) {
	total := v.game.Steps()
	type ctl struct {
		id, icon string
		ok       bool
		fn       func()
	}
	back, fwd := v.step > 0, v.step < total
	ctls := []ctl{
		{"first", "first", back, func() { v.goTo(a, 0, hal.RefreshFull) }},
		{"back10", "back10", back, func() { v.goTo(a, v.step-10, hal.RefreshUI) }},
		{"prev", "back", back, func() { v.turn(a, -1) }},
		{"next", "forward", fwd, func() { v.turn(a, 1) }},
		{"forward10", "forward10", fwd, func() { v.goTo(a, v.step+10, hal.RefreshUI) }},
		{"last", "last", fwd, func() { v.goTo(a, total, hal.RefreshFull) }},
		{"goto", "goto", total > 0, func() { v.gotoPrompt(a) }},
		{"numbers", "numbers", true, func() {
			v.numbers = !v.numbers
			a.settings.GoNumbers = v.numbers
			a.saveSettings()
			a.invalidateWith(hal.RefreshUI)
		}},
	}
	const gap = 12
	rows := (len(ctls) + cols - 1) / cols
	bw := (r.Dx() - (cols-1)*gap) / cols
	bh := (r.Dy() - (rows-1)*gap) / rows
	for i, ct := range ctls {
		x, y := r.Min.X+(i%cols)*(bw+gap), r.Min.Y+(i/cols)*(bh+gap)
		style := btnNormal
		switch {
		case !ct.ok:
			style = btnDisabled
		case ct.id == "numbers" && v.numbers:
			style = btnPrimary
		}
		a.iconButton(c, image.Rect(x, y, x+bw, y+bh), "go:"+ct.id, ct.icon, style, ct.fn)
	}
}
