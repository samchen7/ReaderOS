// preview: the ReaderOS interface in a browser, for working on the UI.
//
// It runs the same UI code as the device, in one process, on the simulated
// hardware layer, and serves the panel content over HTTP on this computer:
// a click is a touch, the arrow keys are the page keys. Layout, fonts and
// sizes are pixel for pixel those of the device; what cannot be seen here is
// the e-ink panel itself (ghosting, flashing, gray levels).
//
// Start it with scripts/preview.sh, which also rebuilds after a source change.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"readeros/internal/dict"
	"readeros/internal/fixture"
	"readeros/internal/hal"
	"readeros/internal/i18n"
	"readeros/internal/library"
	"readeros/internal/store"
	"readeros/internal/ui"
	"readeros/internal/vault"
)

//go:embed page.html
var page []byte

// termLog prints the UI log to the terminal.
type termLog struct{ mu sync.Mutex }

func (l *termLog) line(level, scope, msg string, kv []any) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %-5s %s: %s", time.Now().Format("15:04:05"), level, scope, msg)
	for i := 0; i+1 < len(kv); i += 2 {
		fmt.Fprintf(&b, " %v=%q", kv[i], fmt.Sprint(kv[i+1]))
	}
	l.mu.Lock()
	fmt.Println(b.String())
	l.mu.Unlock()
}
func (l *termLog) Info(scope, msg string, kv ...any)  { l.line("info", scope, msg, kv) }
func (l *termLog) Error(scope, msg string, kv ...any) { l.line("ERROR", scope, msg, kv) }

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "preview:", err)
		os.Exit(1)
	}
}

func run() error {
	root := flag.String("root", "..", "project directory (the one that holds native/, fixtures/, build/)")
	addr := flag.String("addr", "127.0.0.1:8138", "address to listen on (this computer only)")
	dir := flag.String("dir", "", "working directory of the simulated device (default ROOT/build/preview)")
	fresh := flag.Bool("fresh", false, "forget settings, reading positions and notes of earlier runs")
	flag.Parse()

	abs, err := filepath.Abs(*root)
	if err != nil {
		return err
	}
	if *dir == "" {
		*dir = filepath.Join(abs, "build", "preview")
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("the preview has no access control: -addr must be an address of this computer (127.0.0.1)")
	}
	helper := filepath.Join(abs, "build", "bin", "host", "readeros-pdf")
	if _, err := os.Stat(helper); err != nil {
		return fmt.Errorf("the PDF helper for this computer is missing (%s): run scripts/device/build-mupdf.sh host and scripts/device/build-pdfhelper.sh host", helper)
	}
	if *fresh {
		for _, sub := range []string{"data", "cache", "hw", "Exports"} {
			if err := os.RemoveAll(filepath.Join(*dir, sub)); err != nil {
				return err
			}
		}
		_ = os.Remove(filepath.Join(*dir, "lock.json"))
		_ = os.Remove(filepath.Join(*dir, "lock.json.attempts"))
	}
	books := filepath.Join(*dir, "Books")
	if err := seedBooks(books, filepath.Join(abs, "fixtures")); err != nil {
		return err
	}

	log := &termLog{}
	data, err := store.New(filepath.Join(*dir, "data"))
	if err != nil {
		return err
	}
	cache, err := store.New(filepath.Join(*dir, "cache"))
	if err != nil {
		return err
	}
	disp := hal.NewSimDisplay(1264, 1680, 8)
	in := hal.NewSimInput()
	sys, sim := hal.NewSimSystem(hal.Config{"SIM_WIFI_NETWORKS": filepath.Join(abs, "fixtures", "hardware", "wifi-networks.json")}, filepath.Join(*dir, "hw"))
	sim.SuspendLimit = 24 * time.Hour // the sleep screen stays until the power key

	var app *ui.App
	lib, err := library.Open(library.Options{Data: data, Cache: cache, BooksDir: books, ExportsDir: filepath.Join(*dir, "Exports"), Helper: helper, Log: log,
		OnChange: func(reason string) {
			if app != nil {
				app.OnLibraryChange(reason)
			}
		}})
	if err != nil {
		return err
	}
	lib.Scan("boot")
	app = ui.New(ui.Env{Display: disp, Input: in, HW: ui.DirectHardware{Sys: sys}, Lib: lib, Data: data, Log: log, Version: "preview", Helper: helper,
		Dict:          dict.NewSet(filepath.Join(abs, "fixtures", "dictionaries")),
		SSHInfo:       func(hal.Snapshot) string { return i18n.T("SSH：") + "root@192.168.15.244" + i18n.T("（USB）") },
		SystemAction:  func(action string) error { return errors.New("预览中不可用：" + action) },
		LockFile:      filepath.Join(*dir, "lock.json"),
		PowerOffImage: filepath.Join(abs, "device", "assets", "poweroff.png")})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	uiDone := make(chan struct{})
	go func() { _ = app.Run(ctx); close(uiDone) }()

	p := &preview{app: app, disp: disp, in: in, sim: sim, started: time.Now().UnixNano()}
	mux := http.NewServeMux()
	mux.HandleFunc("/", p.index)
	mux.HandleFunc("/frame.png", p.frame)
	mux.HandleFunc("/wait", p.wait)
	mux.HandleFunc("/touch", p.touch)
	mux.HandleFunc("/key", p.key)
	srv := &http.Server{Addr: *addr, Handler: mux}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		stop()
		<-uiDone
		return err
	}
	fmt.Printf("ReaderOS preview: http://%s/   (books: %s)\n", *addr, books)
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-uiDone
	return nil
}

