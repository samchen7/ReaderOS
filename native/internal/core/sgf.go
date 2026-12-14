package core

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	GoEmpty = 0
	GoBlack = 1
	GoWhite = 2
)

const (
	sgfMaxBytes = 4 << 20 // input beyond this is not read
	sgfMaxNodes = 5000    // main-line nodes beyond this are not read
	goMaxSize   = 19
)

// GoMark is a label or a mark on a point (LB, TR, SQ, CR, MA).
type GoMark struct {
	X, Y int
	Kind string // "label" | "triangle" | "square" | "circle" | "cross"
	Text string // for labels
}

// GoNode is one node of the main line.
type GoNode struct {
	Color      int // GoBlack or GoWhite for a move, GoEmpty for a node without a move
	X, Y       int // 0-based, from the top-left corner; meaningless when Pass or Color == GoEmpty
	Pass       bool
	AddBlack   [][2]int // AB
	AddWhite   [][2]int // AW
	AddEmpty   [][2]int // AE
	Comment    string   // C
	Marks      []GoMark
	Variations int // alternative continuations after this node that were left out (0 = none)
}

// GoGame is the main line of a game record.
type GoGame struct {
	Size                 int      // board size, 19 when the file does not say
	Name, Event, Date    string   // GN, EV, DT
	Black, White         string   // PB, PW
	BlackRank, WhiteRank string   // BR, WR
	Komi, Result         string   // KM, RE (as written)
	Handicap             int      // HA
	Nodes                []GoNode // Nodes[0] is the root; a root that carries a move is split so that Nodes[0] never has a move
}

// GoBoard is a position.
type GoBoard struct {
	Size         int
	Cells        []uint8 // Size*Size, row by row from the top: GoEmpty | GoBlack | GoWhite
	MoveNo       []int16 // Size*Size: the number of the move that put the stone there, 0 for setup stones and empty points
	LastX, LastY int     // the last move's point, -1,-1 when there is none or it was a pass
	LastPass     bool
	CapturedBy   [3]int // CapturedBy[GoBlack] = stones Black has captured so far; same for GoWhite
}

// ParseSGF reads the main line of the first game in an SGF file (FF[1] to
// FF[4]). Text that is not valid UTF-8 is taken to be GBK.
func ParseSGF(data []byte) (*GoGame, error) {
	if len(data) > sgfMaxBytes {
		data = sgfTrimPartialRune(data[:sgfMaxBytes])
	}
	data = bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))
	var p sgfParser
	if utf8.Valid(data) {
		p.s = string(data)
	} else {
		// Decode before parsing: a GBK trail byte can be '\' or ']'.
		p.s = DecodeGBK(data)
	}
	if !p.findGame() {
		return nil, errors.New("no game record found")
	}

	g := &GoGame{Size: goMaxSize}
	// open holds, for every game tree being read, the index of the node it
	// branches from (-1 = none). A valid file never nests deeper than it has nodes.
	open := []int{-1}
main:
	for p.pos < len(p.s) && len(g.Nodes) < sgfMaxNodes && len(open) <= sgfMaxNodes {
		switch p.s[p.pos] {
		case ';':
			p.pos++
			p.readNode()
			if err := p.addNode(g); err != nil {
				return nil, err
			}
			p.nodeNo++
		case '(':
			// The first child continues the main line.
			p.pos++
			open = append(open, len(g.Nodes)-1)
		case ')':
			break main
		case '[':
			p.readValue() // stray value
		default:
			p.pos++
		}
	}

	// The main line is complete. Close the open trees from the inside out and
	// count the sibling trees that follow each of them.
	for len(open) > 1 && p.pos < len(p.s) {
		p.skipRest()
		p.pos++ // the ')' of the tree on top of the stack
		at := open[len(open)-1]
		open = open[:len(open)-1]
		if n := p.skipRest(); at >= 0 {
			g.Nodes[at].Variations = n
		}
	}
	return g, nil
}

// Steps is the number of steps after the root: len(Nodes)-1.
func (g *GoGame) Steps() int {
	return max(len(g.Nodes)-1, 0)
}

