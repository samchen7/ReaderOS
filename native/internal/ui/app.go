// Package ui is the native ReaderOS interface. It draws straight into a gray
// canvas that the display adapter pushes to the e-ink panel: no browser, no
// toolkit, no animation, no polling.
//
// Everything runs on one event loop. Slow work (PDF rendering, scanning,
// hardware calls) runs in goroutines and posts its result back to the loop.
package ui

import (
	"context"
	"fmt"
	"image"
	"math"
	"runtime/debug"
	"sync/atomic"
	"time"

	"readeros/internal/core"
	"readeros/internal/dict"
	"readeros/internal/gfx"
	"readeros/internal/hal"
	"readeros/internal/i18n"
	"readeros/internal/library"
	"readeros/internal/lock"
	"readeros/internal/store"
)

// Hardware is the part of the hardware service the UI uses.
type Hardware interface {
	Snapshot() (hal.Snapshot, error)
	SetFrontlight(level int) error
	WifiEnable(on bool) error
	WifiScan() ([]hal.Network, error)
	WifiConnect(ssid, pass string) error
	WifiDisconnect() error
	USBSetMode(mode string) error
	Suspend() error
	Shutdown() error
	Reboot() error
}

// Logger is the logging surface of the UI.
type Logger interface {
	Info(scope, msg string, kv ...any)
	Error(scope, msg string, kv ...any)
}

// Env is everything the UI needs from the outside.
type Env struct {
	Display hal.Display
	Input   hal.Input
	HW      Hardware
	Lib     *library.Library // nil in the standalone recovery screen
	Dict    *dict.Set        // the dictionaries of the user storage; nil = none
	Data    *store.Store
	Log     Logger
	Version string
	Helper  string // PDF helper path
	// SystemAction runs a maintenance action: "restart-ui", "rollback",
	// "restart-all". It is provided by the service layer.
	SystemAction func(action string) error
	// RecoveryOnly starts (and stays) in the minimal recovery screen.
	RecoveryOnly bool
	// RecoveryReason is shown on the recovery screen.
	RecoveryReason string
	// SSHInfo describes how to reach the device over SSH (settings, recovery).
	SSHInfo func(snap hal.Snapshot) string
	// BootConfirm: this is the first boot with ReaderOS as the boot interface.
	// A person has to confirm on the screen that it can be read and operated
	// (see bootconfirm.go); the boot gate waits for the answer.
	BootConfirm bool
	// IdleSleep: put the device to sleep after this long without a touch or
	// a key press. 0 = never.
	IdleSleep time.Duration
	// LockFile holds the passcode of the screen lock (see lockscreen.go).
	// "" = no lock.
	LockFile string
	// UnlockedMark and BootID let a restart of the interface keep a screen
	// that was unlocked (see stillUnlocked). The mark is a file in a
	// directory that does not outlive a boot; BootID names this boot. "" for
	// either: every start locks.
	UnlockedMark string
	BootID       string
	// PowerOffImage is a PNG that is painted before the device powers off or
	// reboots (see poweroff.go). "" or an unusable file: a plain screen.
	PowerOffImage string
}

// Settings are the user preferences stored in settings.json.
type Settings struct {
	Rotation int    `json:"rotation"`
	Category string `json:"category"` // the shelf shown: book | score | copybook | go
	Language string `json:"language"` // interface language: zh | en
	// Dirs: the folder each shelf shows (see folderlist.go), by type; none
	// = the shelf itself. GoDir is where 1.0.15 and 1.0.16 kept the folder
	// of the game records.
	Dirs  map[string]string `json:"dirs,omitempty"`
	GoDir string            `json:"goDir,omitempty"`
	// GoNumbers: the stones of a game record show the numbers of their moves.
	GoNumbers bool `json:"goNumbers,omitempty"`
	// KeyboardChinese: the on-screen keyboard types Chinese by pinyin.
	KeyboardChinese bool `json:"keyboardChinese,omitempty"`
}

func defaultSettings() Settings { return Settings{Category: "book", Language: i18n.Chinese} }

type hit struct {
	r  image.Rectangle
	id string
	fn func()
	// drag, when set, gets the finger while it is down on the region: every
	// position, and end = true with the last one (see hitDrag).
	drag func(x, y int, end bool)
}

type overlay struct {
	id      string
	draw    func(c gfx.Canvas)
	onClose func()
	onKey   func(k hal.Key) bool
}

// Metrics are counters the tests and the status command read.
type Metrics struct {
	Frames, Taps, TapsDropped, BounceBlocked int
	OverlaysOpened, OverlaysClosed           int
	PageTurns, Errors, Recovered             int
	IdleFrames                               int
}