// seedBooks fills an empty book directory with the sample library: books,
// piano scores, copybooks, game records and cover pictures, each in its folder.
func seedBooks(books, fixtures string) error {
	if err := os.MkdirAll(books, 0o755); err != nil {
		return err
	}
	have, err := os.ReadDir(books)
	if err != nil || len(have) > 0 {
		return err
	}
	if err := fixture.Seed(books, fixtures, true); err != nil {
		return err
	}
	// the gallery with its folders: a plain one and a locked one, which
	// fixture.DemoPassword opens
	return fixture.SeedGallery(books, fixtures, vault.DefaultIter)
}

type preview struct {
	app     *ui.App
	disp    *hal.SimDisplay
	in      *hal.SimInput
	sim     *hal.Sim
	started int64 // tells the page that the program was restarted
}

func (p *preview) index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(page)
}

// screen returns the panel content turned to the orientation of the interface.
func (p *preview) screen() *image.Gray {
	phys := p.disp.Screen()
	rot := p.disp.Rotation()
	pw, ph := phys.Rect.Dx(), phys.Rect.Dy()
	if rot%360 == 0 {
		return phys
	}
	lw, lh := hal.LogicalSize(pw, ph, rot)
	out := image.NewGray(image.Rect(0, 0, lw, lh))
	for y := 0; y < ph; y++ {
		for x := 0; x < pw; x++ {
			lx, ly := hal.Transform(x, y, pw, ph, rot)
			out.Pix[ly*out.Stride+lx] = phys.Pix[y*phys.Stride+x]
		}
	}
	return out
}

func (p *preview) frame(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	_ = enc.Encode(w, p.screen())
}

type status struct {
	Run      int64    `json:"run"`
	Seq      int      `json:"seq"`
	Width    int      `json:"width"`
	Height   int      `json:"height"`
	Full     int      `json:"full"`
	Page     int      `json:"page"`
	UI       int      `json:"ui"`
	Fast     int      `json:"fast"`
	State    ui.State `json:"state"`
	HasState bool     `json:"hasState"`
}

func (p *preview) status() status {
	info := p.disp.Info()
	w, h := p.disp.Size()
	return status{Run: p.started, Seq: info.UpdatesFull + info.UpdatesPartial + info.UpdatesUI + info.UpdatesFast, Width: w, Height: h,
		Full: info.UpdatesFull, Page: info.UpdatesPartial, UI: info.UpdatesUI, Fast: info.UpdatesFast}
}

// wait answers when the panel changed since the update count the page knows
// (or after a while, so that the page notices a program that went away).
func (p *preview) wait(w http.ResponseWriter, r *http.Request) {
	known, _ := strconv.Atoi(r.URL.Query().Get("seq"))
	run, _ := strconv.ParseInt(r.URL.Query().Get("run"), 10, 64)
	deadline := time.Now().Add(20 * time.Second)
	st := p.status()
	for st.Seq == known && run == p.started && time.Now().Before(deadline) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(25 * time.Millisecond):
		}
		st = p.status()
	}
	st.HasState = p.app.Do(func() { st.State = p.app.State() }, time.Second)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(st)
}

// touch takes a position in interface coordinates, as the page shows them.
func (p *preview) touch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	kind, ok := map[string]hal.EventKind{"down": hal.TouchDown, "move": hal.TouchMove, "up": hal.TouchUp}[q.Get("kind")]
	x, errX := strconv.Atoi(q.Get("x"))
	y, errY := strconv.Atoi(q.Get("y"))
	if !ok || errX != nil || errY != nil {
		http.Error(w, "kind=down|move|up x=N y=N", http.StatusBadRequest)
		return
	}
	lw, lh := p.disp.Size()
	x, y = min(max(x, 0), lw-1), min(max(y, 0), lh-1)
	info := p.disp.Info()
	ph := hal.ToPhysical(image.Rect(x, y, x+1, y+1), info.PhysW, info.PhysH, p.disp.Rotation())
	p.in.Inject(hal.InputEvent{Kind: kind, X: ph.Min.X, Y: ph.Min.Y})
	w.WriteHeader(http.StatusNoContent)
}

func (p *preview) key(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	key, ok := map[string]hal.Key{"next": hal.KeyNext, "prev": hal.KeyPrev, "power": hal.KeyPower, "home": hal.KeyHome}[q.Get("key")]
	kind, ok2 := map[string]hal.EventKind{"down": hal.KeyDown, "up": hal.KeyUp}[q.Get("kind")]
	if !ok || !ok2 {
		http.Error(w, "key=next|prev|power|home kind=down|up", http.StatusBadRequest)
		return
	}
	if key == hal.KeyPower && kind == hal.KeyDown {
		p.sim.Wake() // ends a simulated suspend, as the key does on the device
	}
	p.in.Inject(hal.InputEvent{Kind: kind, Key: key})
	w.WriteHeader(http.StatusNoContent)
}
