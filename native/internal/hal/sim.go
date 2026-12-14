package hal

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"sort"
	"sync"
	"time"
)

// ---- simulated display -------------------------------------------------------------

// Update is one refresh request recorded by the simulated panel.
type Update struct {
	Rect image.Rectangle // physical coordinates
	Mode RefreshMode
	At   time.Time
}

// SimDisplay is an in-memory panel. It goes through the same framebuffer
// blitter as the real adapter, so rotation and pixel formats are exercised.
type SimDisplay struct {
	mu      sync.Mutex
	format  FBFormat
	mem     []byte
	rot     int
	updates []Update
	info    DisplayInfo
}

// NewSimDisplay creates a panel of the given physical size and depth.
func NewSimDisplay(physW, physH, bpp int) *SimDisplay {
	stride := (physW*bpp/8 + 15) &^ 15 // padded lines, like real EPDC framebuffers
	d := &SimDisplay{format: FBFormat{W: physW, H: physH, Stride: stride, BPP: bpp}, mem: make([]byte, stride*physH)}
	for i := range d.mem {
		d.mem[i] = 0xFF
	}
	d.info = DisplayInfo{Backend: "sim", PhysW: physW, PhysH: physH, BitsPerPixel: bpp}
	return d
}

func (d *SimDisplay) Size() (int, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return LogicalSize(d.format.W, d.format.H, d.rot)
}
func (d *SimDisplay) Rotation() int { d.mu.Lock(); defer d.mu.Unlock(); return d.rot }
func (d *SimDisplay) SetRotation(deg int) error {
	if deg%90 != 0 {
		return errors.New("rotation must be a multiple of 90")
	}
	d.mu.Lock()
	d.rot = ((deg % 360) + 360) % 360
	d.mu.Unlock()
	return nil
}

func (d *SimDisplay) Present(img *image.Gray, r image.Rectangle, mode RefreshMode) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, err := BlitToFB(d.mem, d.format, img, r, d.rot)
	if err != nil || p.Empty() {
		return err
	}
	d.updates = append(d.updates, Update{Rect: p, Mode: mode, At: time.Now()})
	if len(d.updates) > 500 {
		d.updates = d.updates[len(d.updates)-500:]
	}
	switch mode {
	case RefreshFull:
		d.info.UpdatesFull++
	case RefreshPartial:
		d.info.UpdatesPartial++
	case RefreshUI:
		d.info.UpdatesUI++
	default:
		d.info.UpdatesFast++
	}
	return nil
}

func (d *SimDisplay) Info() DisplayInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	i := d.info
	i.Rotation = d.rot
	return i
}
func (d *SimDisplay) Close() error { return nil }

// Updates returns the refresh log.
func (d *SimDisplay) Updates() []Update {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Update(nil), d.updates...)
}

// Screen returns what the panel currently shows, in physical orientation.
func (d *SimDisplay) Screen() *image.Gray {
	d.mu.Lock()
	defer d.mu.Unlock()
	img := image.NewGray(image.Rect(0, 0, d.format.W, d.format.H))
	bpp := d.format.BPP / 8
	for y := 0; y < d.format.H; y++ {
		for x := 0; x < d.format.W; x++ {
			o := y*d.format.Stride + x*bpp
			switch bpp {
			case 1:
				img.Pix[y*img.Stride+x] = d.mem[o]
			case 2:
				img.Pix[y*img.Stride+x] = (d.mem[o+1] & 0xF8) | (d.mem[o+1] >> 5)
			default:
				img.Pix[y*img.Stride+x] = d.mem[o+1]
			}
		}
	}
	return img
}

// ---- simulated input ----------------------------------------------------------------

// SimInput lets tests inject touch and key events.
type SimInput struct{ ch chan InputEvent }

// NewSimInput creates an input source.
func NewSimInput() *SimInput { return &SimInput{ch: make(chan InputEvent, 1024)} }

func (s *SimInput) Events() <-chan InputEvent { return s.ch }
func (s *SimInput) Close() error              { return nil }

// Inject queues an event.
func (s *SimInput) Inject(ev InputEvent) {
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	s.ch <- ev
}

// ---- simulated system (hardware service side) -----------------------------------------

