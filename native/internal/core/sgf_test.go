package core

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func mustParseSGF(t testing.TB, src string) *GoGame {
	t.Helper()
	g, err := ParseSGF([]byte(src))
	if err != nil {
		t.Fatalf("ParseSGF(%q): %v", src, err)
	}
	return g
}

// goStones counts the black and white stones of a position.
func goStones(b GoBoard) (black, white int) {
	for _, c := range b.Cells {
		switch c {
		case GoBlack:
			black++
		case GoWhite:
			white++
		}
	}
	return black, white
}

func goCell(b GoBoard, x, y int) uint8 { return b.Cells[y*b.Size+x] }

func TestSGFGameInfo(t *testing.T) {
	g := mustParseSGF(t, "\xEF\xBB\xBF junk (;GM[1]FF[4]SZ[13]GN[ Club game ]EV[Spring\ncup]DT[2026-01-02]"+
		"PB[Ann]PW[Bob]BR[3k]WR[1d]KM[6.5]RE[B+R]HA[2]XX[ignored];B[aa])")
	want := GoGame{Size: 13, Name: "Club game", Event: "Spring cup", Date: "2026-01-02",
		Black: "Ann", White: "Bob", BlackRank: "3k", WhiteRank: "1d", Komi: "6.5", Result: "B+R", Handicap: 2}
	got := *g
	got.Nodes = nil
	if !reflect.DeepEqual(got, want) {
		t.Errorf("game info:\n got %+v\nwant %+v", got, want)
	}
	if g.Steps() != 1 || g.MoveCount() != 1 {
		t.Errorf("Steps = %d, MoveCount = %d, want 1, 1", g.Steps(), g.MoveCount())
	}
	if g := mustParseSGF(t, "(;PB[x])"); g.Size != 19 {
		t.Errorf("default size = %d, want 19", g.Size)
	}
}