// App is the UI state.
type App struct {
	env      Env
	nav      core.NavState
	settings Settings

	w, h        int
	front, back gfx.Canvas
	dirty       bool
	hint        hal.RefreshMode
	hintSet     bool
	hits        []hit
	overlays    []*overlay
	toast       string
	// settle: the region that was last shown with fast (black and white)
	// updates and still has to be redrawn with its gray levels.
	settle      image.Rectangle
	settleSeq   int
	settleWait  time.Duration
	settleTimer *time.Timer

	post    chan func()
	pending atomic.Int64
	quit    chan struct{}

	// gestures
	touchDown          bool
	downX, downY       int
	lastX, lastY       int
	downAt             time.Time
	moved, longFired   bool
	longTimer          *time.Timer
	longSeq            int
	dictSeq            int
	dictBusy           bool
	scopeAt            time.Time
	lastTapScope       string
	lastTapX, lastTapY int
	lastTapAt          time.Time
	tapX, tapY         int
	dragFn             func(x, y int, end bool) // the region the finger is dragging on
	dragAt             time.Time
	// lineHold: a handwriting stroke becomes a straight line when the finger
	// rests this long (see ink.go).
	lineHold time.Duration

	bgq      chan func()
	saves    atomic.Int32 // queued or running saves
	stopping atomic.Bool

	hw      hal.Snapshot
	hwErr   string
	flGen   int       // counts the brightness changes asked for (see setBrightness)
	flBusy  int       // 1 while a brightness change is on its way to the hardware
	flWant  int       // the newest level asked for
	flShown time.Time // when the brightness bar was last redrawn
	flTimer bool      // a redraw of the bar is scheduled
	// see lightsave.go: the level the light was dimmed from (noDim: it is
	// not dimmed), and whether the level in hw was really read
	dimFrom    int
	lightKnown bool
	asleep     bool
	wokeAt     time.Time
	sleepSeq   int
	// The way into suspend, one step at a time (see sleep): the time the
	// panel gets to finish the sleep screen, whether the hardware call is
	// under way, and since when a power key has been asking for the way back.
	sleepHold  time.Duration
	suspending bool
	lastUse    time.Time // last touch or key press (idle sleep)
	clock      string

	lib   libraryView
	det   detailView
	rd    readerView
	cb    copybookView // the reader view of a copybook (see copybook.go)
	gv    goView       // the reader view of a game record (see goview.go)
	srch  searchView
	notes notesView
	set   settingsView

	libSig   string
	libTimer *time.Timer
	// scanHold: until then the folder check does not rescan (HoldScans)
	scanHold time.Time
	covers   map[string]*image.Gray // decoded cover pictures (see coverImage)
	// folderPics: decoded pictures of folders (see folderImage)
	folderPics map[string]*image.Gray
	pictures   map[string]*image.Gray // decoded gallery pictures (see galleryImage)
	// vault: what is open of the locked folders of the gallery, in memory
	// only (see gallery.go). viewer: the picture looked at, nil when none is.
	vault  galleryVault
	viewer *pictureViewer

	Metrics Metrics

	// see bootconfirm.go
	bootConfirm string
	bootStep    int
	nextDown    bool
	prevDown    bool
	chordSeq    int
	chordHold   time.Duration

	// see lockscreen.go
	locked    bool
	lockCfg   *lock.Config
	lockEntry string
	lockMsg   string

	// see poweroff.go
	poweringOff   bool
	powerOffSeq   int
	powerOffWait  time.Duration
	powerOffImg   *image.Gray
	powerOffTried bool
}

// New creates the UI. Call Run to start it.
func New(env Env) *App {
	a := &App{env: env, nav: core.InitialNav(), settings: defaultSettings(), post: make(chan func(), 256), quit: make(chan struct{})}
	if env.Data != nil {
		_, _ = env.Data.ReadJSON("settings.json", &a.settings)
	}
	switch a.settings.Category {
	case core.TypeBook, core.TypeScore, core.TypeCopybook, core.TypeGo, core.TypeDrawing:
	default: // also "all", a shelf of every type that releases before 1.0.12 had
		a.settings.Category = core.TypeBook
	}
	if a.settings.GoDir != "" { // from 1.0.15 and 1.0.16
		if a.settings.Dirs == nil {
			a.settings.Dirs = map[string]string{}
		}
		a.settings.Dirs[core.TypeGo], a.settings.GoDir = a.settings.GoDir, ""
	}
	if a.settings.Language != i18n.English {
		a.settings.Language = i18n.Chinese
	}
	i18n.Set(a.settings.Language)
	if a.settings.Rotation%180 != 0 {
		a.settings.Rotation = landscapeDeg // there is one landscape direction
	}
	a.settleWait = 450 * time.Millisecond
	a.sleepHold = 3 * time.Second
	if a.settings.Rotation%90 == 0 && a.settings.Rotation != env.Display.Rotation() && !env.RecoveryOnly {
		_ = env.Display.SetRotation(a.settings.Rotation)
	}
	a.resize()
	a.bgq = make(chan func(), 256)
	go func() {
		for {
			select {
			case fn := <-a.bgq:
				fn()
			case <-a.quit:
				return
			}
		}
	}()
	if env.RecoveryOnly {
		a.nav.Mode = core.ModeRecovery
	}
	a.chordHold = 5 * time.Second
	a.lineHold = 3 * time.Second
	a.powerOffWait = 2 * time.Minute
	a.lastUse = time.Now()
	a.loadDim()
	if env.BootConfirm {
		a.openBootConfirm()
	}
	if a.stillUnlocked() {
		a.logInfo("lock", "the interface was restarted: the screen stays unlocked")
	} else {
		a.lockNow()
	}
	return a
}

func (a *App) resize() {
	a.w, a.h = a.env.Display.Size()
	a.front, a.back = gfx.New(a.w, a.h), gfx.New(a.w, a.h)
	a.front.Clear(0x80) // unknown panel content: the first frame repaints everything
}