// SimNetwork is a fake access point.
type SimNetwork struct {
	SSID     string `json:"ssid"`
	Signal   int    `json:"signal"`
	Secured  bool   `json:"secured"`
	Password string `json:"password,omitempty"`
}

// SimState is the whole simulated hardware state. It is stored in a JSON
// file so tests can inspect and edit it from outside the process.
type SimState struct {
	Frontlight int               `json:"frontlight"`
	Battery    BatteryStatus     `json:"battery"`
	WifiOn     bool              `json:"wifiOn"`
	WifiSSID   string            `json:"wifiSsid"`
	Known      map[string]string `json:"known"`
	Networks   []SimNetwork      `json:"networks"`
	USBMode    string            `json:"usbMode"`
	USBHost    bool              `json:"usbHost"`
	Suspends   int               `json:"suspends"`
	Shutdowns  int               `json:"shutdowns"`
	Reboots    int               `json:"reboots"`
	Fail       map[string]string `json:"fail,omitempty"` // op -> error message (fault injection)
}

// Sim implements every hardware-service capability in memory.
type Sim struct {
	mu   sync.Mutex
	path string
	st   SimState
	wake chan struct{}
	// SuspendLimit ends a simulated suspend that nobody wakes. 0 = 30 s, so
	// that a forgotten wake can never hang a test run.
	SuspendLimit time.Duration
}

// NewSim loads (or creates) simulated hardware. networksFile is a JSON list
// of access points (fixtures/hardware/wifi-networks.json).
func NewSim(statePath, networksFile string) *Sim {
	s := &Sim{path: statePath, wake: make(chan struct{}, 1)}
	s.st = SimState{Frontlight: 10, Battery: BatteryStatus{Percent: 82, Present: true}, WifiOn: true, Known: map[string]string{}, USBMode: USBNetwork}
	loaded := false
	if data, err := os.ReadFile(statePath); err == nil {
		loaded = json.Unmarshal(data, &s.st) == nil
	}
	if s.st.Known == nil {
		s.st.Known = map[string]string{}
	}
	if !loaded || len(s.st.Networks) == 0 {
		if data, err := os.ReadFile(networksFile); err == nil {
			_ = json.Unmarshal(data, &s.st.Networks)
		}
	}
	s.save()
	return s
}

func (s *Sim) save() {
	if s.path == "" {
		return
	}
	if data, err := json.MarshalIndent(&s.st, "", " "); err == nil {
		tmp := s.path + ".tmp"
		if os.WriteFile(tmp, data, 0o644) == nil {
			_ = os.Rename(tmp, s.path)
		}
	}
}

// reload picks up edits made by a test to the state file.
func (s *Sim) reload() {
	if data, err := os.ReadFile(s.path); err == nil {
		var st SimState
		if json.Unmarshal(data, &st) == nil {
			if st.Known == nil {
				st.Known = map[string]string{}
			}
			s.st = st
		}
	}
}

func (s *Sim) fail(op string) error {
	if msg, ok := s.st.Fail[op]; ok {
		return errors.New(msg)
	}
	return nil
}

// State returns a copy of the simulated state.
func (s *Sim) State() SimState {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reload()
	return s.st
}

// Edit changes the simulated state (tests).
func (s *Sim) Edit(fn func(*SimState)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reload()
	fn(&s.st)
	s.save()
}

// System returns the capability set backed by this simulator.
func (s *Sim) System() *System {
	return &System{Frontlight: simFL{s}, Battery: simBat{s}, Power: simPower{s}, Wifi: simWifi{s}, USB: simUSB{s}, Kind: "sim"}
}

type simFL struct{ s *Sim }

func (f simFL) Max() int { return 24 }
func (f simFL) Get() (int, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	f.s.reload()
	return f.s.st.Frontlight, f.s.fail("frontlight.get")
}
func (f simFL) Set(level int) error {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	f.s.reload()
	if err := f.s.fail("frontlight.set"); err != nil {
		return err
	}
	f.s.st.Frontlight = min(24, max(0, level))
	f.s.save()
	return nil
}

type simBat struct{ s *Sim }

func (b simBat) Status() (BatteryStatus, error) {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	b.s.reload()
	return b.s.st.Battery, b.s.fail("battery")
}

