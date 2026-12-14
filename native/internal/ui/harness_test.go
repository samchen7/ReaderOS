package ui

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode"

	"readeros/internal/core"
	"readeros/internal/fixture"
	"readeros/internal/hal"
	"readeros/internal/library"
	"readeros/internal/store"
)

type memLog struct{ errors []string }

func (m *memLog) Info(scope, msg string, kv ...any) {}
func (m *memLog) Error(scope, msg string, kv ...any) {
	m.errors = append(m.errors, scope+": "+msg+" "+strings.TrimSpace(strings.Join(strs(kv), " ")))
}

func strs(kv []any) []string {
	out := make([]string, len(kv))
	for i, v := range kv {
		if s, ok := v.(string); ok {
			out[i] = s
		} else {
			out[i] = "?"
		}
	}
	return out
}

func repoRoot(t testing.TB) string {
	_, file, _, _ := runtime.Caller(0)
	dir := filepath.Dir(file)
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "fixtures", "books")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatal("fixtures not found")
	return ""
}

type harness struct {
	t    *testing.T
	app  *App
	disp *hal.SimDisplay
	in   *hal.SimInput
	lib  *library.Library
	sim  *hal.Sim
	log  *memLog
	dir  string
	data *store.Store

	lastTapAt time.Time
	lastTap   image.Point
	allowErr  bool
	suspends  int // suspends of the simulated SoC that were woken with resume
	stopped   bool
	env       func(*Env) // optional tweak of the environment before the app starts
}

type hopts struct {
	empty  bool   // start without books
	extras bool   // also seed the sample copybooks and cover pictures
	dir    string // reuse a device directory (restart tests)
	noScan bool
	env    func(*Env)
}

