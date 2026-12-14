package svc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"readeros/internal/dict"
	"readeros/internal/hal"
	"readeros/internal/i18n"
	"readeros/internal/library"
	"readeros/internal/store"
	"readeros/internal/ui"
)

func openLog(l Layout, name string) *Log {
	log := OpenLog(l.Logs, name, l.Conf.Int("LOG_MAX_KB", 512), l.Conf.Int("LOG_KEEP", 3))
	log.Mirror = l.Conf.Bool("LOG_STDERR", false)
	return log
}

func platform(l Layout) string {
	if p := l.Conf.Get("PLATFORM", ""); p != "" {
		return p
	}
	if hal.IsKindle(l.Conf) {
		return "kindle"
	}
	return "generic"
}

func forceRecoveryFlag(l Layout) string { return filepath.Join(l.Run, "force-recovery") }

// runTool runs a maintenance script of the installed tool set in its own
// session, so that it survives the restart of the service that started it.
func runTool(l Layout, log *Log, name string, args ...string) error {
	script := l.Tool(name)
	if _, err := os.Stat(script); err != nil {
		return fmt.Errorf("%s is not installed", name)
	}
	cmd := exec.Command("/bin/sh", append([]string{script}, args...)...)
	cmd.Env = os.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	text := strings.TrimSpace(out.String())
	if log != nil {
		log.Info("tool", name+" finished", "args", strings.Join(args, " "), "error", fmt.Sprint(err), "output", text)
	}
	if err != nil {
		lines := strings.Split(text, "\n")
		return fmt.Errorf("%s: %s", name, lines[len(lines)-1])
	}
	return nil
}

// leaveToStock disables ReaderOS at boot and stops the UI: the boot gate then
// lets the device's own interface start. The tool stops this very process, so
// it is not waited for.
func leaveToStock(l Layout, log *Log) error {
	script := l.Tool("readeros-recovery.sh")
	if _, err := os.Stat(script); err != nil {
		return errors.New("readeros-recovery.sh is not installed")
	}
	cmd := exec.Command("/bin/sh", script, "disable")
	cmd.Env = os.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	log.Info("tool", "readeros-recovery.sh disable started: returning to the device's own system")
	go func() { _ = cmd.Wait() }()
	return nil
}

// bootConfirmPending: the next start as the boot interface is on probation
// ("readeros recovery enable --probation").
func bootConfirmPending(l Layout) bool {
	_, err := os.Stat(filepath.Join(l.Data, "system", "probation"))
	return err == nil
}

// sshPorts are the ports the SSH service listens on.
func sshPorts(l Layout) []string {
	ports := strings.Fields(l.Conf.Get("SSH_PORTS", "22 2222"))
	if len(ports) == 0 {
		ports = []string{"22"}
	}
	return ports
}

// sshInfo builds the line shown in the settings and on the recovery screen.
func sshInfo(l Layout) func(hal.Snapshot) string {
	return func(snap hal.Snapshot) string {
		var where []string
		if snap.USB.Mode == hal.USBNetwork && snap.USB.Address != "" {
			where = append(where, "root@"+snap.USB.Address+i18n.T("（USB）"))
		}
		// SSH is only let in over Wi-Fi in rescue mode.
		if snap.Wifi.IP != "" && (RescueActive(l) || l.Conf.Get("SSH_RESCUE_OPEN_CMD", "") == "") {
			where = append(where, "root@"+snap.Wifi.IP+i18n.T("（Wi-Fi）"))
		} else if RescueActive(l) {
			where = append(where, i18n.T("救援模式：Wi-Fi 正在连接"))
		}
		if len(where) == 0 {
			if addr := l.Conf.Get("USB_ADDRESS", ""); addr != "" {
				where = append(where, "root@"+addr+i18n.T("（USB 网络）"))
			} else {
				where = append(where, i18n.T("连接 USB 网络或 Wi-Fi 后可用"))
			}
		}
		return i18n.T("SSH：") + strings.Join(where, " · ") + i18n.T("，端口 ") + strings.Join(sshPorts(l), i18n.T(" 或 "))
	}
}

// fallbackHardware is the hardware access of the recovery screen: it uses the
// hardware service when it runs and plain system commands when it does not,
// so that "reboot" and "power off" always work.
type fallbackHardware struct {
	*hal.Client
	conf hal.Config
}