func (a *App) logInfo(scope, msg string, kv ...any) {
	if a.env.Log != nil {
		a.env.Log.Info(scope, msg, kv...)
	}
}

func (a *App) logError(scope, msg string, kv ...any) {
	a.Metrics.Errors++
	if a.env.Log != nil {
		a.env.Log.Error(scope, msg, kv...)
	}
}

func (a *App) saveSettings() {
	if a.env.Data != nil {
		if err := a.env.Data.WriteJSON("settings.json", &a.settings); err != nil {
			a.logError("settings", "cannot save settings", "error", err.Error())
		}
	}
}

// Post runs fn on the UI loop.
func (a *App) Post(fn func()) {
	select {
	case a.post <- fn:
	case <-a.quit:
	}
}

// async runs work in the background and delivers its result on the loop.
func (a *App) async(work func() any, done func(any)) {
	a.pending.Add(1)
	go func() {
		var res any
		func() {
			defer func() {
				if r := recover(); r != nil {
					res = fmt.Errorf("internal error: %v", r)
				}
			}()
			res = work()
		}()
		a.Post(func() {
			a.pending.Add(-1)
			done(res)
		})
	}()
}

// bg queues work that must run in order (saving state and handwriting) off
// the UI loop. Failures are logged; the UI never waits for the disk.
func (a *App) bg(what string, work func() error) {
	a.pending.Add(1)
	a.saves.Add(1)
	job := func() {
		err := work()
		a.saves.Add(-1)
		if a.stopping.Load() { // the loop is gone: nobody is left to tell
			a.pending.Add(-1)
			if err != nil {
				a.logError("storage", what+" failed", "error", err.Error())
			}
			return
		}
		a.Post(func() {
			a.pending.Add(-1)
			if err != nil {
				a.logError("storage", what+" failed", "error", err.Error())
				a.Toast(T("保存失败：") + userMessage(err))
			}
		})
	}
	select {
	case a.bgq <- job:
	default:
		job() // queue full: do it now rather than lose data
	}
}

// Busy reports whether background work or queued callbacks are outstanding.
func (a *App) Busy() bool {
	return a.pending.Load() > 0 || len(a.post) > 0 || len(a.env.Input.Events()) > 0
}

// invalidate requests a redraw; mode is a refresh hint for the next frame.
func (a *App) invalidate() { a.dirty = true }

func (a *App) invalidateWith(mode hal.RefreshMode) {
	a.dirty = true
	// A stronger request wins: full > partial > fast.
	if !a.hintSet || mode < a.hint {
		a.hint, a.hintSet = mode, true
	}
}

func (a *App) scope() string {
	if a.poweringOff {
		return "poweroff"
	}
	if a.asleep {
		return "sleep"
	}
	if a.lockShown() {
		return "lock"
	}
	if n := len(a.overlays); n > 0 {
		return "overlay:" + a.overlays[n-1].id
	}
	return a.nav.Mode + ":" + a.nav.View
}

func (a *App) scopeChanged() { a.scopeAt = time.Now() }

// ---- overlays ---------------------------------------------------------------------

func (a *App) openOverlay(o *overlay) {
	if o.onClose == nil {
		panic("overlay without a close callback: " + o.id)
	}
	a.overlays = append(a.overlays, o)
	a.Metrics.OverlaysOpened++
	a.scopeChanged()
	a.invalidate()
}

// closeOverlay closes the named overlay (and anything stacked above it).
func (a *App) closeOverlay(id string) {
	for i := len(a.overlays) - 1; i >= 0; i-- {
		if a.overlays[i].id != id {
			continue
		}
		closing := a.overlays[i:]
		a.overlays = a.overlays[:i]
		for j := len(closing) - 1; j >= 0; j-- {
			a.Metrics.OverlaysClosed++
			closing[j].onClose()
		}
		a.scopeChanged()
		a.invalidate()
		return
	}
}

func (a *App) closeTop() bool {
	if n := len(a.overlays); n > 0 {
		a.closeOverlay(a.overlays[n-1].id)
		return true
	}
	return false
}

func (a *App) closeAllOverlays() {
	for len(a.overlays) > 0 {
		a.closeTop()
	}
}

// TopOverlay is the id of the topmost overlay, or "".
func (a *App) TopOverlay() string {
	if n := len(a.overlays); n > 0 {
		return a.overlays[n-1].id
	}
	return ""
}

// ---- navigation -------------------------------------------------------------------

// dispatch feeds the navigation state machine and enters the new view.
func (a *App) dispatch(ev core.NavEvent) bool {
	res := core.Transition(a.nav, ev)
	if !res.Accepted {
		a.logInfo("nav", "transition rejected", "event", ev.Type, "view", a.nav.View, "reason", res.Reason)
		return false
	}
	if !res.Changed {
		return true
	}
	prev := a.nav
	a.closeAllOverlays()
	a.leave(prev)
	a.nav = res.State
	a.toast = ""
	a.scopeChanged()
	a.enter(prev)
	a.invalidateWith(hal.RefreshFull)
	return true
}

func (a *App) leave(prev core.NavState) {
	if prev.Mode == core.ModeReaderOS && prev.View == core.ViewReader {
		a.rd.close(a)
		a.cb.close(a)
		a.gv.close(a)
	}
	if prev.View == core.ViewSettings {
		a.forgetGallery() // the locked folders of the gallery are locked again
	}
}