// Title is a display title: Name if set, else "Black vs White" from the
// player names (a single known name stands alone), else "".
func (g *GoGame) Title() string {
	switch {
	case g.Name != "":
		return g.Name
	case g.Black != "" && g.White != "":
		return g.Black + " vs " + g.White
	}
	return g.Black + g.White // at most one of them is set
}

// MoveCount is the number of nodes that carry a move (passes included).
func (g *GoGame) MoveCount() int {
	n := 0
	for i := range g.Nodes {
		if g.Nodes[i].Color != GoEmpty {
			n++
		}
	}
	return n
}

// Position is the board after n steps (0 = the root's setup stones only).
// n is clamped to [0, Steps()].
//
// Every node applies AE, AB and AW first, then its move. A move removes the
// opponent groups it leaves without liberties, then its own group if that has
// none. Ko and legality are not checked. Only the board is allocated.
func (g *GoGame) Position(n int) GoBoard {
	n = max(min(n, g.Steps()), 0)
	size := max(g.Size, 0)
	b := GoBoard{
		Size:   size,
		Cells:  make([]uint8, size*size),
		MoveNo: make([]int16, size*size),
		LastX:  -1,
		LastY:  -1,
	}
	var buf [goMaxSize * goMaxSize]int16 // flood-fill queue, stays on the stack
	queue := buf[:0]
	moves := 0
	for i := 0; i <= n && i < len(g.Nodes); i++ {
		nd := &g.Nodes[i]
		b.setup(nd.AddEmpty, GoEmpty)
		b.setup(nd.AddBlack, GoBlack)
		b.setup(nd.AddWhite, GoWhite)
		if nd.Color != GoBlack && nd.Color != GoWhite {
			continue
		}
		moves++
		b.LastX, b.LastY, b.LastPass = -1, -1, nd.Pass
		if nd.Pass || !b.on(nd.X, nd.Y) {
			continue
		}
		b.LastX, b.LastY = nd.X, nd.Y
		b.play(nd.Y*size+nd.X, uint8(nd.Color), int16(moves), queue)
	}
	return b
}

func (b *GoBoard) on(x, y int) bool {
	return x >= 0 && y >= 0 && x < b.Size && y < b.Size
}

// setup puts setup stones (or empties points) without capturing anything.
func (b *GoBoard) setup(pts [][2]int, color uint8) {
	for _, pt := range pts {
		if b.on(pt[0], pt[1]) {
			p := pt[1]*b.Size + pt[0]
			b.Cells[p], b.MoveNo[p] = color, 0
		}
	}
}

// play puts a stone on point p, replacing whatever is there, and removes what
// the move captures.
func (b *GoBoard) play(p int, color uint8, no int16, queue []int16) {
	b.Cells[p], b.MoveNo[p] = color, no
	other := GoBlack + GoWhite - color
	for _, q := range goNeighbors(p, b.Size) {
		if q >= 0 && b.Cells[q] == other {
			b.CapturedBy[color] += b.removeDead(q, queue)
		}
	}
	// Suicide is illegal but a file may contain it: the stones go to the opponent.
	b.CapturedBy[other] += b.removeDead(p, queue)
}

// removeDead removes the group at point p if it has no liberties and returns
// the number of stones removed. queue is scratch space.
func (b *GoBoard) removeDead(p int, queue []int16) int {
	const seen = 0x80 // marks the stones already queued
	cells := b.Cells
	color := cells[p]
	cells[p] = color | seen
	queue = append(queue[:0], int16(p))
	alive := false
fill:
	for head := 0; head < len(queue); head++ {
		for _, q := range goNeighbors(int(queue[head]), b.Size) {
			if q < 0 {
				continue
			}
			switch cells[q] {
			case GoEmpty:
				alive = true
				break fill
			case color:
				cells[q] = color | seen
				queue = append(queue, int16(q))
			}
		}
	}
	if alive {
		for _, q := range queue {
			cells[q] = color
		}
		return 0
	}
	for _, q := range queue {
		cells[q], b.MoveNo[q] = GoEmpty, 0
	}
	return len(queue)
}

