// Package hal is the hardware abstraction layer of ReaderOS.
//
// Every capability is an interface with two implementations: a real adapter
// for ARM Linux e-ink devices (framebuffer + EPDC ioctls, evdev, sysfs,
// wpa_supplicant, USB gadget commands) and a simulated one used by the tests
// and the desktop preview. Nothing above this package knows which is in use.
package hal

import (
	"image"
	"time"
)

// RefreshMode selects the e-ink waveform class for an update.
type RefreshMode int

const (
	// RefreshFull flashes the region: best quality, removes ghosting.
	RefreshFull RefreshMode = iota
	// RefreshPartial replaces page content without a flash (page turns).
	RefreshPartial
	// RefreshUI changes a part of the interface without a flash (dialogs,
	// lists, controls). Several of them may follow each other quickly.
	RefreshUI
	// RefreshFast is a quick update that only knows black and white (typing,
	// handwriting). The display adapter shows gray pixels as black or white;
	// whoever asks for it follows up with a RefreshUI of the same region
	// once the input has stopped, to bring the gray levels back.
	RefreshFast
)

func (m RefreshMode) String() string {
	return [...]string{"full", "partial", "ui", "fast"}[m]
}

// DisplayInfo describes the panel.
type DisplayInfo struct {
	Backend        string // "mxcfb-zelda", "fbdev", "sim", ...
	PhysW, PhysH   int    // native framebuffer size
	BitsPerPixel   int
	Rotation       int // logical rotation in degrees (0, 90, 180, 270)
	UpdatesFull    int
	UpdatesPartial int
	UpdatesUI      int
	UpdatesFast    int
	// How long the driver took to accept an update request, in milliseconds:
	// the last one and the slowest one. A request that waits here holds the
	// interface up (the panel was still busy with the same spot).
	UpdateMsLast int
	UpdateMsMax  int
}

// Display is an e-ink panel.
type Display interface {
	// Size is the logical size in the current rotation.
	Size() (w, h int)
	// Rotation is the logical rotation in degrees.
	Rotation() int
	// SetRotation switches between portrait and landscape.
	SetRotation(deg int) error
	// Present copies region r of the logical image to the panel and refreshes it.
	Present(img *image.Gray, r image.Rectangle, mode RefreshMode) error
	Info() DisplayInfo
	Close() error
}

// EventKind distinguishes input events.
type EventKind int

const (
	TouchDown EventKind = iota
	TouchMove
	TouchUp
	KeyDown
	KeyUp
)

// Key is a logical hardware key.
type Key int

const (
	KeyNone Key = iota
	KeyNext     // page forward
	KeyPrev     // page back
	KeyPower
	KeyHome
)

func (k Key) String() string {
	return [...]string{"none", "next", "prev", "power", "home"}[k]
}

// InputEvent is a touch or key event. Touch coordinates are in physical
// panel pixels; the UI maps them to the logical orientation.
type InputEvent struct {
	Kind EventKind
	X, Y int
	Key  Key
	Time time.Time
}

// Input delivers touch and key events.
type Input interface {
	Events() <-chan InputEvent
	Close() error
}

// Frontlight controls the panel light.
type Frontlight interface {
	Max() int
	Get() (int, error)
	Set(level int) error
}

// BatteryStatus is a battery reading.
type BatteryStatus struct {
	Percent  int  `json:"percent"`
	Charging bool `json:"charging"`
	Present  bool `json:"present"`
}

// Battery reads the battery gauge.
type Battery interface {
	Status() (BatteryStatus, error)
}

// Power controls suspend, shutdown and reboot.
type Power interface {
	// Suspend enters sleep and returns after the device woke up.
	Suspend() error
	Shutdown() error
	Reboot() error
}

// Network is one Wi-Fi scan result.
type Network struct {
	SSID    string `json:"ssid"`
	Signal  int    `json:"signal"` // 0..100
	Secured bool   `json:"secured"`
	Known   bool   `json:"known"`
}