type simPower struct{ s *Sim }

// Suspend blocks until Wake is called or Sim.SuspendLimit has passed.
func (p simPower) Suspend() error {
	p.s.mu.Lock()
	p.s.reload()
	if err := p.s.fail("power.suspend"); err != nil {
		p.s.mu.Unlock()
		return err
	}
	p.s.st.Suspends++
	p.s.save()
	select { // drop a stale wake
	case <-p.s.wake:
	default:
	}
	limit := p.s.SuspendLimit
	p.s.mu.Unlock()
	if limit <= 0 {
		limit = 30 * time.Second
	}
	select {
	case <-p.s.wake:
	case <-time.After(limit):
	}
	return nil
}
func (p simPower) Shutdown() error {
	p.s.Edit(func(st *SimState) { st.Shutdowns++ })
	return nil
}
func (p simPower) Reboot() error {
	p.s.Edit(func(st *SimState) { st.Reboots++ })
	return nil
}

// Wake ends a simulated suspend.
func (s *Sim) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

type simWifi struct{ s *Sim }

func (w simWifi) Status() (WifiStatus, error) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	w.s.reload()
	st := w.s.st
	if !st.WifiOn {
		return WifiStatus{State: "disabled"}, w.s.fail("wifi.status")
	}
	if st.WifiSSID == "" {
		return WifiStatus{Enabled: true, State: "disconnected"}, w.s.fail("wifi.status")
	}
	sig := 0
	for _, n := range st.Networks {
		if n.SSID == st.WifiSSID {
			sig = n.Signal
		}
	}
	return WifiStatus{Enabled: true, State: "connected", SSID: st.WifiSSID, IP: "192.168.1.57", Signal: sig}, w.s.fail("wifi.status")
}
func (w simWifi) SetEnabled(on bool) error {
	w.s.Edit(func(st *SimState) {
		st.WifiOn = on
		if !on {
			st.WifiSSID = ""
		}
	})
	return nil
}
func (w simWifi) Scan() ([]Network, error) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	w.s.reload()
	if err := w.s.fail("wifi.scan"); err != nil {
		return nil, err
	}
	if !w.s.st.WifiOn {
		return nil, errors.New("Wi-Fi is switched off")
	}
	var out []Network
	for _, n := range w.s.st.Networks {
		_, known := w.s.st.Known[n.SSID]
		out = append(out, Network{SSID: n.SSID, Signal: n.Signal, Secured: n.Secured, Known: known})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Signal > out[j].Signal })
	return out, nil
}
func (w simWifi) Connect(ssid, pass string) error {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	w.s.reload()
	if err := w.s.fail("wifi.connect"); err != nil {
		return err
	}
	if !w.s.st.WifiOn {
		return errors.New("Wi-Fi is switched off")
	}
	for _, n := range w.s.st.Networks {
		if n.SSID != ssid {
			continue
		}
		if pass == "" {
			pass = w.s.st.Known[ssid]
		}
		if n.Secured && pass != n.Password {
			return ErrWifiAuth
		}
		w.s.st.WifiSSID = ssid
		w.s.st.Known[ssid] = pass
		w.s.save()
		return nil
	}
	return fmt.Errorf("network %q is not in range", ssid)
}
func (w simWifi) Disconnect() error {
	w.s.Edit(func(st *SimState) { st.WifiSSID = "" })
	return nil
}

type simUSB struct{ s *Sim }

func (u simUSB) Status() (USBStatus, error) {
	u.s.mu.Lock()
	defer u.s.mu.Unlock()
	u.s.reload()
	st := USBStatus{Mode: u.s.st.USBMode, Connected: u.s.st.USBHost}
	if st.Mode == USBNetwork {
		st.Address = "192.168.15.244"
	}
	return st, u.s.fail("usb.status")
}
func (u simUSB) SetMode(mode string) error {
	if mode != USBNone && mode != USBStorage && mode != USBNetwork {
		return fmt.Errorf("unknown USB mode %q", mode)
	}
	u.s.mu.Lock()
	defer u.s.mu.Unlock()
	u.s.reload()
	if err := u.s.fail("usb.set"); err != nil {
		return err
	}
	u.s.st.USBMode = mode
	u.s.save()
	return nil
}