func TestSGFText(t *testing.T) {
	cases := []struct{ name, value, want string }{
		{"plain", "hello", "hello"},
		{"escaped bracket", `a [1\] b`, "a [1] b"},
		{"escaped backslash", `a\\b`, `a\b`},
		{"escaped backslash before the end", `a\\`, `a\`},
		{"escaped colon and letter", `a\:b\c`, "a:bc"},
		{"soft line break", "one \\\ntwo", "one two"},
		{"soft CRLF line break", "one\\\r\ntwo", "onetwo"},
		{"real line breaks stay", "one\n\ntwo\r\nthree", "one\n\ntwo\nthree"},
		{"trailing white space", "text \n\t \n", "text"},
		{"leading white space stays", "  text", "  text"},
		{"tab becomes space", "a\tb", "a b"},
		{"non-ASCII", "白棋\\]好手", "白棋]好手"},
	}
	for _, c := range cases {
		g := mustParseSGF(t, "(;C["+c.value+"];B[aa])")
		if got := g.Nodes[0].Comment; got != c.want {
			t.Errorf("%s: comment = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSGFProperties(t *testing.T) {
	// Lower-case letters in identifiers, white space between the parts and
	// values that contain structure characters.
	g := mustParseSGF(t, "(;GaMe[1]SiZe[9]PlayerBlack[a(;)b]\n AddBlack [aa] [bb]\n[cc]AW[ba]lower[zz]"+
		";Black[dd]Comment[x];White[ee])")
	if g.Size != 9 || g.Black != "a(;)b" {
		t.Errorf("Size = %d, Black = %q", g.Size, g.Black)
	}
	if len(g.Nodes) != 3 {
		t.Fatalf("nodes = %d, want 3", len(g.Nodes))
	}
	root := g.Nodes[0]
	if want := [][2]int{{0, 0}, {1, 1}, {2, 2}}; !reflect.DeepEqual(root.AddBlack, want) {
		t.Errorf("AddBlack = %v, want %v", root.AddBlack, want)
	}
	if want := [][2]int{{1, 0}}; !reflect.DeepEqual(root.AddWhite, want) {
		t.Errorf("AddWhite = %v, want %v", root.AddWhite, want)
	}
	if n := g.Nodes[1]; n.Color != GoBlack || n.X != 3 || n.Y != 3 || n.Comment != "x" {
		t.Errorf("node 1 = %+v", n)
	}
	if n := g.Nodes[2]; n.Color != GoWhite || n.X != 4 || n.Y != 4 {
		t.Errorf("node 2 = %+v", n)
	}
}

func TestSGFPointLists(t *testing.T) {
	g := mustParseSGF(t, "(;SZ[9]AB[aa:cb][ii]AW[ed:dc]AE[zz][aa:zz]"+
		"LB[aa:A][bb:12][cc:a\\:b]TR[aa:ba]SQ[cc]CR[dd]MA[ee]L[ff][gg]M[hh])")
	root := g.Nodes[0]
	if want := [][2]int{{0, 0}, {1, 0}, {2, 0}, {0, 1}, {1, 1}, {2, 1}, {8, 8}}; !reflect.DeepEqual(root.AddBlack, want) {
		t.Errorf("AddBlack = %v, want %v", root.AddBlack, want)
	}
	// Corners given in the wrong order still span the rectangle.
	if want := [][2]int{{3, 2}, {4, 2}, {3, 3}, {4, 3}}; !reflect.DeepEqual(root.AddWhite, want) {
		t.Errorf("AddWhite = %v, want %v", root.AddWhite, want)
	}
	if root.AddEmpty != nil {
		t.Errorf("AddEmpty = %v, want none (points off the board are skipped)", root.AddEmpty)
	}
	wantMarks := []GoMark{
		{0, 0, "label", "A"}, {1, 1, "label", "12"}, {2, 2, "label", "a:b"},
		{0, 0, "triangle", ""}, {1, 0, "triangle", ""},
		{2, 2, "square", ""}, {3, 3, "circle", ""}, {4, 4, "cross", ""},
		{5, 5, "label", "A"}, {6, 6, "label", "B"}, {7, 7, "cross", ""},
	}
	if !reflect.DeepEqual(root.Marks, wantMarks) {
		t.Errorf("Marks = %v\n   want %v", root.Marks, wantMarks)
	}
}

func TestSGFMainLine(t *testing.T) {
	variations := func(g *GoGame) []int {
		var v []int
		for _, n := range g.Nodes {
			v = append(v, n.Variations)
		}
		return v
	}
	moves := func(g *GoGame) string {
		var sb strings.Builder
		for _, n := range g.Nodes[1:] {
			sb.WriteByte("?BW"[n.Color])
			sb.WriteByte(byte('a' + n.X))
			sb.WriteByte(byte('a' + n.Y))
		}
		return sb.String()
	}
	cases := []struct {
		name, src, moves string
		variations       []int
	}{
		{"no branch", "(;SZ[9];B[aa];W[bb])", "BaaWbb", []int{0, 0, 0}},
		{"nested branches",
			"(;SZ[9];B[aa](;W[bb];B[cc](;W[dd])(;W[ee];B[ff])(;W[gg]))(;W[hh];B[ii](;W[ab])(;W[ac])))",
			"BaaWbbBccWdd", []int{0, 1, 0, 2, 0}},
		{"branch at the root", "(;SZ[9](;B[aa];W[bb])(;B[cc])(;B[dd])(;B[ee]))", "BaaWbb", []int{3, 0, 0}},
		{"brackets inside values", "(;SZ[9];B[aa]C[(;B[zz\\])](;W[bb]C[)])(;W[cc]C[(]))", "BaaWbb", []int{0, 1, 0}},
		{"second game ignored", "(;SZ[9];B[aa](;W[bb])(;W[cc]))(;SZ[9];B[dd])(;SZ[9];B[ee])", "BaaWbb", []int{0, 1, 0}},
		{"cut off", "(;SZ[9];B[aa](;W[bb];B[cc", "BaaWbbBcc", []int{0, 0, 0, 0}},
	}
	for _, c := range cases {
		g := mustParseSGF(t, c.src)
		if got := moves(g); got != c.moves {
			t.Errorf("%s: moves = %s, want %s", c.name, got, c.moves)
		}
		if got := variations(g); !reflect.DeepEqual(got, c.variations) {
			t.Errorf("%s: variations = %v, want %v", c.name, got, c.variations)
		}
	}
}

func TestSGFRootMoveIsSplit(t *testing.T) {
	g := mustParseSGF(t, "(;SZ[9]AB[cc]AW[dd]B[aa]C[first]TR[aa](;W[bb])(;W[ee]))")
	if len(g.Nodes) != 3 || g.Steps() != 2 || g.MoveCount() != 2 {
		t.Fatalf("nodes = %d, Steps = %d, MoveCount = %d", len(g.Nodes), g.Steps(), g.MoveCount())
	}
	want := GoNode{AddBlack: [][2]int{{2, 2}}, AddWhite: [][2]int{{3, 3}}}
	if !reflect.DeepEqual(g.Nodes[0], want) {
		t.Errorf("root = %+v, want %+v", g.Nodes[0], want)
	}
	want = GoNode{Color: GoBlack, Comment: "first", Marks: []GoMark{{0, 0, "triangle", ""}}, Variations: 1}
	if !reflect.DeepEqual(g.Nodes[1], want) {
		t.Errorf("node 1 = %+v, want %+v", g.Nodes[1], want)
	}
	if b, w := goStones(g.Position(0)); b != 1 || w != 1 {
		t.Errorf("Position(0) has %d black, %d white stones, want 1, 1", b, w)
	}
}

func TestSGFPass(t *testing.T) {
	cases := []struct {
		src  string
		pass bool
	}{
		{"(;SZ[19];B[])", true},
		{"(;SZ[19];B[tt])", true},
		{"(;SZ[9];W[tt])", true},
		{"(;SZ[9];W[ ])", true},
		{"(;SZ[19];B[ss])", false},
	}
	for _, c := range cases {
		g := mustParseSGF(t, c.src)
		if n := g.Nodes[1]; n.Color == GoEmpty || n.Pass != c.pass {
			t.Errorf("%s: node = %+v, want Pass = %v", c.src, n, c.pass)
		}
		if g.MoveCount() != 1 {
			t.Errorf("%s: MoveCount = %d, want 1", c.src, g.MoveCount())
		}
	}

	g := mustParseSGF(t, "(;SZ[9];B[cc];W[])")
	b := g.Position(1)
	if b.LastX != 2 || b.LastY != 2 || b.LastPass {
		t.Errorf("after a move: last = %d,%d pass %v", b.LastX, b.LastY, b.LastPass)
	}
	b = g.Position(2)
	if b.LastX != -1 || b.LastY != -1 || !b.LastPass {
		t.Errorf("after a pass: last = %d,%d pass %v", b.LastX, b.LastY, b.LastPass)
	}
	b = g.Position(0)
	if b.LastX != -1 || b.LastY != -1 || b.LastPass {
		t.Errorf("at the root: last = %d,%d pass %v", b.LastX, b.LastY, b.LastPass)
	}
}

func TestSGFSize(t *testing.T) {
	for src, want := range map[string]int{
		"(;SZ[19])": 19, "(;SZ[19:19])": 19, "(;SZ[9])": 9, "(;SZ[ 13 ])": 13,
		"(;SZ[2])": 2, "(;SZ[9:9])": 9, "(;GM[1])": 19, "(;SZ[])": 19,
	} {
		if g := mustParseSGF(t, src); g.Size != want {
			t.Errorf("%s: Size = %d, want %d", src, g.Size, want)
		}
	}
}

func TestSGFErrors(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"empty", "", "no game record"},
		{"blank", " \n", "no game record"},
		{"no tree", "B[aa];W[bb]", "no game record"},
		{"tree without a node", "(B[aa])", "no game record"},
		{"not square", "(;SZ[19:13])", "not square"},
		{"too small", "(;SZ[1])", "not supported"},
		{"zero", "(;SZ[0])", "not supported"},
		{"too large", "(;SZ[20])", "not supported"},
		{"too large, both given", "(;SZ[21:21])", "not supported"},
		{"not a number", "(;SZ[big])", "bad board size"},
		{"other game", "(;GM[2]SZ[8])", "not a Go game record"},
		{"other game, spelled out", "(;GaMe[11])", "not a Go game record"},
		{"move off the board", "(;SZ[9];B[aa];W[jj])", "node 2"},
		{"move off the board in the root", "(;SZ[9]B[aj])", "node 0"},
		{"pass form of a larger board", "(;SZ[9];B[aa];W[bb];B[ss])", "node 3"},
		{"malformed move", "(;SZ[19];B[q16])", "node 1"},
	}
	for _, c := range cases {
		g, err := ParseSGF([]byte(c.src))
		if err == nil {
			t.Errorf("%s: no error, game %+v", c.name, g)
		} else if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q does not mention %q", c.name, err, c.want)
		}
	}
	if _, err := ParseSGF(nil); err == nil {
		t.Error("nil input: no error")
	}
}

func TestSGFLimits(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("(;SZ[19];B[aa](")
	for i := 0; i < sgfMaxNodes+500; i++ {
		fmt.Fprintf(&sb, ";%c[%c%c]", "WB"[i%2], 'a'+i%19, 'a'+i/19%19)
	}
	sb.WriteString(")(;W[bb])(;W[cc]))")
	g := mustParseSGF(t, sb.String())
	if len(g.Nodes) != sgfMaxNodes {
		t.Errorf("nodes = %d, want the cap %d", len(g.Nodes), sgfMaxNodes)
	}
	// Branches that close after the cap are still counted.
	if g.Nodes[1].Variations != 2 {
		t.Errorf("Variations of node 1 = %d, want 2", g.Nodes[1].Variations)
	}

	// Input past the size cap is not read, even when the cut falls inside a character.
	head := "(;SZ[9]PB[黑];B[aa];W[bb] C["
	big := head + strings.Repeat("棋", (sgfMaxBytes-len(head))/3+10) + "];B[cc])"
	if len(big) <= sgfMaxBytes || (sgfMaxBytes-len(head))%3 == 0 {
		t.Fatalf("bad test input: %d bytes", len(big))
	}
	g = mustParseSGF(t, big)
	if g.Black != "黑" || g.Steps() != 2 || !strings.HasSuffix(g.Nodes[2].Comment, "棋棋") {
		t.Errorf("oversized input: Black = %q, Steps = %d", g.Black, g.Steps())
	}
}

func TestGoCapture(t *testing.T) {
	cases := []struct {
		name, src    string
		byB, byW     int
		black, white int
		empty        string // points that must be empty at the end
		last         [2]int
	}{
		{"single stone in the corner", "(;SZ[9];B[ba];W[aa];B[ab])", 1, 0, 2, 0, "aa", [2]int{0, 1}},
		{"single stone in the centre", "(;SZ[9]AW[ee]AB[de][fe][ed];B[ef])", 1, 0, 4, 0, "ee", [2]int{4, 5}},
		{"group of three on the edge", "(;SZ[9]AW[aa][ba][ca]AB[ab][bb][cb];W[ii];B[da])", 3, 0, 4, 1, "aabaca", [2]int{3, 0}},
		{"bent group of four", "(;SZ[9]AB[dd][ed][ee][ef]AW[dc][ec][cd][fd][de][fe][df][ff];W[eg])", 0, 4, 0, 9, "ddedeeef", [2]int{4, 6}},
		{"two groups with one move", "(;SZ[9]AW[aa][ca][cb]AB[ab][da][db][cc][bb];B[ba])", 3, 0, 6, 0, "aacacb", [2]int{1, 0}},
		{"capture gives the stone a liberty", "(;SZ[9]AB[ba][ab]AW[ca][bb];W[aa])", 0, 1, 1, 3, "ba", [2]int{0, 0}},
		{"suicide of one stone", "(;SZ[9]AB[ab][ba];W[aa])", 1, 0, 2, 0, "aa", [2]int{0, 0}},
		{"suicide of a group", "(;SZ[9]AW[aa]AB[ca][ab][bb];W[ba])", 2, 0, 3, 0, "aaba", [2]int{1, 0}},
		{"no capture while a liberty is left", "(;SZ[9]AW[aa][ba]AB[ab][bb];B[ii])", 0, 0, 3, 2, "", [2]int{8, 8}},
		{"move onto a stone replaces it", "(;SZ[9]AW[ee];B[ee])", 0, 0, 1, 0, "", [2]int{4, 4}},
	}
	for _, c := range cases {
		g := mustParseSGF(t, c.src)
		b := g.Position(g.Steps())
		if b.CapturedBy[GoBlack] != c.byB || b.CapturedBy[GoWhite] != c.byW || b.CapturedBy[GoEmpty] != 0 {
			t.Errorf("%s: CapturedBy = %v, want black %d, white %d", c.name, b.CapturedBy, c.byB, c.byW)
		}
		if black, white := goStones(b); black != c.black || white != c.white {
			t.Errorf("%s: %d black and %d white stones, want %d and %d", c.name, black, white, c.black, c.white)
		}
		for i := 0; i < len(c.empty); i += 2 {
			x, y := int(c.empty[i]-'a'), int(c.empty[i+1]-'a')
			if goCell(b, x, y) != GoEmpty || b.MoveNo[y*b.Size+x] != 0 {
				t.Errorf("%s: point %s is not empty", c.name, c.empty[i:i+2])
			}
		}
		if b.LastX != c.last[0] || b.LastY != c.last[1] {
			t.Errorf("%s: last move = %d,%d, want %v", c.name, b.LastX, b.LastY, c.last)
		}
		// Every cell holds a plain colour: no scratch marks are left behind.
		if black, white := goStones(b); black+white+bytes.Count(b.Cells, []byte{GoEmpty}) != len(b.Cells) {
			t.Errorf("%s: unexpected cell values in %v", c.name, b.Cells)
		}
	}
}

func TestGoCaptureCountsAddUp(t *testing.T) {
	// A ko fight: White throws in, then the two sides take one stone in turn.
	g := mustParseSGF(t, "(;SZ[9]AB[ba][ab][bc]AW[ca][db][cc];W[bb];B[cb];W[bb];B[cb])")
	wantB, wantW := []int{0, 0, 1, 1, 2}, []int{0, 0, 0, 1, 1}
	for n := 0; n <= g.Steps(); n++ {
		b := g.Position(n)
		if b.CapturedBy[GoBlack] != wantB[n] || b.CapturedBy[GoWhite] != wantW[n] {
			t.Errorf("step %d: CapturedBy = %v, want black %d, white %d", n, b.CapturedBy, wantB[n], wantW[n])
		}
	}
}

func TestGoSetupInLaterNode(t *testing.T) {
	g := mustParseSGF(t, "(;SZ[9]AB[aa];B[ee];W[dd];AE[ee][aa]AW[ee]AB[gg:hg];B[ed])")
	if g.Steps() != 4 || g.MoveCount() != 3 {
		t.Fatalf("Steps = %d, MoveCount = %d, want 4, 3", g.Steps(), g.MoveCount())
	}
	if n := g.Nodes[3]; n.Color != GoEmpty || len(n.AddEmpty) != 2 || len(n.AddWhite) != 1 || len(n.AddBlack) != 2 {
		t.Fatalf("setup node = %+v", n)
	}
	b := g.Position(2)
	if goCell(b, 4, 4) != GoBlack || b.MoveNo[4*9+4] != 1 || goCell(b, 0, 0) != GoBlack {
		t.Errorf("before the setup node: cells %v", b.Cells)
	}
	b = g.Position(3)
	if goCell(b, 4, 4) != GoWhite || b.MoveNo[4*9+4] != 0 {
		t.Errorf("AE then AW on one point: cell %d, move number %d", goCell(b, 4, 4), b.MoveNo[4*9+4])
	}
	if goCell(b, 0, 0) != GoEmpty || goCell(b, 6, 6) != GoBlack || goCell(b, 7, 6) != GoBlack {
		t.Errorf("after the setup node: cells %v", b.Cells)
	}
	// The setup node carries no move: the last move is still White's.
	if b.LastX != 3 || b.LastY != 3 || b.CapturedBy != [3]int{} {
		t.Errorf("after the setup node: last = %d,%d, CapturedBy = %v", b.LastX, b.LastY, b.CapturedBy)
	}
	b = g.Position(4)
	if black, white := goStones(b); black != 3 || white != 2 || b.MoveNo[3*9+4] != 3 {
		t.Errorf("at the end: %d black, %d white, move number %d", black, white, b.MoveNo[3*9+4])
	}
}

func TestGoMoveNo(t *testing.T) {
	// A setup stone, a pass and a capture: numbers count moves, passes included.
	g := mustParseSGF(t, "(;SZ[9]AB[ba];W[aa];B[];W[ii];B[ab])")
	b := g.Position(g.Steps())
	want := map[[2]int]int16{{1, 0}: 0, {8, 8}: 3, {0, 1}: 4}
	for y := 0; y < 9; y++ {
		for x := 0; x < 9; x++ {
			if got := b.MoveNo[y*9+x]; got != want[[2]int{x, y}] {
				t.Errorf("MoveNo at %d,%d = %d, want %d", x, y, got, want[[2]int{x, y}])
			}
		}
	}
	if b := g.Position(1); b.MoveNo[0] != 1 {
		t.Errorf("MoveNo of the first move = %d, want 1", b.MoveNo[0])
	}
}

func TestGoPositionClamp(t *testing.T) {
	g := mustParseSGF(t, "(;SZ[9]AB[aa];B[bb];W[cc];B[dd])")
	if g.Steps() != 3 {
		t.Fatalf("Steps = %d, want 3", g.Steps())
	}
	for _, c := range []struct{ n, same, stones int }{{-1, 0, 1}, {-1000, 0, 1}, {4, 3, 4}, {1 << 30, 3, 4}, {2, 2, 3}} {
		b := g.Position(c.n)
		if !reflect.DeepEqual(b, g.Position(c.same)) {
			t.Errorf("Position(%d) differs from Position(%d)", c.n, c.same)
		}
		if black, white := goStones(b); black+white != c.stones {
			t.Errorf("Position(%d) has %d stones, want %d", c.n, black+white, c.stones)
		}
	}
	b := g.Position(0)
	if b.Size != 9 || len(b.Cells) != 81 || len(b.MoveNo) != 81 {
		t.Errorf("board: Size = %d, %d cells, %d move numbers", b.Size, len(b.Cells), len(b.MoveNo))
	}
	// A game without nodes still gives an empty board.
	empty := (&GoGame{Size: 9}).Position(5)
	if black, white := goStones(empty); (&GoGame{}).Steps() != 0 || len(empty.Cells) != 81 || black+white != 0 {
		t.Errorf("empty game: %+v", empty)
	}
}

func TestGoTitle(t *testing.T) {
	cases := []struct {
		g    GoGame
		want string
	}{
		{GoGame{Name: "Final", Black: "Ann", White: "Bob"}, "Final"},
		{GoGame{Black: "Ann", White: "Bob"}, "Ann vs Bob"},
		{GoGame{Black: "黑方", White: "白方"}, "黑方 vs 白方"},
		{GoGame{Black: "Ann"}, "Ann"},
		{GoGame{White: "Bob"}, "Bob"},
		{GoGame{Event: "Cup"}, ""},
	}
	for _, c := range cases {
		if got := c.g.Title(); got != c.want {
			t.Errorf("Title of %+v = %q, want %q", c.g, got, c.want)
		}
	}
}

func TestDecodeGBK(t *testing.T) {
	if len(gbkTable) != 126*191*2 {
		t.Fatalf("gbk.bin has %d bytes, want %d", len(gbkTable), 126*191*2)
	}
	cases := []struct {
		name string
		in   []byte
		want string
	}{
		{"empty", nil, ""},
		{"ascii", []byte("SZ[19]\n"), "SZ[19]\n"},
		{"weiqi", []byte{0xCE, 0xA7, 0xC6, 0xE5}, "围棋"},
		{"mixed", []byte{'P', 'B', '[', 0xBA, 0xDA, ']', 0xA3, 0xAC}, "PB[黑]，"},
		{"first code and last hanzi", []byte{0x81, 0x40, 0xF7, 0xFE}, "丂齄"},
		{"trail byte that is a backslash", []byte{0xD5, 0x5C, ']'}, "誠]"},
		{"cut-off lead byte", []byte{'a', 0xCE}, "a\uFFFD"},
		{"lead byte before ASCII", []byte{0xCE, '1', '2'}, "\uFFFD12"},
		{"unused trail 0x7F", []byte{0xCE, 0x7F, 'x'}, "\uFFFD\x7Fx"},
		{"unmapped pair", []byte{0xA2, 0xA0, 'x'}, "\uFFFDx"},
		{"bytes outside GBK", []byte{0x80, 0xFF, 'x'}, "\uFFFD\uFFFDx"},
	}
	for _, c := range cases {
		if got := DecodeGBK(c.in); got != c.want {
			t.Errorf("%s: DecodeGBK(% X) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestSGFEncoding(t *testing.T) {
	// "(;SZ[9]PB[围棋]PW[誠]C[棋];B[aa])" in GBK; 誠 ends in a backslash byte.
	gbk := []byte("(;SZ[9]PB[\xCE\xA7\xC6\xE5]PW[\xD5\x5C]C[\xC6\xE5];B[aa])")
	g, err := ParseSGF(gbk)
	if err != nil {
		t.Fatal(err)
	}
	if g.Black != "围棋" || g.White != "誠" || g.Nodes[0].Comment != "棋" || g.Steps() != 1 {
		t.Errorf("GBK input: Black = %q, White = %q, comment = %q, Steps = %d", g.Black, g.White, g.Nodes[0].Comment, g.Steps())
	}
	// The same text in UTF-8, with and without a byte order mark.
	for _, bom := range []string{"", "\xEF\xBB\xBF"} {
		g := mustParseSGF(t, bom+"(;SZ[9]CA[gb2312]PB[围棋]PW[誠];B[aa])")
		if g.Black != "围棋" || g.White != "誠" {
			t.Errorf("UTF-8 input (BOM %q): Black = %q, White = %q", bom, g.Black, g.White)
		}
	}
}

func TestSGFFixtures(t *testing.T) {
	cases := []struct {
		file                    string
		size, steps, moves, ha  int
		name, black, white      string
		blackRank, whiteRank    string
		komi, result            string
		stonesB, stonesW        int
		capB, capW              int
		lastX, lastY            int
		lastPass                bool
		setupStones, variations int // setup stones in the root, sum of Variations
	}{
		{file: "Lesson game - 9x9.sgf", size: 9, steps: 29, moves: 29,
			name: "Lesson game - 9x9", black: "Student", white: "Teacher", blackRank: "20k", whiteRank: "2d",
			komi: "5.5", result: "W+2.5", stonesB: 14, stonesW: 12, capB: 1, lastX: -1, lastY: -1, lastPass: true},
		{file: "示范对局 - 十九路.sgf", size: 19, steps: 60, moves: 60, ha: 2,
			name: "示范对局 - 十九路", black: "林小雨", white: "周老师", blackRank: "5级", whiteRank: "3段",
			komi: "0.5", stonesB: 31, stonesW: 30, lastX: -1, lastY: -1, lastPass: true, setupStones: 2, variations: 1},
		{file: "gbk-sample.sgf", size: 19, steps: 20, moves: 20,
			name: "友谊赛第一局", black: "陈明远", white: "林誠", blackRank: "2段", whiteRank: "3段",
			komi: "7.5", stonesB: 10, stonesW: 10, lastX: 9, lastY: 9},
	}
	for _, c := range cases {
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "fixtures", "go", c.file))
		if err != nil {
			t.Fatal(err)
		}
		g, err := ParseSGF(data)
		if err != nil {
			t.Errorf("%s: %v", c.file, err)
			continue
		}
		if g.Size != c.size || g.Steps() != c.steps || g.MoveCount() != c.moves || g.Handicap != c.ha {
			t.Errorf("%s: Size = %d, Steps = %d, MoveCount = %d, Handicap = %d", c.file, g.Size, g.Steps(), g.MoveCount(), g.Handicap)
		}
		if g.Name != c.name || g.Title() != c.name || g.Black != c.black || g.White != c.white {
			t.Errorf("%s: Name = %q, Black = %q, White = %q", c.file, g.Name, g.Black, g.White)
		}
		if g.BlackRank != c.blackRank || g.WhiteRank != c.whiteRank || g.Komi != c.komi || g.Result != c.result {
			t.Errorf("%s: ranks %q, %q, Komi = %q, Result = %q", c.file, g.BlackRank, g.WhiteRank, g.Komi, g.Result)
		}
		if g.Event == "" || g.Date == "" {
			t.Errorf("%s: Event = %q, Date = %q", c.file, g.Event, g.Date)
		}
		variations := 0
		for _, n := range g.Nodes {
			variations += n.Variations
		}
		if n := len(g.Nodes[0].AddBlack) + len(g.Nodes[0].AddWhite); n != c.setupStones || variations != c.variations {
			t.Errorf("%s: %d setup stones, %d variations", c.file, n, variations)
		}
		b := g.Position(g.Steps())
		if black, white := goStones(b); black != c.stonesB || white != c.stonesW {
			t.Errorf("%s: %d black and %d white stones, want %d and %d", c.file, black, white, c.stonesB, c.stonesW)
		}
		if b.CapturedBy != [3]int{GoBlack: c.capB, GoWhite: c.capW} {
			t.Errorf("%s: CapturedBy = %v", c.file, b.CapturedBy)
		}
		if b.LastX != c.lastX || b.LastY != c.lastY || b.LastPass != c.lastPass {
			t.Errorf("%s: last = %d,%d pass %v", c.file, b.LastX, b.LastY, b.LastPass)
		}
		if black, white := goStones(g.Position(0)); black+white != c.setupStones {
			t.Errorf("%s: Position(0) has %d stones, want %d", c.file, black+white, c.setupStones)
		}
	}

	// Details of single nodes.
	read := func(file string) *GoGame {
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "fixtures", "go", file))
		if err != nil {
			t.Fatal(err)
		}
		g, err := ParseSGF(data)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	g := read("Lesson game - 9x9.sgf")
	if n := g.Nodes[18]; !reflect.DeepEqual(n.Marks, []GoMark{{3, 7, "triangle", ""}, {2, 7, "label", "A"}, {3, 8, "label", "B"}}) {
		t.Errorf("9x9 node 18: marks = %v", n.Marks)
	}
	if c := g.Nodes[20].Comment; !strings.HasSuffix(c, "[it could not escape anyway].") {
		t.Errorf("9x9 node 20: comment = %q", c)
	}
	if c := g.Nodes[0].Comment; strings.Count(c, "\n") != 1 {
		t.Errorf("9x9 root comment = %q, want two lines", c)
	}
	// The stone captured by move 21 is gone, then Black fills the point with move 25.
	if b := g.Position(20); goCell(b, 3, 7) != GoWhite || b.CapturedBy[GoBlack] != 0 {
		t.Errorf("9x9 step 20: cell %d, CapturedBy = %v", goCell(b, 3, 7), b.CapturedBy)
	}
	if b := g.Position(21); goCell(b, 3, 7) != GoEmpty || b.CapturedBy[GoBlack] != 1 {
		t.Errorf("9x9 step 21: cell %d, CapturedBy = %v", goCell(b, 3, 7), b.CapturedBy)
	}
	if b := g.Position(25); goCell(b, 3, 7) != GoBlack || b.MoveNo[7*9+3] != 25 {
		t.Errorf("9x9 step 25: cell %d, move number %d", goCell(b, 3, 7), b.MoveNo[7*9+3])
	}

	g = read("示范对局 - 十九路.sgf")
	if n := g.Nodes[23]; n.Variations != 1 || n.Color != GoWhite || n.X != 11 || n.Y != 2 ||
		!reflect.DeepEqual(n.Marks, []GoMark{{10, 2, "label", "A"}, {11, 3, "label", "B"}}) ||
		n.Comment != "白棋打入上边。\n黑棋可以在A位挡，也可以在B位压。" {
		t.Errorf("19x19 node 23 = %+v", n)
	}
	if n := g.Nodes[24]; n.Color != GoBlack || n.X != 10 || n.Y != 2 || n.Comment != "实战黑棋选择A位。" {
		t.Errorf("19x19 node 24 = %+v, want the first branch", n)
	}
	if n := g.Nodes[60]; !n.Pass || n.Color != GoBlack {
		t.Errorf("19x19 node 60 = %+v, want a black pass", n)
	}
	if want := [][2]int{{15, 3}, {3, 15}}; !reflect.DeepEqual(g.Nodes[0].AddBlack, want) {
		t.Errorf("19x19 handicap stones = %v, want %v", g.Nodes[0].AddBlack, want)
	}

	g = read("gbk-sample.sgf")
	if c := g.Nodes[5].Comment; c != "黑棋以星、小目开局，再守一个无忧角。" {
		t.Errorf("GBK node 5: comment = %q", c)
	}
}

// goBenchGame builds a 19x19 game of the given number of moves, each on a
// free point picked by a fixed pseudo-random sequence.
func goBenchGame(steps int) *GoGame {
	g := &GoGame{Size: 19, Nodes: make([]GoNode, 1, steps+1)}
	seed := uint32(1)
	for len(g.Nodes) <= steps {
		b := g.Position(g.Steps())
		for {
			seed = seed*1664525 + 1013904223
			p := int(seed>>8) % len(b.Cells)
			if b.Cells[p] == GoEmpty {
				g.Nodes = append(g.Nodes, GoNode{Color: GoBlack + len(g.Nodes)%2, X: p % 19, Y: p / 19})
				break
			}
		}
	}
	return g
}

func TestGoPositionAllocs(t *testing.T) {
	g := goBenchGame(250)
	b := g.Position(250)
	if black, white := goStones(b); black+white+b.CapturedBy[GoBlack]+b.CapturedBy[GoWhite] != 250 {
		t.Errorf("stones %d + %d and captures %v do not add up to 250 moves", black, white, b.CapturedBy)
	}
	if b.CapturedBy[GoBlack]+b.CapturedBy[GoWhite] == 0 {
		t.Error("the benchmark game has no captures")
	}
	// Only the two slices of the board are allocated.
	if n := testing.AllocsPerRun(50, func() { g.Position(250) }); n > 2 {
		t.Errorf("Position allocates %v times per call, want at most 2", n)
	}
}

func BenchmarkGoPosition(b *testing.B) {
	g := goBenchGame(250)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		g.Position(250)
	}
}

func BenchmarkParseSGF(b *testing.B) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "fixtures", "go", "示范对局 - 十九路.sgf"))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := ParseSGF(data); err != nil {
			b.Fatal(err)
		}
	}
}