// isCopybook reports whether a book is shown by the copybook view: a
// copybook or the picture of a drawing (a PDF of drawings is read as a book).
func (a *App) isCopybook(id string) bool {
	if a.env.Lib == nil {
		return false
	}
	card, err := a.env.Lib.Card(id)
	return err == nil && core.IsPictureBook(card.Type, card.File)
}

func (a *App) enter(prev core.NavState) {
	if a.nav.Mode == core.ModeRecovery {
		return
	}
	switch a.nav.View {
	case core.ViewLibrary:
		a.lib.enter(a)
	case core.ViewDetail:
		a.det.enter(a)
	case core.ViewReader:
		switch id := a.nav.Params.BookID; {
		case a.isGoRecord(id):
			a.gv.enter(a)
		case a.isCopybook(id):
			a.cb.enter(a)
		default:
			a.rd.enter(a)
		}
	case core.ViewSearch:
		a.srch.enter(a)
	case core.ViewNotes:
		a.notes.enter(a)
	case core.ViewSettings:
		a.set.enter(a)
	}
}

// fail reports an error to the user and goes back to the library root.
func (a *App) fail(scope string, err error) {
	a.logError(scope, "operation failed", "error", err.Error())
	a.dispatch(core.NavEvent{Type: core.EvError})
	a.toast = userMessage(err)
	a.invalidate()
}

func userMessage(err error) string {
	if ue, ok := err.(library.UserError); ok {
		return ue.Msg
	}
	return T("操作失败：") + err.Error()
}

// back handles the back action (hardware key, back buttons).
func (a *App) goBack() {
	if a.closeTop() {
		return
	}
	if a.nav.Mode == core.ModeRecovery {
		return
	}
	if g := a.galleryShown(); g != nil && g.dir != "" { // out of a folder of the gallery
		g.up(a)
		return
	}
	if a.nav.View == core.ViewDetail && a.det.picking { // back from choosing a cover: the page of the book
		a.det.picking = false
		a.invalidate()
		return
	}
	a.dispatch(core.NavEvent{Type: core.EvBack})
}

// ---- event loop -------------------------------------------------------------------

// Run processes events until the context is cancelled.
func (a *App) Run(ctx context.Context) error {
	a.Start()
	for {
		select {
		case <-ctx.Done():
			a.Stop()
			return nil
		case ev := <-a.env.Input.Events():
			a.guard(func() { a.handleInput(ev) })
		case fn := <-a.post:
			a.guard(fn)
		}
		a.guard(a.flush)
	}
}

// Start enters the first view and draws the first frame.
func (a *App) Start() {
	a.guard(func() {
		a.refreshHardware()
		a.syncLight()
		a.clock = time.Now().Format("15:04")
		a.enter(core.NavState{})
		a.invalidateWith(hal.RefreshFull)
		a.scheduleMinute()
		a.scheduleLibraryPoll()
	})
	a.guard(a.flush)
}

// Stop releases resources.
func (a *App) Stop() {
	select {
	case <-a.quit:
		return
	default:
	}
	a.stopping.Store(true)
	a.rd.close(a) // queues the last reading position
	a.cb.close(a)
	a.gv.close(a)
	// Every queued save must reach the disk before the process goes away.
	deadline := time.Now().Add(5 * time.Second)
	for a.saves.Load() > 0 && time.Now().Before(deadline) {
		select {
		case fn := <-a.bgq:
			fn()
		default:
			time.Sleep(2 * time.Millisecond)
		}
	}
	close(a.quit)
}

// Step processes everything that is queued right now (tests).
func (a *App) Step() {
	for {
		select {
		case ev := <-a.env.Input.Events():
			a.guard(func() { a.handleInput(ev) })
		case fn := <-a.post:
			a.guard(fn)
		default:
			a.guard(a.flush)
			return
		}
		a.guard(a.flush)
	}
}