// goNeighbors returns the points above, below, left and right of p, -1 where
// the board ends.
func goNeighbors(p, size int) [4]int {
	nb := [4]int{p - size, p + size, -1, -1}
	if p < size {
		nb[0] = -1
	}
	if nb[1] >= size*size {
		nb[1] = -1
	}
	x := p % size
	if x > 0 {
		nb[2] = p - 1
	}
	if x < size-1 {
		nb[3] = p + 1
	}
	return nb
}

// sgfProp is one property of the node being read. Its values are
// sgfParser.vals[from:to], escapes not yet resolved.
type sgfProp struct {
	id       string
	from, to int
}

type sgfParser struct {
	s      string
	pos    int
	nodeNo int       // index of the main-line node being read, as in the file
	props  []sgfProp // scratch, reused for every node
	vals   []string
}

// findGame moves to the first node of the first game tree: "(" followed by ";".
func (p *sgfParser) findGame() bool {
	s := p.s
	for i := 0; i < len(s); i++ {
		if s[i] != '(' {
			continue
		}
		j := i + 1
		for j < len(s) && sgfSpace(s[j]) {
			j++
		}
		if j < len(s) && s[j] == ';' {
			p.pos = j
			return true
		}
	}
	return false
}

// readNode reads the properties of one node into p.props, up to the next
// ';', '(' or ')'.
func (p *sgfParser) readNode() {
	p.props, p.vals = p.props[:0], p.vals[:0]
	s := p.s
	for p.pos < len(s) {
		c := s[p.pos]
		switch {
		case c == ';' || c == '(' || c == ')':
			return
		case sgfLetter(c):
			id := p.readIdent()
			from := len(p.vals)
			for {
				for p.pos < len(s) && sgfSpace(s[p.pos]) {
					p.pos++
				}
				if p.pos >= len(s) || s[p.pos] != '[' {
					break
				}
				p.vals = append(p.vals, p.readValue())
			}
			if id != "" && len(p.vals) > from {
				p.props = append(p.props, sgfProp{id, from, len(p.vals)})
			}
		case c == '[':
			p.readValue() // value without an identifier
		default:
			p.pos++
		}
	}
}

// readIdent reads a property identifier. Old files spell names out ("GaMe",
// "White"); only the upper-case letters count.
func (p *sgfParser) readIdent() string {
	s := p.s
	start := p.pos
	lower := false
	for p.pos < len(s) && sgfLetter(s[p.pos]) {
		lower = lower || s[p.pos] >= 'a'
		p.pos++
	}
	id := s[start:p.pos]
	if !lower {
		return id
	}
	return strings.Map(func(r rune) rune {
		if r >= 'a' {
			return -1
		}
		return r
	}, id)
}

// readValue reads the property value that starts at the current '[' and
// returns it with its escapes still in place.
func (p *sgfParser) readValue() string {
	s := p.s
	start := p.pos + 1
	i := start
	for i < len(s) && s[i] != ']' {
		if s[i] == '\\' {
			i++
		}
		i++
	}
	if i >= len(s) { // cut off
		p.pos = len(s)
		return s[start:]
	}
	p.pos = i + 1
	return s[start:i]
}

// skipTree skips the game tree that starts at the current '('.
func (p *sgfParser) skipTree() {
	depth := 0
	for p.pos < len(p.s) {
		switch p.s[p.pos] {
		case '[':
			p.readValue()
			continue
		case '(':
			depth++
		case ')':
			depth--
		}
		p.pos++
		if depth == 0 {
			return
		}
	}
}

// skipRest moves to the ')' that closes the current tree, or to the end of
// the input, and returns the number of child trees skipped on the way.
func (p *sgfParser) skipRest() int {
	n := 0
	for p.pos < len(p.s) {
		switch p.s[p.pos] {
		case ')':
			return n
		case '(':
			p.skipTree()
			n++
		case '[':
			p.readValue()
		default:
			p.pos++
		}
	}
	return n
}