func newHarness(t *testing.T, o hopts) *harness {
	root := repoRoot(t)
	helper := filepath.Join(root, "build", "bin", "host", "readeros-pdf")
	if _, err := os.Stat(helper); err != nil {
		t.Skip("host PDF helper not built: run scripts/device/build.sh host")
	}
	h := &harness{t: t, dir: o.dir, log: &memLog{}}
	fresh := h.dir == ""
	if fresh {
		h.dir = t.TempDir()
	}
	books := filepath.Join(h.dir, "Books")
	_ = os.MkdirAll(books, 0o755)
	if fresh && !o.empty {
		if err := fixture.Seed(books, filepath.Join(root, "fixtures"), o.extras); err != nil {
			t.Fatal(err)
		}
	}
	h.data, _ = store.New(filepath.Join(h.dir, "data"))
	cache, _ := store.New(filepath.Join(h.dir, "cache"))
	h.disp = hal.NewSimDisplay(1264, 1680, 8)
	h.in = hal.NewSimInput()
	var sys *hal.System
	sys, h.sim = hal.NewSimSystem(hal.Config{"SIM_WIFI_NETWORKS": filepath.Join(root, "fixtures", "hardware", "wifi-networks.json")}, filepath.Join(h.dir, "hw"))
	var app *App
	lib, err := library.Open(library.Options{Data: h.data, Cache: cache, BooksDir: books, ExportsDir: filepath.Join(h.dir, "Exports"), Helper: helper, Log: h.log,
		OnChange: func(reason string) {
			if app != nil {
				app.OnLibraryChange(reason)
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	h.lib = lib
	if !o.noScan {
		lib.Scan("boot")
		lib.WaitIndexed()
	}
	env := Env{Display: h.disp, Input: h.in, HW: DirectHardware{sys}, Lib: lib, Data: h.data, Log: h.log, Version: "test", Helper: helper,
		SSHInfo: func(hal.Snapshot) string { return "SSH：root@192.168.15.244" }}
	if o.env != nil {
		o.env(&env)
	}
	app = New(env)
	app.sleepHold = 30 * time.Millisecond // the panel of the tests needs no time
	h.app = app
	app.Start()
	h.settle()
	t.Cleanup(func() {
		if h.stopped {
			return
		}
		h.settle()
		app.Stop()
		lib.WaitIndexed()
		if !h.allowErr && len(h.log.errors) > 0 {
			t.Errorf("errors were logged: %v", h.log.errors)
		}
		if m := app.Metrics; m.OverlaysOpened != m.OverlaysClosed+len(app.overlays) {
			t.Errorf("overlay accounting: opened %d closed %d open %d", m.OverlaysOpened, m.OverlaysClosed, len(app.overlays))
		}
		if !h.allowErr && app.Metrics.Recovered > 0 {
			t.Errorf("the UI recovered from %d panics", app.Metrics.Recovered)
		}
	})
	return h
}

// settle runs the UI until no work is left.
func (h *harness) settle() {
	h.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	idle := 0
	for idle < 4 {
		h.app.Step()
		// While asleep the suspend call is outstanding until the device wakes.
		sleeping := h.app.asleep && h.app.pending.Load() == 1 && len(h.app.post) == 0 && len(h.in.Events()) == 0
		if h.app.Busy() && !sleeping {
			idle = 0
		} else {
			idle++
		}
		time.Sleep(2 * time.Millisecond)
		if time.Now().After(deadline) {
			h.t.Fatal("UI did not settle")
		}
	}
}

// waitSuspended runs the UI until the hardware was asked to suspend n times
// (the sleep screen is held on the panel for a moment first).
func (h *harness) waitSuspended(n int) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.sim.State().Suspends < n {
		if time.Now().After(deadline) {
			h.t.Fatalf("the SoC was suspended %d times, want %d", h.sim.State().Suspends, n)
		}
		h.app.Step()
		time.Sleep(2 * time.Millisecond)
	}
}

// wakeUp is the power key on a sleeping device: the SoC was stopped, the key
// makes the kernel resume, then the key press itself arrives.
func (h *harness) wakeUp() {
	h.t.Helper()
	h.resume()
	h.key(hal.KeyPower)
	h.waitAwake()
}

// resume is the kernel waking up on its own account (lid, timer, key).
func (h *harness) resume() {
	h.t.Helper()
	if !h.app.asleep {
		h.t.Fatal("resume: the UI is not asleep")
	}
	for !h.app.suspending { // the sleep screen is still being held
		h.app.Step()
		time.Sleep(2 * time.Millisecond)
	}
	h.suspends++
	h.waitSuspended(h.suspends)
	h.sim.Wake()
}

// waitAwake runs the UI until it left the sleep screen.
func (h *harness) waitAwake() {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.app.asleep {
		if time.Now().After(deadline) {
			h.t.Fatal("the UI did not wake up")
		}
		h.app.Step()
		time.Sleep(2 * time.Millisecond)
	}
	h.settle()
}

// waitOverlay runs the UI until the overlay is on top (results of timers).
func (h *harness) waitOverlay(id string) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.app.TopOverlay() != id {
		if time.Now().After(deadline) {
			h.t.Fatalf("overlay %q did not open (top: %q)", id, h.app.TopOverlay())
		}
		h.app.Step()
		time.Sleep(2 * time.Millisecond)
	}
	h.settle()
}

func (h *harness) phys(x, y int) (int, int) {
	switch h.disp.Rotation() {
	case 90:
		return 1264 - 1 - y, x
	case 180:
		return 1264 - 1 - x, 1680 - 1 - y
	case 270:
		return y, 1680 - 1 - x
	}
	return x, y
}

func (h *harness) touch(kind hal.EventKind, x, y int) {
	px, py := h.phys(x, y)
	h.in.Inject(hal.InputEvent{Kind: kind, X: px, Y: py})
}

func (h *harness) tapXY(x, y int) {
	h.t.Helper()
	p := image.Pt(x, y)
	// A person's deliberate second tap on the same spot is slower than finger bounce.
	if d := p.Sub(h.lastTap); time.Since(h.lastTapAt) < 400*time.Millisecond && d.X*d.X+d.Y*d.Y < 48*48 {
		time.Sleep(400*time.Millisecond - time.Since(h.lastTapAt))
	}
	time.Sleep(3 * time.Millisecond) // later than the last screen change
	h.touch(hal.TouchDown, x, y)
	h.touch(hal.TouchUp, x, y)
	h.lastTap, h.lastTapAt = p, time.Now()
	h.settle()
}

func (h *harness) rect(id string) (image.Rectangle, bool) {
	// the topmost region with this id wins
	for i := len(h.app.hits) - 1; i >= 0; i-- {
		if h.app.hits[i].id == id {
			return h.app.hits[i].r, true
		}
	}
	return image.Rectangle{}, false
}

func (h *harness) has(id string) bool {
	h.reveal(id)
	_, ok := h.rect(id)
	return ok
}

// settingsGroup is the page of the settings a control is on ("" for
// controls that are not in the settings).
func settingsGroup(id string) string {
	switch {
	case strings.HasPrefix(id, "brightness:"), strings.HasPrefix(id, "display:"):
		return setDisplay
	case strings.HasPrefix(id, "wifi:"), strings.HasPrefix(id, "usb:"):
		return setNetwork
	case strings.HasPrefix(id, "power:"), strings.HasPrefix(id, "system:"), id == "lock:change", id == "lock:off":
		return setDevice
	}
	return ""
}

// enterRecovery puts the interface into the recovery mode. Nothing on the
// device leads there by choice: it is where the interface goes when it
// cannot go on.
func (h *harness) enterRecovery() {
	h.t.Helper()
	h.app.dispatch(core.NavEvent{Type: core.EvExit, Confirmed: true})
	h.settle()
	if h.state().Mode != "recovery" {
		h.t.Fatalf("recovery mode not entered: %+v", h.state())
	}
}

// reveal opens the page of the settings a control is on, as a person looking
// for it would.
func (h *harness) reveal(id string) {
	g := settingsGroup(id)
	if g == "" || h.app.set.group == g || h.app.nav.View != core.ViewSettings || h.app.nav.Mode != core.ModeReaderOS {
		return
	}
	if _, ok := h.rect(id); ok {
		return
	}
	if r, ok := h.rect("settings:" + g); ok {
		h.tapXY((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2)
	}
}

func (h *harness) tap(id string) {
	h.t.Helper()
	h.reveal(id)
	r, ok := h.rect(id)
	if !ok {
		var ids []string
		for _, hit := range h.app.hits {
			ids = append(ids, hit.id)
		}
		h.shot("missing-" + strings.ReplaceAll(id, ":", "_"))
		h.t.Fatalf("no touch region %q on screen; have %v", id, ids)
	}
	h.tapXY((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2)
}

func (h *harness) key(k hal.Key) {
	h.in.Inject(hal.InputEvent{Kind: hal.KeyDown, Key: k})
	h.in.Inject(hal.InputEvent{Kind: hal.KeyUp, Key: k})
	h.settle()
}

// longPress holds a finger down; the caller ends the gesture with release.
func (h *harness) longPress(x, y int) {
	time.Sleep(3 * time.Millisecond)
	h.touch(hal.TouchDown, x, y)
	h.settle()
	time.Sleep((longPressMs + 80) * time.Millisecond)
	h.settle()
}

func (h *harness) release(x, y int) {
	h.touch(hal.TouchUp, x, y)
	h.settle()
}

func (h *harness) typeText(overlay, text string) {
	h.t.Helper()
	for _, r := range text {
		id := overlay + ":key:" + string(r)
		if r == ' ' {
			id = overlay + ":key:space"
		}
		if !h.has(id) && unicode.IsLetter(r) {
			if !h.has(overlay + ":key:shift") {
				h.tap(overlay + ":key:mode") // symbols -> letters
			}
			if !h.has(id) {
				h.tap(overlay + ":key:shift")
			}
		} else if !h.has(id) {
			h.tap(overlay + ":key:mode")
		}
		h.tap(id)
	}
}

func (h *harness) state() State { return h.app.State() }

func (h *harness) bookID(title string) string {
	h.t.Helper()
	for _, c := range h.lib.List() {
		if strings.Contains(c.Title, title) {
			return c.ID
		}
	}
	h.t.Fatalf("book %q not in the library", title)
	return ""
}

func (h *harness) openBook(title string) string {
	h.t.Helper()
	id := h.bookID(title)
	if s := h.state(); s.View != "library" {
		h.t.Fatalf("openBook from %s", s.View)
	}
	// the book is on the shelf of its type, perhaps not on its first page
	for _, typ := range append([]string{""}, categoryTypes...) {
		if h.has("book:" + id) {
			break
		}
		if typ != "" {
			h.tap("category:" + typ)
		}
		for i := 0; !h.has("book:"+id) && h.has("library:next") && i < 3; i++ {
			h.tap("library:next")
		}
	}
	h.tap("book:" + id)
	if h.state().View == "detail" { // a game record opens from its list at once
		h.tap("detail:read")
	}
	if s := h.state(); s.View != "reader" || s.Loading {
		h.t.Fatalf("reader did not open: %+v", s)
	}
	return id
}

// shot saves the simulated panel as PNG when READEROS_SHOTS is set.
func (h *harness) shot(name string) {
	dir := os.Getenv("READEROS_SHOTS")
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		return
	}
	defer f.Close()
	_ = png.Encode(f, h.disp.Screen())
}

// darkPixels counts dark pixels of the panel inside a logical rectangle.
func (h *harness) darkPixels(r image.Rectangle) int {
	scr := h.disp.Screen()
	p := hal.ToPhysical(r, 1264, 1680, h.disp.Rotation())
	n := 0
	for y := p.Min.Y; y < p.Max.Y; y++ {
		for x := p.Min.X; x < p.Max.X; x++ {
			if scr.Pix[y*scr.Stride+x] < 0x60 {
				n++
			}
		}
	}
	return n
}

// stop shuts the UI down like a power-off (used by restart tests).
func (h *harness) stop() {
	h.settle()
	h.app.Stop()
	h.lib.WaitIndexed()
	h.stopped = true
	if len(h.log.errors) > 0 && !h.allowErr {
		h.t.Errorf("errors were logged: %v", h.log.errors)
	}
}

// swipe drags a finger horizontally across the middle of the screen.
func (h *harness) swipe(left bool) {
	s := h.state()
	y := s.Height / 2
	x0, x1 := s.Width*3/4, s.Width/4
	if !left {
		x0, x1 = x1, x0
	}
	time.Sleep(3 * time.Millisecond)
	h.touch(hal.TouchDown, x0, y)
	for i := 1; i <= 6; i++ {
		h.touch(hal.TouchMove, x0+(x1-x0)*i/6, y)
	}
	h.touch(hal.TouchUp, x1, y)
	h.settle()
}

// textPos finds text on the current reader page and returns the screen
// positions of its first and last character.
func (h *harness) textPos(text string) (image.Point, image.Point) {
	h.t.Helper()
	v := &h.app.rd
	if v.cur == nil {
		h.t.Fatal("no page shown")
	}
	want := []rune(text)
	chars := v.cur.chars
	for i := 0; i+len(want) <= len(chars); i++ {
		ok := true
		for j, r := range want {
			if chars[i+j].R != r {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		c := func(k int) image.Point {
			ch := chars[k]
			ox, oy, sw, sh := v.origin()
			return image.Pt(ox+int((float64(ch.X0)+float64(ch.X1))/2*sw), oy+int((float64(ch.Y0)+float64(ch.Y1))/2*sh))
		}
		return c(i), c(i + len(want) - 1)
	}
	var sb strings.Builder
	for _, ch := range chars {
		sb.WriteRune(ch.R)
	}
	h.t.Fatalf("text %q not on page %d: %.200q", text, v.page, sb.String())
	return image.Point{}, image.Point{}
}

// selectText long-presses the first word and drags to the last character.
func (h *harness) selectText(from, to string) {
	h.t.Helper()
	a, _ := h.textPos(from)
	_, b := h.textPos(to)
	h.longPress(a.X, a.Y)
	if !h.state().Selecting {
		h.t.Fatalf("long press on %q did not start a selection", from)
	}
	for i := 1; i <= 4; i++ {
		h.touch(hal.TouchMove, a.X+(b.X-a.X)*i/4, a.Y+(b.Y-a.Y)*i/4)
	}
	h.settle()
	h.release(b.X, b.Y)
}

// drawStroke draws one handwriting stroke through the given points.
func (h *harness) drawStroke(pts ...image.Point) {
	time.Sleep(3 * time.Millisecond)
	h.touch(hal.TouchDown, pts[0].X, pts[0].Y)
	for _, p := range pts[1:] {
		h.touch(hal.TouchMove, p.X, p.Y)
	}
	last := pts[len(pts)-1]
	h.touch(hal.TouchUp, last.X, last.Y)
	h.settle()
}

func (h *harness) pageText() string {
	var sb strings.Builder
	if h.app.rd.cur != nil {
		for _, ch := range h.app.rd.cur.chars {
			sb.WriteRune(ch.R)
		}
	}
	return sb.String()
}

// modes lists the refresh modes of the panel updates since index from.
func (h *harness) modes(from int) []hal.RefreshMode {
	var out []hal.RefreshMode
	for _, u := range h.disp.Updates()[from:] {
		out = append(out, u.Mode)
	}
	return out
}

// openToolbar makes sure the reader toolbar is shown.
func (h *harness) openToolbar() {
	h.t.Helper()
	for i := 0; i < 3 && !h.state().Toolbar; i++ {
		s := h.state()
		h.tapXY(s.Width/2, s.Height/2)
	}
	if !h.state().Toolbar {
		h.t.Fatalf("toolbar did not open: %+v", h.state())
	}
}