func (f fallbackHardware) sh(key, def string) error {
	cmd := f.conf.Get(key, def)
	if cmd == "" {
		return errors.New("no command configured for " + key)
	}
	return exec.Command("/bin/sh", "-c", cmd).Run()
}
func (f fallbackHardware) Reboot() error {
	if err := f.Client.Reboot(); err == nil {
		return nil
	}
	return f.sh("POWER_REBOOT_CMD", "reboot")
}
func (f fallbackHardware) Shutdown() error {
	if err := f.Client.Shutdown(); err == nil {
		return nil
	}
	return f.sh("POWER_SHUTDOWN_CMD", "poweroff")
}

// testFault makes a release misbehave on purpose. It exists for the
// pre-deployment tests (failed update, crash loop, start timeout) and only
// works on the simulated platform: <etc>/test-fault holds lines of the form
// "KIND VERSION [SECONDS]" with KIND = crash | hang | crash-after and VERSION
// = the release it applies to (or *).
func testFault(l Layout, log *Log) (code int, stop bool) {
	data, err := os.ReadFile(filepath.Join(l.Etc, "test-fault"))
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || (f[1] != "*" && f[1] != Version) {
			continue
		}
		secs := 0
		if len(f) > 2 {
			secs, _ = strconv.Atoi(f[2])
		}
		switch f[0] {
		case "crash":
			log.Error("app", "test fault: crashing at start")
			return 1, true
		case "hang":
			log.Error("app", "test fault: hanging at start")
			time.Sleep(time.Hour)
			return 1, true
		case "crash-after":
			log.Error("app", "test fault: will crash", "seconds", secs)
			time.AfterFunc(time.Duration(secs)*time.Second, func() { os.Exit(1) })
		}
	}
	return 0, false
}