// addNode turns the properties just read into the next main-line node.
func (p *sgfParser) addNode(g *GoGame) error {
	root := len(g.Nodes) == 0
	if root {
		if err := p.readRoot(g); err != nil {
			return err
		}
	}
	var n GoNode
	for _, pr := range p.props {
		vals := p.vals[pr.from:pr.to]
		v := vals[0]
		switch pr.id {
		case "B", "W":
			if n.Color != GoEmpty {
				continue // a node carries one move
			}
			n.Color = GoBlack
			if pr.id == "W" {
				n.Color = GoWhite
			}
			mv := strings.TrimSpace(v)
			// "tt" is the old way to write a pass on boards up to 19x19.
			if mv == "" || (mv == "tt" && g.Size <= 19) {
				n.Pass = true
			} else if x, y, ok := sgfPoint(mv, g.Size); ok {
				n.X, n.Y = x, y
			} else {
				return fmt.Errorf("node %d: move %q is not on the %dx%d board", p.nodeNo, mv, g.Size, g.Size)
			}
		case "AB":
			n.AddBlack = sgfPoints(n.AddBlack, vals, g.Size)
		case "AW":
			n.AddWhite = sgfPoints(n.AddWhite, vals, g.Size)
		case "AE":
			n.AddEmpty = sgfPoints(n.AddEmpty, vals, g.Size)
		case "C":
			n.Comment = strings.TrimRightFunc(sgfText(v, true), unicode.IsSpace)
		case "LB":
			for _, v := range vals {
				pt, text, _ := strings.Cut(v, ":")
				if x, y, ok := sgfPoint(strings.TrimSpace(pt), g.Size); ok {
					n.Marks = append(n.Marks, GoMark{X: x, Y: y, Kind: "label", Text: sgfSimpleText(text)})
				}
			}
		case "L": // FF[3]: the points are labelled A, B, C, ...
			for i, pt := range sgfPoints(nil, vals, g.Size) {
				n.Marks = append(n.Marks, GoMark{X: pt[0], Y: pt[1], Kind: "label", Text: string(rune('A' + i%26))})
			}
		case "TR":
			n.Marks = sgfMarks(n.Marks, "triangle", vals, g.Size)
		case "SQ":
			n.Marks = sgfMarks(n.Marks, "square", vals, g.Size)
		case "CR":
			n.Marks = sgfMarks(n.Marks, "circle", vals, g.Size)
		case "MA", "M": // M is the FF[3] name
			n.Marks = sgfMarks(n.Marks, "cross", vals, g.Size)
		case "GN":
			sgfInfo(&g.Name, v)
		case "EV":
			sgfInfo(&g.Event, v)
		case "DT":
			sgfInfo(&g.Date, v)
		case "PB":
			sgfInfo(&g.Black, v)
		case "PW":
			sgfInfo(&g.White, v)
		case "BR":
			sgfInfo(&g.BlackRank, v)
		case "WR":
			sgfInfo(&g.WhiteRank, v)
		case "KM":
			sgfInfo(&g.Komi, v)
		case "RE":
			sgfInfo(&g.Result, v)
		case "HA":
			if h, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && h > 0 && g.Handicap == 0 {
				g.Handicap = h
			}
		}
	}
	if root && n.Color != GoEmpty {
		// Keep Nodes[0] free of moves: the setup stones stay in the root,
		// the move and everything else go to the next node.
		g.Nodes = append(g.Nodes, GoNode{AddBlack: n.AddBlack, AddWhite: n.AddWhite, AddEmpty: n.AddEmpty})
		n.AddBlack, n.AddWhite, n.AddEmpty = nil, nil, nil
	}
	g.Nodes = append(g.Nodes, n)
	return nil
}