// guard keeps the UI alive when a handler panics: the error is logged and
// the user lands on the library, as after any other failure.
func (a *App) guard(fn func()) {
	defer func() {
		if r := recover(); r != nil {
			a.Metrics.Recovered++
			a.logError("ui", "recovered from panic", "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			a.overlays = nil
			a.asleep = false
			a.poweringOff = false
			if a.nav.Mode != core.ModeRecovery {
				a.rd.close(a)
				a.cb.close(a)
				a.gv.close(a)
				a.nav = core.InitialNav()
				defer func() { _ = recover() }()
				a.lib.enter(a)
				a.toast = T("出现内部错误，已返回书架")
			}
			a.invalidateWith(hal.RefreshFull)
		}
	}()
	fn()
}

func (a *App) scheduleMinute() {
	now := time.Now()
	next := now.Truncate(time.Minute).Add(time.Minute).Sub(now)
	time.AfterFunc(next, func() {
		a.Post(func() {
			a.scheduleMinute()
			if a.asleep || a.poweringOff {
				return
			}
			if a.idleSleepDue(time.Now()) {
				a.sleepIfIdle()
				return
			}
			// The status bar only exists on tab views: nothing to redraw elsewhere.
			if c := time.Now().Format("15:04"); c != a.clock {
				a.clock = c
				if a.statusBarVisible() {
					a.refreshHardwareAsync()
					a.invalidate()
				}
			}
		})
	})
}

// libraryPollEvery is how often the library on the screen looks for copied
// files. Taking the fingerprint walks the whole Books folder: on the Kindle,
// with some 8000 files behind the storage's FUSE layer, that takes 1.5 s,
// and every 5 s (until 1.0.24) it slowed everything down. Files sent by the
// dashboard need no poll (it asks for a scan when it is done), nor do files
// found on waking up or with 刷新.
const libraryPollEvery = 2 * time.Minute

// scheduleLibraryPoll looks for copied files while the library is on screen.
// It compares a cheap directory fingerprint; PDFs are only opened when it changed.
func (a *App) scheduleLibraryPoll() {
	if a.env.Lib == nil {
		return
	}
	a.libTimer = time.AfterFunc(libraryPollEvery, func() {
		a.Post(func() {
			a.scheduleLibraryPoll()
			if a.asleep || a.lockShown() || a.nav.Mode != core.ModeReaderOS || a.nav.View != core.ViewLibrary || len(a.overlays) > 0 {
				return
			}
			a.checkLibrary("poll")
		})
	})
}

// maxScanHold bounds HoldScans: whoever asked may never come back.
const maxScanHold = 10 * time.Minute

// HoldScans keeps the folder check from rescanning for d (at most
// maxScanHold; zero or less ends the hold). A computer that sends many files
// asks for it again and again while it does: otherwise every batch that
// lands starts a scan, which reads the new files and rewrites the index
// while the storage is busy taking the next ones. It ends by itself when
// nobody renews it, and at once with any rescan that is asked for (the end
// of the sync, 刷新 on the page).
func (a *App) HoldScans(d time.Duration) {
	if d > maxScanHold {
		d = maxScanHold
	}
	if d <= 0 {
		a.scanHold = time.Time{}
		return
	}
	a.scanHold = time.Now().Add(d)
}

// ScansHeld reports how long the folder check still waits.
func (a *App) ScansHeld() time.Duration {
	if d := time.Until(a.scanHold); d > 0 {
		return d
	}
	return 0
}

// checkLibrary rescans when the Books directory changed, unless scans are
// held: the files that arrived meanwhile are found by the first check after
// the hold (the fingerprint is not taken while it lasts).
func (a *App) checkLibrary(reason string) {
	lib := a.env.Lib
	if lib == nil || a.ScansHeld() > 0 {
		return
	}
	a.async(func() any { return lib.Signature() }, func(res any) {
		sig := res.(string)
		if sig == a.libSig {
			return
		}
		a.libSig = sig
		a.Rescan(reason)
	})
}

// Rescan scans the Books directory in the background.
func (a *App) Rescan(reason string) {
	lib := a.env.Lib
	if lib == nil {
		return
	}
	a.scanHold = time.Time{}
	a.async(func() any {
		changed, _ := lib.Scan(reason)
		return changed
	}, func(res any) {
		a.libSig = ""
		a.async(func() any { return lib.Signature() }, func(s any) { a.libSig = s.(string) })
		a.libraryChanged()
	})
}

// libraryChanged refreshes whatever view shows library data.
func (a *App) libraryChanged() {
	if a.nav.Mode != core.ModeReaderOS {
		return
	}
	switch a.nav.View {
	case core.ViewLibrary:
		a.lib.reload(a)
		a.invalidate()
	case core.ViewNotes:
		a.notes.reload(a)
		a.invalidate()
	case core.ViewDetail:
		a.det.reload(a)
		a.invalidate()
	case core.ViewSettings:
		if a.set.group == setGallery {
			a.relistLocked()
			a.invalidate()
		}
	}
}

// OnLibraryChange is called by the library from background goroutines.
func (a *App) OnLibraryChange(reason string) {
	if reason == "indexed" || reason == "meta" || reason == "cover" {
		a.Post(a.libraryChanged)
	}
}

// ---- drawing ------------------------------------------------------------------------

func (a *App) statusBarVisible() bool {
	return !a.asleep && !a.lockShown() && a.nav.Mode == core.ModeReaderOS && core.ShowsTabBar(a.nav.View)
}

// flush redraws the screen if needed and pushes the changed region.
func (a *App) flush() {
	if !a.dirty {
		a.Metrics.IdleFrames++
		return
	}
	a.dirty = false
	c := a.back
	c.Clear(gfx.White)
	a.hits = a.hits[:0]
	a.drawScreen(c)
	r := gfx.DiffRect(a.front.Gray, c.Gray)
	mode := hal.RefreshUI
	if a.hintSet {
		mode = a.hint
	}
	a.hintSet = false
	if mode == hal.RefreshFull {
		r = c.Rect // a full refresh cleans the whole panel
	}
	if !r.Empty() {
		if err := a.env.Display.Present(c.Gray, r, mode); err != nil {
			a.logError("display", "present failed", "error", err.Error())
		}
		a.Metrics.Frames++
		if mode == hal.RefreshFast {
			a.shownFast(r)
		} else if a.settle.In(r) {
			a.settle = image.Rectangle{} // redrawn with its gray levels
		}
	}
	a.front, a.back = a.back, a.front
}

// shownFast notes that r was shown with a fast update, which only knows
// black and white. When no further fast update follows for a moment (the
// user stopped typing or lifted the pen), the region is shown again with the
// interface waveform, so that gray text and smooth edges come back.
func (a *App) shownFast(r image.Rectangle) {
	a.settle = a.settle.Union(r)
	a.settleSeq++
	seq := a.settleSeq
	if a.settleTimer != nil {
		a.settleTimer.Stop()
	}
	a.settleTimer = time.AfterFunc(a.settleWait, func() {
		a.Post(func() {
			if seq == a.settleSeq {
				a.settleNow()
			}
		})
	})
}

func (a *App) settleNow() {
	r := a.settle.Intersect(a.front.Rect)
	if r.Empty() || a.asleep || a.poweringOff {
		a.settle = image.Rectangle{}
		return
	}
	if a.rd.stroking || a.rd.erasing || a.dragFn != nil || a.dirty {
		a.shownFast(image.Rectangle{}) // not now: a stroke or a new frame is on its way
		return
	}
	a.settle = image.Rectangle{}
	if err := a.env.Display.Present(a.front.Gray, r, hal.RefreshUI); err != nil {
		a.logError("display", "present failed", "error", err.Error())
	}
}

func (a *App) drawScreen(c gfx.Canvas) {
	if a.poweringOff {
		a.drawPowerOff(c)
		return
	}
	if a.asleep {
		a.drawSleep(c)
		return
	}
	if a.lockShown() {
		a.drawLock(c)
		return
	}
	if a.nav.Mode == core.ModeRecovery {
		a.drawRecovery(c)
	} else {
		switch a.nav.View {
		case core.ViewLibrary:
			a.lib.draw(a, c)
		case core.ViewDetail:
			a.det.draw(a, c)
		case core.ViewReader:
			switch {
			case a.gv.open:
				a.gv.draw(a, c)
			case a.cb.open:
				a.cb.draw(a, c)
			default:
				a.rd.draw(a, c)
			}
		case core.ViewSearch:
			a.srch.draw(a, c)
		case core.ViewNotes:
			a.notes.draw(a, c)
		case core.ViewSettings:
			a.set.draw(a, c)
		}
		if core.ShowsTabBar(a.nav.View) {
			a.drawStatusBar(c)
			a.drawTabBar(c)
		}
	}
	for _, o := range a.overlays {
		// Everything below an overlay is inert.
		a.hits = append(a.hits, hit{r: c.Rect, id: "overlay-backdrop:" + o.id, fn: func() {}})
		o.draw(c)
	}
	if a.toast != "" && len(a.overlays) == 0 {
		a.drawToast(c)
	}
}

// ---- input ----------------------------------------------------------------------------

const (
	tapSlop     = 28
	longPressMs = 520
	bounceMs    = 350
	bouncePx    = 40
)

func (a *App) handleInput(ev hal.InputEvent) {
	a.lastUse = time.Now()
	if a.poweringOff {
		return // the system is going down: the picture stays as it is
	}
	info := a.env.Display.Info()
	switch ev.Kind {
	case hal.KeyDown:
		a.trackChord(ev.Key, true)
		a.handleKey(ev.Key)
		return
	case hal.KeyUp:
		a.trackChord(ev.Key, false)
		return
	}
	if a.asleep {
		return // touches do not wake the device
	}
	x, y := hal.Transform(ev.X, ev.Y, info.PhysW, info.PhysH, a.env.Display.Rotation())
	switch ev.Kind {
	case hal.TouchDown:
		a.touchDown, a.moved, a.longFired = true, false, false
		a.downX, a.downY, a.lastX, a.lastY, a.downAt = x, y, x, y, ev.Time
		if a.inkActive() && a.rd.inkBegin(a, x, y) {
			return
		}
		if d := a.dragUnder(x, y); d != nil && !ev.Time.Before(a.scopeAt) {
			a.dragFn, a.dragAt = d, time.Now()
			d(x, y, false)
			return
		}
		a.longSeq++
		seq := a.longSeq
		if a.longTimer != nil {
			a.longTimer.Stop()
		}
		a.longTimer = time.AfterFunc(longPressMs*time.Millisecond, func() {
			a.Post(func() {
				if a.touchDown && !a.moved && seq == a.longSeq && !a.asleep {
					a.longFired = true
					a.onLongPress(a.downX, a.downY)
				}
			})
		})
	case hal.TouchMove:
		if !a.touchDown {
			return
		}
		a.lastX, a.lastY = x, y
		if a.rd.stroking || a.rd.erasing {
			a.rd.inkMove(a, x, y)
			return
		}
		if a.dragFn != nil {
			// the panel cannot follow every position: a few a second are enough
			if time.Since(a.dragAt) >= 70*time.Millisecond {
				a.dragAt = time.Now()
				a.dragFn(x, y, false)
			}
			return
		}
		if a.longFired {
			a.rd.selectDrag(a, x, y)
			return
		}
		if math.Hypot(float64(x-a.downX), float64(y-a.downY)) > tapSlop {
			a.moved = true
		}
	case hal.TouchUp:
		if !a.touchDown {
			return
		}
		a.touchDown = false
		a.longSeq++
		if a.rd.stroking || a.rd.erasing {
			a.rd.inkEnd(a)
			return
		}
		if d := a.dragFn; d != nil {
			a.dragFn = nil
			d(a.lastX, a.lastY, true)
			return
		}
		if a.longFired {
			a.rd.selectEnd(a)
			return
		}
		dx, dy := a.lastX-a.downX, a.lastY-a.downY
		if !a.moved {
			a.tap(a.downX, a.downY, a.downAt)
			return
		}
		if abs(dx) > 90 && abs(dx) > 2*abs(dy) {
			a.onSwipe(dx < 0)
		}
	}
}

// dragUnder returns the drag handler of the topmost region under a point,
// or nil when that region is not one that is dragged on.
func (a *App) dragUnder(x, y int) func(x, y int, end bool) {
	p := image.Pt(x, y)
	for i := len(a.hits) - 1; i >= 0; i-- {
		if p.In(a.hits[i].r) {
			return a.hits[i].drag
		}
	}
	return nil
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// tap delivers a tap to the topmost hit region under it.
func (a *App) tap(x, y int, at time.Time) {
	a.Metrics.Taps++
	scope := a.scope()
	// A tap that was made before the current screen appeared belongs to the
	// previous screen: drop it instead of pressing something the user never saw.
	if at.Before(a.scopeAt) {
		a.Metrics.TapsDropped++
		return
	}
	// A second tap on the same spot right after the screen changed is finger
	// bounce, not a choice on the new screen.
	if a.lastTapScope != "" && a.lastTapScope != scope && at.Sub(a.lastTapAt) < bounceMs*time.Millisecond &&
		math.Hypot(float64(x-a.lastTapX), float64(y-a.lastTapY)) < bouncePx {
		a.Metrics.BounceBlocked++
		return
	}
	a.lastTapScope, a.lastTapX, a.lastTapY, a.lastTapAt = scope, x, y, at
	a.tapX, a.tapY = x, y
	if a.toast != "" {
		a.toast = ""
		a.invalidate()
	}
	p := image.Pt(x, y)
	for i := len(a.hits) - 1; i >= 0; i-- {
		if p.In(a.hits[i].r) {
			a.hits[i].fn()
			return
		}
	}
}

func (a *App) handleKey(k hal.Key) {
	if k == hal.KeyPower {
		if a.asleep {
			a.wakeByKey()
		} else if time.Since(a.wokeAt) > 1500*time.Millisecond {
			// The key press that wakes the device must not put it back to sleep.
			a.sleep()
		}
		return
	}
	if a.asleep || a.lockShown() {
		return
	}
	if n := len(a.overlays); n > 0 {
		o := a.overlays[n-1]
		if o.onKey != nil && o.onKey(k) {
			return
		}
		if k == hal.KeyHome {
			a.closeTop()
		}
		return
	}
	if k == hal.KeyHome {
		a.goBack()
		return
	}
	if a.nav.Mode != core.ModeReaderOS {
		return
	}
	dir := 0
	switch k {
	case hal.KeyNext:
		dir = 1
	case hal.KeyPrev:
		dir = -1
	}
	if dir == 0 {
		return
	}
	switch a.nav.View {
	case core.ViewReader:
		switch {
		case a.gv.open:
			a.gv.turn(a, dir)
		case a.cb.open:
			a.cb.turn(a, dir)
		default:
			a.rd.turn(a, dir)
		}
	case core.ViewLibrary:
		a.lib.pageBy(a, dir)
	case core.ViewNotes:
		a.notes.pageBy(a, dir)
	case core.ViewSearch:
		a.srch.pageBy(a, dir)
	default:
		if g := a.galleryShown(); g != nil {
			g.pageBy(a, dir)
		}
	}
}

// galleryShown returns the gallery grid that is on the screen, if one is: in
// the settings, or on the page of a book while a cover is chosen.
func (a *App) galleryShown() *galleryGrid {
	switch {
	case a.nav.View == core.ViewSettings && a.set.group == setGallery:
		return &a.set.gallery
	case a.nav.View == core.ViewDetail && a.det.picking:
		return &a.det.gallery
	}
	return nil
}

func (a *App) onLongPress(x, y int) {
	if !a.lockShown() && len(a.overlays) == 0 && a.nav.Mode == core.ModeReaderOS && a.nav.View == core.ViewReader && !a.cb.open && !a.gv.open {
		a.rd.longPress(a, x, y)
	}
}

func (a *App) onSwipe(left bool) {
	if a.lockShown() || len(a.overlays) > 0 || a.nav.Mode != core.ModeReaderOS {
		return
	}
	dir := -1
	if left {
		dir = 1
	}
	switch a.nav.View {
	case core.ViewReader:
		switch {
		case a.gv.open:
			a.gv.turn(a, dir)
		case !a.cb.open: // a copybook is moved with its buttons only: a hand may rest on the screen
			a.rd.turn(a, dir)
		}
	case core.ViewLibrary:
		a.lib.pageBy(a, dir)
	case core.ViewNotes:
		a.notes.pageBy(a, dir)
	case core.ViewSearch:
		a.srch.pageBy(a, dir)
	default:
		if g := a.galleryShown(); g != nil {
			g.pageBy(a, dir)
		}
	}
}

func (a *App) inkActive() bool {
	return len(a.overlays) == 0 && a.nav.Mode == core.ModeReaderOS && a.nav.View == core.ViewReader && a.rd.ink
}

// ---- hardware state ---------------------------------------------------------------------

func (a *App) refreshHardware() {
	if a.env.HW == nil {
		return
	}
	snap, err := a.env.HW.Snapshot()
	if err != nil {
		a.hwErr = err.Error()
		return
	}
	a.hw, a.hwErr = snap, ""
	a.lightKnown = lightRead(snap)
}

func (a *App) refreshHardwareAsync() {
	hw := a.env.HW
	if hw == nil {
		return
	}
	gen := a.flGen
	a.async(func() any {
		snap, err := hw.Snapshot()
		if err != nil {
			return err
		}
		return snap
	}, func(res any) {
		switch v := res.(type) {
		case error:
			if a.hwErr != v.Error() {
				a.hwErr = v.Error()
				a.invalidate()
			}
		case hal.Snapshot:
			if gen != a.flGen || a.flBusy > 0 {
				// The brightness was changed after this reading was asked for:
				// it must not pull the bar back to the old level.
				v.Frontlight = a.hw.Frontlight
			}
			a.hwErr = ""
			a.hw = v
			a.lightKnown = a.lightKnown || lightRead(v)
			a.syncLight()
			a.invalidate() // only the changed pixels are refreshed
		}
	})
}

// ---- sleep / wake -------------------------------------------------------------------------

// Going to sleep and coming back happen in a fixed order, however fast the
// power key is pressed. What is on the panel and what the SoC does must not
// come apart: a device that is suspended while it shows the lock screen
// looks frozen, and a suspend in the middle of a refresh leaves a white
// panel.
//
//  1. The sleep screen is drawn. The SoC keeps running for sleepHold, the
//     time the panel needs to finish the picture. A power key in this time
//     simply wakes the interface: nothing was suspended yet.
//  2. Then the hardware is asked to suspend. From here on the interface
//     stays asleep until that call returns, which is when the SoC runs
//     again (or refused to stop). A power key cannot wake the interface
//     before that; the same press is what makes the kernel resume.
//  3. No second suspend is asked for while one is under way.
func (a *App) sleep() {
	if a.asleep {
		return
	}
	a.rd.persist(a)
	a.cb.persist(a)
	a.gv.persist(a)
	a.asleep = true
	a.syncLight()     // off: nobody reads a sleeping screen
	a.clearUnlocked() // a restart while asleep comes back locked
	a.forgetGallery()
	a.sleepSeq++
	seq := a.sleepSeq
	a.scopeChanged()
	a.invalidateWith(hal.RefreshFull)
	a.flush()
	a.logInfo("power", "going to sleep")
	if a.env.HW == nil {
		return
	}
	time.AfterFunc(a.sleepHold, func() {
		a.Post(func() {
			if a.asleep && seq == a.sleepSeq {
				a.suspend()
			}
		})
	})
}

// suspend asks the hardware to stop the SoC; the call returns when it runs
// again. The interface is asleep and stays so until then.
func (a *App) suspend() {
	hw := a.env.HW
	if hw == nil || a.suspending {
		return // the call of an earlier sleep is still out: its return wakes the interface
	}
	a.suspending = true
	a.async(func() any { return hw.Suspend() }, func(res any) {
		a.suspending = false
		if err, _ := res.(error); err != nil {
			a.logError("power", "suspend failed", "error", err.Error())
		}
		if a.asleep {
			a.wake("resume")
		}
	})
}

// wakeByKey is the power key on the sleep screen.
func (a *App) wakeByKey() {
	if !a.suspending {
		a.wake("power-key") // still in the hold: nothing to undo
		return
	}
	// The SoC is on its way down or just came back: the return of the
	// suspend call wakes the interface. Should that call hang while the
	// device is plainly awake (this key press arrived), the interface must
	// not stay dark for good.
	seq := a.sleepSeq
	time.AfterFunc(3*time.Second, func() {
		a.Post(func() {
			if a.asleep && a.suspending && seq == a.sleepSeq {
				a.logError("power", "the suspend call did not return; waking the interface")
				a.wake("power-key")
			}
		})
	})
}

func (a *App) wake(reason string) {
	if !a.asleep {
		return
	}
	a.asleep = false
	a.wokeAt = time.Now()
	a.lastUse = a.wokeAt
	a.sleepSeq++
	a.scopeChanged()
	a.clock = time.Now().Format("15:04")
	a.logInfo("power", "woke up", "reason", reason)
	a.lockNow()
	a.syncLight()
	a.invalidateWith(hal.RefreshFull)
	a.refreshHardwareAsync()
	if !a.lockShown() {
		a.afterUnlock("wake")
	}
}

// afterUnlock: the library is on the screen again (after a wake-up without
// a passcode, or once the passcode was typed). Files may have been copied
// meanwhile.
func (a *App) afterUnlock(reason string) {
	if a.nav.Mode == core.ModeReaderOS {
		a.checkLibrary(reason)
	}
}

// idleSleepDue reports whether the device was left alone long enough to be
// put to sleep. It stays awake while a computer is attached over the USB
// network (an SSH session must not be cut off) and while the boot
// confirmation is still open.
func (a *App) idleSleepDue(now time.Time) bool {
	limit := a.env.IdleSleep
	if a.lockShown() && limit > lockIdle {
		limit = lockIdle // nobody answers the passcode screen: see lightsave.go
	}
	if limit <= 0 || a.asleep || now.Sub(a.lastUse) < limit {
		return false
	}
	if a.bootConfirm == BootPending {
		return false
	}
	if u := a.hw.USB; u.Mode == hal.USBNetwork && u.Address != "" && u.Connected {
		return false
	}
	return true
}

// Asleep reports whether the sleep screen is shown.
func (a *App) Asleep() bool { return a.asleep }