// RunUI runs the ReaderOS user interface (recovery = the minimal recovery
// screen without library and PDF engine). It returns the process exit code:
// 0 = orderly stop or wanted restart, 2 = no display, 1 = other failure.
func RunUI(l Layout, recovery bool, reason string) int {
	name := "app"
	if recovery {
		name = "recovery-ui"
	}
	log := openLog(l, name)
	defer log.Close()
	conf := l.Conf
	plat := platform(l)
	log.Info(name, "starting", "version", Version, "platform", plat, "pid", os.Getpid())

	if plat == "sim" && !recovery {
		if code, stop := testFault(l, log); stop {
			return code
		}
	}

	var disp hal.Display
	var real hal.Input
	var inputs []string
	if plat == "sim" {
		disp = hal.NewSimDisplay(conf.Int("SIM_WIDTH", 1264), conf.Int("SIM_HEIGHT", 1680), 8)
		inputs = []string{"simulated touch and keys (control socket)"}
	} else {
		d, err := hal.OpenDisplay(conf, plat == "kindle")
		if err != nil {
			log.Error(name, "cannot open the display", "error", err.Error())
			fmt.Fprintln(os.Stderr, "readeros: cannot open the display:", err)
			return 2
		}
		disp = d
		info := d.Info()
		in, found, err := hal.OpenRealInput(conf, info.PhysW, info.PhysH)
		if err != nil {
			// Without input the screen still shows the library and SSH works.
			log.Error(name, "no input device", "error", err.Error())
		} else {
			real, inputs = in, found
			for _, d := range found {
				if strings.Contains(d, "grab=busy") {
					// e.g. another reading program that is paused but not ended
					log.Error(name, "another program holds an input device for itself: no event will arrive until it ends", "device", d)
				} else {
					log.Info(name, "input device", "device", d)
				}
			}
		}
	}
	defer disp.Close()
	input := newMergedInput(real)
	// Tests of the "a person used the screen" checks run on the simulated
	// platform, where every event comes from the control socket.
	input.countInjected = plat == "sim" && conf.Bool("SIM_COUNT_INJECTED_INPUT", false)
	defer input.Close()

	client := &hal.Client{Path: l.HardwareSocket()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exitCode := 0

	env := ui.Env{Display: disp, Input: input, Log: log, Version: Version, SSHInfo: sshInfo(l), RecoveryOnly: recovery, RecoveryReason: reason,
		BootConfirm: bootConfirmPending(l), IdleSleep: time.Duration(l.Conf.Int("IDLE_SLEEP_MIN", 10)) * time.Minute,
		PowerOffImage: l.PowerOffImage(), LockFile: l.LockFile(), UnlockedMark: filepath.Join(l.Run, "unlocked"), BootID: bootID()}
	var lib *library.Library
	if recovery {
		env.HW = fallbackHardware{client, conf}
	} else {
		env.HW = client
		data, err := store.New(l.Data)
		if err != nil {
			log.Error(name, "data directory unusable", "dir", l.Data, "error", err.Error())
			return 1
		}
		cache, err := store.New(l.Cache)
		if err != nil {
			log.Error(name, "cache directory unusable", "dir", l.Cache, "error", err.Error())
			return 1
		}
		if n := data.CleanTemp(); n > 0 {
			log.Info(name, "removed unfinished writes left by a power loss", "files", n)
		}
		env.Data, env.Helper = data, l.PDFHelper()
		var app *ui.App
		lib, err = library.Open(library.Options{Data: data, Cache: cache, BooksDir: l.Books, ExportsDir: l.Exports, Helper: env.Helper, Log: log,
			OnChange: func(why string) {
				if app != nil {
					app.OnLibraryChange(why)
				}
			}})
		if err != nil {
			log.Error(name, "cannot open the library", "error", err.Error())
			return 1
		}
		env.Lib = lib
		env.Dict = dict.NewSet(l.Dicts)
		if _, err := os.Stat(l.Books); err == nil { // the storage is there: show where dictionaries go
			_ = os.MkdirAll(l.Dicts, 0o755)
		}
		defer func() { app = nil }()
		env.SystemAction = func(action string) error {
			switch action {
			case "restart-ui":
				go func() { time.Sleep(300 * time.Millisecond); cancel() }()
				return nil
			case "rollback":
				if l.PreviousVersion() == "" {
					return errors.New(i18n.T("没有可以回滚的上一个版本"))
				}
				return runTool(l, log, "readeros-rollback.sh", "--yes")
			case "stock":
				return leaveToStock(l, log)
			case "rescue":
				return SetRescue(l, log, true, "switched on in the recovery screen")
			}
			return errors.New("unknown action " + action)
		}
		app = ui.New(env)
		return serveUI(ctx, cancel, l, log, name, plat, app, lib, disp, input, inputs, client, &exitCode)
	}
	env.SystemAction = func(action string) error {
		switch action {
		case "restart-ui":
			_ = os.Remove(forceRecoveryFlag(l))
			go func() { time.Sleep(300 * time.Millisecond); cancel() }()
			return nil
		case "rollback":
			if l.PreviousVersion() == "" {
				return errors.New(i18n.T("没有可以回滚的上一个版本"))
			}
			if err := runTool(l, log, "readeros-rollback.sh", "--yes"); err != nil {
				return err
			}
			_ = os.Remove(forceRecoveryFlag(l))
			go func() { time.Sleep(300 * time.Millisecond); cancel() }()
			return nil
		case "stock":
			return leaveToStock(l, log)
		case "rescue":
			return SetRescue(l, log, true, "switched on in the recovery screen")
		}
		return errors.New("unknown action " + action)
	}
	// The reader UI cannot run: open the second way in (see rescue.go).
	if !RescueActive(l) {
		go func() {
			if err := SetRescue(l, log, true, "the recovery screen came up: "+reason); err != nil {
				log.Error("rescue", "rescue mode is incomplete", "error", err.Error())
			}
		}()
	}
	app := ui.New(env)
	return serveUI(ctx, cancel, l, log, name, plat, app, nil, disp, input, inputs, client, &exitCode)
}

func serveUI(ctx context.Context, cancel context.CancelFunc, l Layout, log *Log, role, plat string, app *ui.App, lib *library.Library,
	disp hal.Display, input *mergedInput, inputs []string, client *hal.Client, exitCode *int) int {
	started := time.Now()
	state := func() (ui.State, bool) {
		var st ui.State
		ok := app.Do(func() { st = app.State() }, 8*time.Second)
		return st, ok
	}
	touch := func(kind hal.EventKind, x, y int) {
		px, py := toPhysical(x, y, disp.Info(), disp.Rotation())
		input.inject(hal.InputEvent{Kind: kind, X: px, Y: py})
	}
	handle := func(req CtlRequest) CtlReply {
		fail := func(msg string) CtlReply { return CtlReply{Error: msg} }
		ok := func(v any) CtlReply {
			data, _ := json.Marshal(v)
			return CtlReply{OK: true, Data: data}
		}
		switch req.Cmd {
		case "ping", "state":
			st, alive := state()
			if !alive {
				return fail("the UI loop does not answer")
			}
			info := AppInfo{Version: Version, Pid: os.Getpid(), Role: role, UptimeSec: int(time.Since(started).Seconds()), Display: disp.Info(), Inputs: inputs,
				Hardware: client.Ping() == nil, RSSKB: RSSKB(os.Getpid()), State: st, Platform: plat, BooksDir: l.Books, ExportsDir: l.Exports,
				RealInputs: input.RealPresses()}
			if lib != nil {
				info.Books = lib.Count("")
			}
			return ok(info)
		case "input":
			return ok(map[string]any{"realInputs": input.RealPresses(), "devices": input.Diag()})
		case "hits":
			var hits map[string][4]int
			if !app.Do(func() { hits = app.Hits() }, 8*time.Second) {
				return fail("the UI loop does not answer")
			}
			return ok(hits)
		case "rescan":
			if lib == nil {
				return fail("no library in recovery mode")
			}
			app.Do(func() { app.Rescan("ctl") }, 8*time.Second)
			return ok(nil)
		case "scan-hold":
			// A computer that is sending files asks the folder check to wait
			// (seconds in X, 0 ends it); see ui.App.HoldScans.
			var held time.Duration
			if !app.Do(func() {
				app.HoldScans(time.Duration(req.X) * time.Second)
				held = app.ScansHeld()
			}, 8*time.Second) {
				return fail("the UI loop does not answer")
			}
			return ok(map[string]any{"heldSec": int(held.Round(time.Second).Seconds())})
		case "export-notes":
			// Notes are exported from a computer (over SSH), not on the device:
			// the file lands in the Exports folder, to be copied from there.
			if lib == nil {
				return fail("no library in recovery mode")
			}
			format := req.ID
			if format == "" {
				format = "md"
			}
			ex, err := lib.ExportNotes(format, "")
			if err != nil {
				return fail(err.Error())
			}
			return ok(map[string]any{"path": ex.Path, "items": ex.ItemCount, "format": format})
		case "screenshot":
			if !filepath.IsAbs(req.Path) {
				return fail("screenshot needs an absolute path")
			}
			var buf bytes.Buffer
			if !app.Do(func() { _ = png.Encode(&buf, app.Frame()) }, 8*time.Second) {
				return fail("the UI loop does not answer")
			}
			if err := store.AtomicWrite(req.Path, buf.Bytes(), 0o644); err != nil {
				return fail(err.Error())
			}
			return ok(map[string]any{"path": req.Path, "bytes": buf.Len()})
		case "tap":
			x, y := req.X, req.Y
			if req.ID != "" {
				var hits map[string][4]int
				app.Do(func() { hits = app.Hits() }, 8*time.Second)
				r, found := hits[req.ID]
				if !found {
					return fail("no touch region " + req.ID)
				}
				x, y = (r[0]+r[2])/2, (r[1]+r[3])/2
			}
			touch(hal.TouchDown, x, y)
			touch(hal.TouchUp, x, y)
			return ok(nil)
		case "swipe":
			touch(hal.TouchDown, req.X, req.Y)
			for i := 1; i <= 5; i++ {
				touch(hal.TouchMove, req.X+(req.X2-req.X)*i/5, req.Y+(req.Y2-req.Y)*i/5)
			}
			touch(hal.TouchUp, req.X2, req.Y2)
			return ok(nil)
		case "key":
			k, found := map[string]hal.Key{"next": hal.KeyNext, "prev": hal.KeyPrev, "power": hal.KeyPower, "home": hal.KeyHome}[req.Key]
			if !found {
				return fail("unknown key " + req.Key)
			}
			input.inject(hal.InputEvent{Kind: hal.KeyDown, Key: k})
			input.inject(hal.InputEvent{Kind: hal.KeyUp, Key: k})
			return ok(nil)
		case "lock-reload":
			// "readeros lock set / clear" changed the passcode file.
			if !app.Do(func() { app.ReloadLock() }, 8*time.Second) {
				return fail("the UI loop does not answer")
			}
			return ok(nil)
		case "poweroff-picture":
			// The system is going down (see tools/readeros-shutdown.sh).
			if !app.Do(func() { app.ShowPowerOffPicture() }, 8*time.Second) {
				return fail("the UI loop does not answer")
			}
			return ok(nil)
		case "quit":
			go func() { time.Sleep(100 * time.Millisecond); cancel() }()
			return ok(nil)
		}
		return fail("unknown command " + req.Cmd)
	}
	ctl, err := ListenCtl(l.AppSocket(), handle)
	if err != nil {
		log.Error(role, "cannot open the control socket", "error", err.Error())
		return 1
	}
	defer ctl.Close()

	sig := make(chan os.Signal, 2)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-sig
		cancel()
	}()
	if lib != nil {
		go app.Post(func() { app.Rescan("boot") })
	}
	if err := app.Run(ctx); err != nil {
		log.Error(role, "UI loop failed", "error", err.Error())
		return 1
	}
	if lib != nil {
		lib.WaitIndexed()
	}
	log.Info(role, "stopped")
	return *exitCode
}