// readRoot reads the root properties that must be known before any point is
// parsed: GM and SZ.
func (p *sgfParser) readRoot(g *GoGame) error {
	for _, pr := range p.props {
		v := strings.TrimSpace(p.vals[pr.from])
		if v == "" {
			continue
		}
		switch pr.id {
		case "GM":
			if v != "1" {
				return errors.New("not a Go game record")
			}
		case "SZ":
			cols, rows, two := strings.Cut(v, ":")
			if !two {
				rows = cols
			}
			w, errW := strconv.Atoi(cols)
			h, errH := strconv.Atoi(rows)
			switch {
			case errW != nil || errH != nil:
				return fmt.Errorf("bad board size %q", v)
			case w != h:
				return fmt.Errorf("board size %q is not square", v)
			case w < 2 || w > goMaxSize:
				return fmt.Errorf("board size %d is not supported (2 to %d)", w, goMaxSize)
			}
			g.Size = w
		}
	}
	return nil
}

// sgfInfo stores a game-info value; the first one found wins.
func sgfInfo(dst *string, raw string) {
	if *dst == "" {
		*dst = sgfSimpleText(raw)
	}
}

// sgfPoint reads a two-letter point. ok is false when v is malformed or not
// on the board.
func sgfPoint(v string, size int) (x, y int, ok bool) {
	if len(v) != 2 {
		return 0, 0, false
	}
	x, y = int(v[0])-'a', int(v[1])-'a'
	return x, y, x >= 0 && y >= 0 && x < size && y < size
}

// sgfPoints appends the points of a point list to dst, expanding compressed
// rectangles ("aa:cc"). Values that are not on the board are skipped.
func sgfPoints(dst [][2]int, vals []string, size int) [][2]int {
	for _, v := range vals {
		from, to, rect := strings.Cut(strings.TrimSpace(v), ":")
		x0, y0, ok := sgfPoint(from, size)
		if !ok {
			continue
		}
		x1, y1 := x0, y0
		if rect {
			if x1, y1, ok = sgfPoint(to, size); !ok {
				continue
			}
			x0, x1 = min(x0, x1), max(x0, x1)
			y0, y1 = min(y0, y1), max(y0, y1)
		}
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				dst = append(dst, [2]int{x, y})
			}
		}
	}
	return dst
}

// sgfMarks appends one mark of the given kind for every point of a point list.
func sgfMarks(dst []GoMark, kind string, vals []string, size int) []GoMark {
	for _, pt := range sgfPoints(nil, vals, size) {
		dst = append(dst, GoMark{X: pt[0], Y: pt[1], Kind: kind})
	}
	return dst
}

// sgfText resolves the escapes of a raw property value: "\]" and "\\" give
// the plain character and an escaped line break is removed. Other white space
// becomes a space, except that real line breaks stay (as "\n") when keepNL is set.
func sgfText(raw string, keepNL bool) string {
	if !strings.ContainsAny(raw, "\\\r\n\t\v\f") {
		return raw
	}
	var sb strings.Builder
	sb.Grow(len(raw))
	for i := 0; i < len(raw); {
		escaped := raw[i] == '\\'
		if escaped {
			if i++; i >= len(raw) {
				break
			}
		}
		c := raw[i]
		i++
		switch c {
		case '\n', '\r':
			// CRLF and LFCR are one line break.
			if i < len(raw) && (raw[i] == '\n' || raw[i] == '\r') && raw[i] != c {
				i++
			}
			switch {
			case escaped:
			case keepNL:
				sb.WriteByte('\n')
			default:
				sb.WriteByte(' ')
			}
		case '\t', '\v', '\f':
			sb.WriteByte(' ')
		default:
			sb.WriteByte(c)
		}
	}
	return sb.String()
}

// sgfSimpleText is sgfText for one-line values such as names.
func sgfSimpleText(raw string) string {
	return strings.TrimSpace(sgfText(raw, false))
}

// sgfTrimPartialRune drops a UTF-8 sequence that was cut in half at the end
// of b, so that truncated UTF-8 input is still valid UTF-8.
func sgfTrimPartialRune(b []byte) []byte {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return b[:i]
			}
			break
		}
	}
	return b
}

func sgfSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\v' || c == '\f'
}

func sgfLetter(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}