// WifiStatus is the state of the wireless interface.
type WifiStatus struct {
	Enabled bool   `json:"enabled"`
	State   string `json:"state"` // disabled | disconnected | connecting | connected
	SSID    string `json:"ssid"`
	IP      string `json:"ip"`
	Signal  int    `json:"signal"`
}

// Wifi manages the wireless connection.
type Wifi interface {
	Status() (WifiStatus, error)
	SetEnabled(on bool) error
	Scan() ([]Network, error)
	Connect(ssid, passphrase string) error
	Disconnect() error
}

// USB modes.
const (
	USBNone    = "none"
	USBStorage = "storage" // the user store is exported to the computer
	USBNetwork = "network" // Ethernet over USB (root SSH)
)

// USBStatus is the state of the USB port.
type USBStatus struct {
	Mode      string `json:"mode"`
	Connected bool   `json:"connected"`
	Address   string `json:"address"` // device address in network mode
}

// USB switches the gadget between storage and network.
type USB interface {
	Status() (USBStatus, error)
	SetMode(mode string) error
}

// System groups the capabilities owned by the hardware service.
type System struct {
	Frontlight Frontlight
	Battery    Battery
	Power      Power
	Wifi       Wifi
	USB        USB
	Kind       string // "real" or "sim"
}

// Snapshot is everything the status bar and the settings screen show.
type Snapshot struct {
	Kind          string        `json:"kind"`
	Frontlight    int           `json:"frontlight"`
	FrontlightMax int           `json:"frontlightMax"`
	Battery       BatteryStatus `json:"battery"`
	Wifi          WifiStatus    `json:"wifi"`
	USB           USBStatus     `json:"usb"`
	Errors        []string      `json:"errors,omitempty"`
}

// Snapshot reads all capabilities; a failing one is reported, not fatal.
func (s *System) Snapshot() Snapshot {
	out := Snapshot{Kind: s.Kind}
	note := func(what string, err error) {
		if err != nil {
			out.Errors = append(out.Errors, what+": "+err.Error())
		}
	}
	var err error
	if s.Frontlight != nil {
		out.FrontlightMax = s.Frontlight.Max()
		out.Frontlight, err = s.Frontlight.Get()
		note("frontlight", err)
	}
	if s.Battery != nil {
		out.Battery, err = s.Battery.Status()
		note("battery", err)
	}
	if s.Wifi != nil {
		out.Wifi, err = s.Wifi.Status()
		note("wifi", err)
	}
	if s.USB != nil {
		out.USB, err = s.USB.Status()
		note("usb", err)
	}
	return out
}

// Transform maps physical touch coordinates to the logical orientation.
// rot is the logical rotation; physW/physH the panel size.
func Transform(x, y, physW, physH, rot int) (int, int) {
	switch ((rot % 360) + 360) % 360 {
	case 90:
		return y, physW - 1 - x
	case 180:
		return physW - 1 - x, physH - 1 - y
	case 270:
		return physH - 1 - y, x
	}
	return x, y
}

// LogicalSize is the logical canvas size for a rotation.
func LogicalSize(physW, physH, rot int) (int, int) {
	if rot%180 != 0 {
		return physH, physW
	}
	return physW, physH
}

// ToPhysical maps a logical rectangle to physical panel coordinates.
func ToPhysical(r image.Rectangle, physW, physH, rot int) image.Rectangle {
	switch ((rot % 360) + 360) % 360 {
	case 90:
		return image.Rect(physW-r.Max.Y, r.Min.X, physW-r.Min.Y, r.Max.X)
	case 180:
		return image.Rect(physW-r.Max.X, physH-r.Max.Y, physW-r.Min.X, physH-r.Min.Y)
	case 270:
		return image.Rect(r.Min.Y, physH-r.Max.X, r.Max.Y, physH-r.Min.X)
	}
	return r
}