// RunHardware runs the hardware service: the only process that touches the
// front light, battery gauge, power management, Wi-Fi and USB gadget.
func RunHardware(l Layout) int {
	log := openLog(l, "hardware")
	defer log.Close()
	conf := l.Conf
	plat := platform(l)
	var sys *hal.System
	var sim *hal.Sim
	if plat == "sim" {
		if conf.Get("SIM_WIFI_NETWORKS", "") == "" {
			// the simulated access points shipped with the release
			withNetworks := hal.Config{}
			for k, v := range conf {
				withNetworks[k] = v
			}
			withNetworks["SIM_WIFI_NETWORKS"] = filepath.Join(l.Current(), "config", "sim-wifi-networks.json")
			conf = withNetworks
		}
		sys, sim = hal.NewSimSystem(conf, filepath.Join(l.Data, "sim"))
	} else {
		var problems []string
		sys, problems = hal.NewRealSystem(conf, l.Data)
		for _, p := range problems {
			log.Error("hardware", "capability not available", "detail", p)
		}
	}
	log.Info("hardware", "starting", "version", Version, "platform", plat, "pid", os.Getpid())
	if mode := conf.Get("USB_DEFAULT_MODE", "keep"); mode != "keep" && sys.USB != nil {
		go applyUSBDefault(sys.USB, mode, log, 3*time.Second, 100)
	}
	srv := &hal.Server{Sys: sys, Sim: sim, Log: log.Printf}
	// Rescue mode has turned the radio on: a restart of this service must
	// not turn it off again. Nor may the state wanted at boot undo what the
	// user switches in the settings while it is still being enforced.
	if mode := wifiAtBoot(conf); mode != "keep" && sys.Wifi != nil {
		// 20 checks, one minute: on the Kindle the radio came back up to 15 s
		// after a request that had been accepted during the vendor's start-up.
		go applyWifiAtBoot(sys.Wifi, mode, log, 3*time.Second, 100, 20, func() bool { return RescueActive(l) || srv.WifiAsked.Load() })
	}
	if err := srv.Listen(l.HardwareSocket()); err != nil {
		log.Error("hardware", "cannot open the socket", "error", err.Error())
		return 1
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	select {
	case <-sig:
	case err := <-done:
		if err != nil {
			log.Error("hardware", "server stopped", "error", err.Error())
			return 1
		}
	}
	srv.Close()
	log.Info("hardware", "stopped")
	return 0
}

// ---- supervisors -----------------------------------------------------------------------

// applyUSBDefault sets the USB mode configured for the boot. The system
// service that switches the gadget may come up after this one (volumd on a
// Kindle), so a failed attempt is repeated for a while. The first and the
// last failure are logged, not every one.
func applyUSBDefault(usb hal.USB, mode string, log *Log, every time.Duration, tries int) bool {
	var last error
	for i := 0; i < tries; i++ {
		if i > 0 {
			time.Sleep(every)
		}
		err := usb.SetMode(mode)
		if err == nil {
			log.Info("hardware", "USB mode set", "mode", mode, "attempt", i+1)
			return true
		}
		if i == 0 {
			log.Error("hardware", "cannot set the USB mode yet, trying again", "mode", mode, "error", err.Error())
		}
		last = err
	}
	if last != nil {
		log.Error("hardware", "cannot set the USB mode", "mode", mode, "attempts", tries, "error", last.Error())
	}
	return false
}

// applyWifiAtBoot switches the radio to its state after a boot and makes sure
// it stays there. This service starts before the vendor's own daemons: on a
// Kindle the one that owns the radio switch does not answer at first, and
// while it is starting it accepts the request without acting on it. So the
// request is repeated until the radio has been seen in the wanted state
// confirm times in a row. It gives way (the function rescue) to rescue mode,
// which wants the radio on, and to the user, who switched it in the settings.
func applyWifiAtBoot(wifi hal.Wifi, mode string, log *Log, every time.Duration, tries, confirm int, rescue func() bool) bool {
	want := mode == "on"
	var last error
	sets, seen := 0, 0
	for i := 0; i < tries; i++ {
		if i > 0 {
			time.Sleep(every)
		}
		if rescue != nil && rescue() {
			log.Info("hardware", "Wi-Fi is left as it is: rescue mode is on, or it was switched by hand")
			return false
		}
		if sets > 0 {
			if st, err := wifi.Status(); err == nil && st.Enabled == want {
				if seen++; seen >= confirm {
					log.Info("hardware", "Wi-Fi switched at boot", "wanted", mode, "requests", sets)
					return true
				}
				continue
			}
			seen = 0
		}
		err := wifi.SetEnabled(want)
		if err != nil {
			if last == nil {
				log.Error("hardware", "cannot switch Wi-Fi yet, trying again", "wanted", mode, "error", err.Error())
			}
			last = err
			continue
		}
		if sets > 0 {
			log.Info("hardware", "Wi-Fi is not in the wanted state, switching again", "wanted", mode, "requests", sets+1)
		}
		sets++
	}
	if sets > 0 {
		log.Error("hardware", "Wi-Fi does not stay in the wanted state", "wanted", mode, "requests", sets)
	} else if last != nil {
		log.Error("hardware", "cannot switch Wi-Fi at boot", "wanted", mode, "attempts", tries, "error", last.Error())
	}
	return false
}

// bootID names this boot of the system ("" where the kernel does not tell).
func bootID() string {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func baseSpec(l Layout, name string, log *Log) Spec {
	c := l.Conf
	sec := func(key string, def int) time.Duration { return time.Duration(c.Int(key, def)) * time.Second }
	ms := func(key string, def int) time.Duration { return time.Duration(c.Int(key, def)) * time.Millisecond }
	out := OpenLog(l.Logs, name+".out", c.Int("LOG_MAX_KB", 512), 1)
	return Spec{
		Name: name, Log: log, Out: out,
		StatePath: l.StateFile(name), PidPath: filepath.Join(l.Run, name+".pid"),
		StartTimeout: sec("START_TIMEOUT_SEC", 45), HealthEvery: sec("HEALTH_INTERVAL_SEC", 10), HealthFailures: c.Int("HEALTH_FAILURES", 3),
		MinBackoff: ms("RESTART_MIN_MS", 1000), MaxBackoff: ms("RESTART_MAX_MS", 30000), StableAfter: sec("STABLE_AFTER_SEC", 60),
		StopGrace: sec("STOP_GRACE_SEC", 5),
	}
}

// AppSpec supervises the user interface. When the UI keeps failing it first
// rolls back to the previous release (once per boot) and then falls back to
// the recovery screen run from the known-good binary.
func AppSpec(l Layout, log *Log) Spec {
	spec := baseSpec(l, "app", log)
	crashed := ""
	rolledBack := false
	spec.CrashLimit = l.Conf.Int("CRASH_LIMIT", 4)
	spec.Health = func() error {
		_, err := PingApp(l, 5*time.Second)
		return err
	}
	spec.Command = func() (Command, error) {
		reason := crashed
		if data, err := os.ReadFile(forceRecoveryFlag(l)); err == nil {
			reason = strings.TrimSpace(string(data))
			if reason == "" {
				reason = i18n.T("已通过 readeros recovery 命令进入恢复模式。")
			}
		}
		if reason != "" {
			return Command{Path: l.StableBinary(), Args: []string{"recovery-ui", "--reason", reason}, Mode: "recovery"}, nil
		}
		bin := l.Binary()
		if _, err := os.Stat(bin); err != nil {
			return Command{}, fmt.Errorf("no installed release: %s is missing", bin)
		}
		return Command{Path: bin, Args: []string{"app"}}, nil
	}
	spec.OnRestartRequest = func() { crashed = "" } // an explicit restart tries the normal UI again
	spec.OnExit = func(cmd Command, code int, requested bool) {
		if cmd.Mode == "recovery" && code == 0 {
			crashed = "" // the user chose "restart the interface"
		}
	}
	spec.OnCrashLoop = func(failures int, lastErr string) {
		version := l.InstalledVersion()
		log.Error("supervisor", "the UI keeps failing", "version", version, "failures", failures, "error", lastErr)
		note := fmt.Sprintf("%s %s failures=%d error=%s\n", time.Now().UTC().Format(time.RFC3339), version, failures, strings.ReplaceAll(lastErr, "\n", " "))
		_ = os.MkdirAll(filepath.Join(l.Data, "system"), 0o755)
		if f, err := os.OpenFile(filepath.Join(l.Data, "system", "failed-releases.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.WriteString(note)
			f.Close()
		}
		// An installer that is checking this very release rolls it back itself.
		installing := false
		if st, err := os.Stat(filepath.Join(l.Run, "update-in-progress")); err == nil && time.Since(st.ModTime()) < 15*time.Minute {
			installing = true
			log.Info("supervisor", "an installer is checking this release: leaving the rollback to it")
		}
		if !installing && !rolledBack && l.Conf.Bool("AUTO_ROLLBACK", true) && l.PreviousVersion() != "" {
			rolledBack = true
			prev := l.PreviousVersion()
			if err := runTool(l, log, "readeros-rollback.sh", "--yes", "--auto", "--from-supervisor"); err == nil {
				log.Info("supervisor", "rolled back automatically", "from", version, "to", prev)
				return
			} else {
				log.Error("supervisor", "automatic rollback failed", "error", err.Error())
			}
		}
		crashed = fmt.Sprintf(i18n.T("ReaderOS 界面（版本 %s）连续 %d 次启动失败，已进入恢复模式。阅读数据没有被修改。"), version, failures)
	}
	return spec
}

// HardwareSpec supervises the hardware service. It is restarted forever.
func HardwareSpec(l Layout, log *Log) Spec {
	spec := baseSpec(l, "hardware", log)
	client := &hal.Client{Path: l.HardwareSocket()}
	spec.Health = client.Ping
	spec.StartTimeout = 20 * time.Second
	spec.Command = func() (Command, error) {
		bin := l.Binary()
		if _, err := os.Stat(bin); err != nil {
			bin = l.StableBinary()
		}
		return Command{Path: bin, Args: []string{"hardware"}}, nil
	}
	return spec
}

// SSHKeyDir is where the host key lives: /etc/readeros/ssh when it can be
// written (or already holds a key), otherwise the data partition (read-only
// root file systems).
func SSHKeyDir(l Layout) string {
	etc := filepath.Join(l.Etc, "ssh")
	if _, err := os.Stat(filepath.Join(etc, "dropbear_ed25519_host_key")); err == nil {
		return etc
	}
	probe := filepath.Join(etc, ".write-test")
	if os.MkdirAll(etc, 0o700) == nil {
		if f, err := os.Create(probe); err == nil {
			f.Close()
			_ = os.Remove(probe)
			return etc
		}
	}
	return filepath.Join(l.Data, "ssh")
}

// EnsureSSHFiles creates the host key on the device (a private key is never
// shipped in a package) and repairs the permissions SSH insists on.
func EnsureSSHFiles(l Layout, log *Log) (hostKey string, err error) {
	dir := SSHKeyDir(l)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	_ = os.Chmod(dir, 0o700)
	hostKey = filepath.Join(dir, "dropbear_ed25519_host_key")
	if st, statErr := os.Stat(hostKey); statErr != nil || st.Size() == 0 {
		_ = os.Remove(hostKey)
		out, runErr := exec.Command(l.Dropbear(), "dropbearkey", "-t", "ed25519", "-f", hostKey).CombinedOutput()
		if runErr != nil {
			return hostKey, fmt.Errorf("cannot create the host key: %v: %s", runErr, strings.TrimSpace(string(out)))
		}
		if log != nil {
			log.Info("ssh", "host key created on this device", "file", hostKey)
		}
	}
	_ = os.Chmod(hostKey, 0o600)
	authDir := sshAuthDir(l)
	_ = os.Chmod(authDir, 0o700)
	if _, err := os.Stat(filepath.Join(authDir, "authorized_keys")); err == nil {
		_ = os.Chmod(filepath.Join(authDir, "authorized_keys"), 0o600)
	}
	return hostKey, nil
}

func sshAuthDir(l Layout) string {
	if v := l.Conf["SSH_AUTHORIZED_KEYS_DIR"]; v != "" && os.Getenv("READEROS_SSH_AUTHORIZED_KEYS_DIR") == "" {
		return l.Root + v
	}
	return l.Conf.Get("SSH_AUTHORIZED_KEYS_DIR", filepath.Join(l.Etc, "ssh"))
}

// SSHBanner connects to a local port and returns the SSH identification line.
func SSHBanner(port string, timeout time.Duration) (string, error) {
	return tcpBanner("127.0.0.1:"+port, timeout)
}

// SSHSpec supervises the SSH server. It depends on nothing else in ReaderOS:
// it runs from the stable copy of the server binary, it is restarted forever
// and it is never touched by updates of the application.
func SSHSpec(l Layout, log *Log) Spec {
	spec := baseSpec(l, "ssh", log)
	spec.MaxBackoff = 10 * time.Second
	spec.StartTimeout = 20 * time.Second
	spec.ChildOnly = true // open sessions survive a restart of the listener
	ports := sshPorts(l)
	var networkUp sync.Once
	spec.Health = func() error {
		var last error
		for _, p := range ports {
			banner, err := SSHBanner(p, 3*time.Second)
			if err == nil && strings.HasPrefix(banner, "SSH-") {
				return nil
			}
			if err == nil {
				err = fmt.Errorf("port %s answered %q", p, banner)
			}
			last = err
		}
		return last
	}
	spec.Command = func() (Command, error) {
		bin := l.Dropbear()
		if _, err := os.Stat(bin); err != nil {
			return Command{}, fmt.Errorf("SSH server binary missing: %s", bin)
		}
		hostKey, err := EnsureSSHFiles(l, log)
		if err != nil {
			return Command{}, err
		}
		args := []string{"dropbear", "-F", "-E", "-r", hostKey, "-P", filepath.Join(l.Run, "dropbear.pid"), "-D", sshAuthDir(l)}
		for _, p := range ports {
			args = append(args, "-p", p)
		}
		if !l.Conf.Bool("SSH_PASSWORD_AUTH", false) {
			args = append(args, "-s") // public keys only
		}
		args = append(args, strings.Fields(l.Conf.Get("SSH_EXTRA_ARGS", ""))...)
		_ = os.WriteFile(filepath.Join(l.Run, "ssh.ports"), []byte(strings.Join(ports, " ")+"\n"), 0o644)
		cmd := Command{Path: bin, Args: args}
		hook := l.Conf.Get("SSH_NETWORK_UP_CMD", "")
		firewall := l.Conf.Get("SSH_FIREWALL_CMD", "")
		// A failing hook never keeps the SSH server from starting.
		cmd.PreStart = func() error {
			if hook != "" {
				// Bring the network link up once per boot. Later restarts of the
				// listener must not undo a USB mode the user chose in the settings.
				networkUp.Do(func() {
					if out, err := exec.Command("/bin/sh", "-c", hook).CombinedOutput(); err != nil && log != nil {
						log.Error("ssh", "SSH_NETWORK_UP_CMD failed", "error", err.Error(), "output", strings.TrimSpace(string(out)))
					}
				})
			}
			if firewall != "" {
				// Every start, and once more a minute later: the firewall of
				// the device may be (re)loaded after this service came up.
				apply := func() {
					openSSHFirewall(firewall, ports, log)
					if RescueActive(l) {
						_ = forEachPort(l, log, "SSH_RESCUE_OPEN_CMD")
					}
				}
				apply()
				time.AfterFunc(time.Minute, apply)
			}
			return nil
		}
		return cmd, nil
	}
	return spec
}

// openSSHFirewall runs SSH_FIREWALL_CMD for every SSH port (%p = port).
func openSSHFirewall(tmpl string, ports []string, log *Log) {
	for _, p := range ports {
		out, err := exec.Command("/bin/sh", "-c", strings.ReplaceAll(tmpl, "%p", p)).CombinedOutput()
		if err != nil && log != nil {
			log.Error("ssh", "SSH_FIREWALL_CMD failed", "port", p, "error", err.Error(), "output", strings.TrimSpace(string(out)))
		}
	}
}

// Supervise runs the supervisor of one service until it is told to stop.
// SIGHUP restarts the supervised process, SIGTERM stops both.
func Supervise(l Layout, service string) int {
	log := openLog(l, "supervisor-"+service)
	defer log.Close()
	var spec Spec
	switch service {
	case "app":
		spec = AppSpec(l, log)
	case "hardware":
		spec = HardwareSpec(l, log)
	case "ssh":
		spec = SSHSpec(l, log)
	default:
		fmt.Fprintln(os.Stderr, "readeros supervise: unknown service", service)
		return 64
	}
	sup := NewSupervisor(spec)
	// The parent-death signal of the children is bound to the thread that
	// starts them: keep this goroutine on one thread for good.
	runtime.LockOSThread()
	ctx, cancel := context.WithCancel(context.Background())
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	go func() {
		for s := range sig {
			if s == syscall.SIGHUP {
				log.Info("supervisor", "restart requested by signal", "service", service)
				sup.RequestRestart()
				continue
			}
			cancel()
			return
		}
	}()
	log.Info("supervisor", "supervising", "service", service, "version", Version, "pid", os.Getpid())
	if err := sup.Run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "readeros supervise "+service+":", err)
		if errors.Is(err, ErrAlreadyRunning) {
			return 75
		}
		return 1
	}
	return 0
}

// RSSKB is the resident memory of a process in kB (0 when unknown).
func RSSKB(pid int) int {
	if data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				f := strings.Fields(line)
				if len(f) >= 2 {
					n, _ := strconv.Atoi(f[1])
					return n
				}
			}
		}
		return 0
	}
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}
