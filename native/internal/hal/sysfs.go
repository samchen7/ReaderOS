package hal

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func readTrim(path string) (string, error) {
	b, err := os.ReadFile(path)
	return strings.TrimSpace(string(b)), err
}

func readInt(path string) (int, error) {
	s, err := readTrim(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(s)
}

// run executes a configured shell command with a timeout.
func run(command string, timeout time.Duration) (string, error) {
	if strings.TrimSpace(command) == "" {
		return "", nil
	}
	cmd := exec.Command("/bin/sh", "-c", command)
	done := make(chan struct{})
	var out []byte
	var err error
	go func() { out, err = cmd.CombinedOutput(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		return string(out), fmt.Errorf("command timed out: %s", command)
	}
	if err != nil {
		return string(out), fmt.Errorf("%s: %w (%s)", command, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// ---- frontlight -------------------------------------------------------------------

// SysfsFrontlight drives /sys/class/backlight/<name>/brightness.
// The UI works with Levels steps; they are scaled to the driver's range.
type SysfsFrontlight struct {
	Dir    string // e.g. /sys/class/backlight/max77796-bl
	Levels int
	SetCmd string // optional: command instead of sysfs, %d = raw value
}

// NewSysfsFrontlight locates the backlight device.
//
//	FRONTLIGHT_PATH    explicit directory (default: first /sys/class/backlight/*)
//	FRONTLIGHT_LEVELS  number of UI steps (default 24)
//	FRONTLIGHT_SET_CMD optional command, e.g. "lipc-set-prop com.lab126.powerd flIntensity %d"
func NewSysfsFrontlight(c Config) (*SysfsFrontlight, error) {
	fl := &SysfsFrontlight{Dir: c.Get("FRONTLIGHT_PATH", ""), Levels: c.Int("FRONTLIGHT_LEVELS", 24), SetCmd: c.Get("FRONTLIGHT_SET_CMD", "")}
	if fl.Dir == "" {
		m, _ := filepath.Glob(filepath.Join(c.Get("SYSFS_ROOT", "/sys"), "class/backlight/*"))
		if len(m) == 0 {
			return nil, errors.New("no backlight device under /sys/class/backlight")
		}
		fl.Dir = m[0]
	}
	if _, err := os.Stat(filepath.Join(fl.Dir, "brightness")); err != nil {
		return nil, fmt.Errorf("frontlight: %w", err)
	}
	return fl, nil
}

func (f *SysfsFrontlight) rawMax() int {
	if n, err := readInt(filepath.Join(f.Dir, "max_brightness")); err == nil && n > 0 {
		return n
	}
	return 255
}

func (f *SysfsFrontlight) Max() int { return f.Levels }

func (f *SysfsFrontlight) Get() (int, error) {
	raw, err := readInt(filepath.Join(f.Dir, "brightness"))
	if err != nil {
		return 0, err
	}
	return (raw*f.Levels + f.rawMax()/2) / f.rawMax(), nil
}

func (f *SysfsFrontlight) Set(level int) error {
	level = min(f.Levels, max(0, level))
	raw := (level*f.rawMax() + f.Levels/2) / f.Levels
	if f.SetCmd != "" {
		_, err := run(fmt.Sprintf(f.SetCmd, raw), 5*time.Second)
		return err
	}
	return os.WriteFile(filepath.Join(f.Dir, "brightness"), []byte(strconv.Itoa(raw)), 0o644)
}

// ---- battery ------------------------------------------------------------------------

// SysfsBattery reads /sys/class/power_supply/<battery>.
type SysfsBattery struct{ Dir string }

// NewSysfsBattery locates the battery gauge.
//
//	BATTERY_PATH  explicit directory (default: first supply with type "Battery")
func NewSysfsBattery(c Config) (*SysfsBattery, error) {
	if p := c.Get("BATTERY_PATH", ""); p != "" {
		return &SysfsBattery{Dir: p}, nil
	}
	m, _ := filepath.Glob(filepath.Join(c.Get("SYSFS_ROOT", "/sys"), "class/power_supply/*"))
	for _, d := range m {
		if t, _ := readTrim(filepath.Join(d, "type")); strings.EqualFold(t, "Battery") {
			if _, err := os.Stat(filepath.Join(d, "capacity")); err == nil {
				return &SysfsBattery{Dir: d}, nil
			}
		}
	}
	return nil, errors.New("no battery under /sys/class/power_supply")
}

func (b *SysfsBattery) Status() (BatteryStatus, error) {
	pct, err := readInt(filepath.Join(b.Dir, "capacity"))
	if err != nil {
		return BatteryStatus{}, err
	}
	st, _ := readTrim(filepath.Join(b.Dir, "status"))
	return BatteryStatus{Percent: min(100, max(0, pct)), Charging: strings.EqualFold(st, "Charging") || strings.EqualFold(st, "Full"), Present: true}, nil
}

// ---- power ---------------------------------------------------------------------------

// LinuxPower suspends through /sys/power/state or configured commands.
type LinuxPower struct {
	StatePath   string
	SuspendCmd  string
	ShutdownCmd string
	RebootCmd   string
	PreSuspend  string
	PostResume  string
}

// NewLinuxPower reads the power settings.
//
//	POWER_STATE_PATH    /sys/power/state
//	POWER_SUSPEND_CMD   command used instead of writing "mem" (blocks until wake)
//	POWER_PRE_SUSPEND_CMD, POWER_POST_RESUME_CMD   hooks (e.g. Wi-Fi off / on)
//	POWER_SHUTDOWN_CMD  default "poweroff"
//	POWER_REBOOT_CMD    default "reboot"
func NewLinuxPower(c Config) *LinuxPower {
	return &LinuxPower{
		StatePath:   c.Get("POWER_STATE_PATH", filepath.Join(c.Get("SYSFS_ROOT", "/sys"), "power/state")),
		SuspendCmd:  c.Get("POWER_SUSPEND_CMD", ""),
		ShutdownCmd: c.Get("POWER_SHUTDOWN_CMD", "poweroff"),
		RebootCmd:   c.Get("POWER_REBOOT_CMD", "reboot"),
		PreSuspend:  c.Get("POWER_PRE_SUSPEND_CMD", ""),
		PostResume:  c.Get("POWER_POST_RESUME_CMD", ""),
	}
}

// Suspend blocks until the device wakes up again: the kernel freezes this
// process inside the write.
func (p *LinuxPower) Suspend() error {
	_, _ = run(p.PreSuspend, 10*time.Second)
	defer func() { _, _ = run(p.PostResume, 10*time.Second) }()
	if p.SuspendCmd != "" {
		_, err := run(p.SuspendCmd, 24*time.Hour)
		return err
	}
	return os.WriteFile(p.StatePath, []byte("mem"), 0o200)
}

func (p *LinuxPower) Shutdown() error { _, err := run(p.ShutdownCmd, 30*time.Second); return err }
func (p *LinuxPower) Reboot() error   { _, err := run(p.RebootCmd, 30*time.Second); return err }

// ---- USB -------------------------------------------------------------------------------

// CommandUSB switches the USB gadget with configured commands. The commands
// differ per device family; the installer writes suitable defaults.
type CommandUSB struct {
	NetworkCmd, StorageCmd, NoneCmd string
	Iface, Address, Netmask         string
	StateFile                       string // remembers the selected mode
	OnlinePath                      string // sysfs file that reads 1 when a host is attached
	IfaceCheck                      func(iface string) bool
	CarrierCheck                    func(iface string) bool // a host is on the other end of the network cable
}

// NewCommandUSB reads the USB settings.
//
//	USB_NETWORK_CMD   switch the gadget to Ethernet (RNDIS/ECM)
//	USB_STORAGE_CMD   export the user store as mass storage
//	USB_NONE_CMD      detach both
//	USB_IFACE         usb0
//	USB_ADDRESS       192.168.15.244
//	USB_NETMASK       255.255.255.0
//	USB_ONLINE_PATH   sysfs "online" file of the USB supply (optional)
func NewCommandUSB(c Config, stateDir string) *CommandUSB {
	return &CommandUSB{
		NetworkCmd: c.Get("USB_NETWORK_CMD", ""), StorageCmd: c.Get("USB_STORAGE_CMD", ""), NoneCmd: c.Get("USB_NONE_CMD", ""),
		Iface: c.Get("USB_IFACE", "usb0"), Address: c.Get("USB_ADDRESS", "192.168.15.244"), Netmask: c.Get("USB_NETMASK", "255.255.255.0"),
		StateFile: filepath.Join(stateDir, "usb-mode"), OnlinePath: c.Get("USB_ONLINE_PATH", ""),
		IfaceCheck: func(iface string) bool {
			_, err := os.Stat(filepath.Join(c.Get("SYSFS_ROOT", "/sys"), "class/net", iface))
			return err == nil
		},
		CarrierCheck: func(iface string) bool {
			n, err := readInt(filepath.Join(c.Get("SYSFS_ROOT", "/sys"), "class/net", iface, "carrier"))
			return err == nil && n == 1
		},
	}
}

func (u *CommandUSB) Status() (USBStatus, error) {
	mode, _ := readTrim(u.StateFile)
	if mode == "" {
		mode = USBNone
	}
	st := USBStatus{Mode: mode}
	if u.OnlinePath != "" {
		if n, err := readInt(u.OnlinePath); err == nil {
			st.Connected = n != 0
		}
	}
	if mode == USBNetwork && u.IfaceCheck(u.Iface) {
		st.Address = u.Address
		// Without a supply "online" file the link state of the gadget
		// interface tells whether a computer is attached.
		if u.OnlinePath == "" && u.CarrierCheck != nil {
			st.Connected = u.CarrierCheck(u.Iface)
		}
	}
	return st, nil
}

func (u *CommandUSB) SetMode(mode string) error {
	expand := strings.NewReplacer("%IFACE%", u.Iface, "%ADDR%", u.Address, "%MASK%", u.Netmask)
	var cmd string
	switch mode {
	case USBNetwork:
		cmd = u.NetworkCmd
	case USBStorage:
		cmd = u.StorageCmd
	case USBNone:
		cmd = u.NoneCmd
	default:
		return fmt.Errorf("unknown USB mode %q", mode)
	}
	if cmd == "" && mode != USBNone {
		return fmt.Errorf("USB mode %q is not configured for this device", mode)
	}
	if _, err := run(expand.Replace(cmd), 30*time.Second); err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Dir(u.StateFile), 0o755)
	return os.WriteFile(u.StateFile, []byte(mode+"\n"), 0o644)
}
