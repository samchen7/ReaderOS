package svc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"readeros/internal/hal"
)

func testSpec(t *testing.T, name string) (Spec, string) {
	t.Helper()
	dir := t.TempDir()
	return Spec{
		Name: name, StatePath: filepath.Join(dir, name+".state.json"), PidPath: filepath.Join(dir, name+".pid"),
		StartTimeout: 2 * time.Second, HealthEvery: 50 * time.Millisecond, HealthFailures: 2,
		MinBackoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond, StableAfter: time.Hour, StopGrace: time.Second,
		Log: OpenLog(dir, "supervisor-"+name, 64, 1),
	}, dir
}

func sleeper() (Command, error) {
	return Command{Path: "/bin/sh", Args: []string{"-c", "sleep 300"}}, nil
}

// start runs a supervisor in the background and stops it with the test.
func start(t *testing.T, spec Spec) *Supervisor {
	t.Helper()
	sup := NewSupervisor(spec)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- sup.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("supervisor did not stop")
		}
	})
	return sup
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func TestSupervisorRestartsACrashedProcess(t *testing.T) {
	spec, _ := testSpec(t, "crash")
	spec.Command = sleeper
	sup := start(t, spec)
	waitFor(t, "first start", 3*time.Second, func() bool { return sup.State().Phase == "running" })
	first := sup.State().ChildPid
	if err := syscall.Kill(first, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "automatic restart", 3*time.Second, func() bool {
		st := sup.State()
		return st.Phase == "running" && st.ChildPid != 0 && st.ChildPid != first
	})
	st := sup.State()
	if st.Starts != 2 || st.TotalFailures != 1 {
		t.Fatalf("starts=%d totalFailures=%d, want 2 and 1", st.Starts, st.TotalFailures)
	}
	// the published state file says the same (it is written just after the change)
	waitFor(t, "state file", 2*time.Second, func() bool {
		disk, err := ReadState(spec.StatePath)
		return err == nil && disk.ChildPid == st.ChildPid && disk.Healthy && disk.Starts == 2
	})
}

func TestSupervisorBacksOffAndStartTimeout(t *testing.T) {
	spec, _ := testSpec(t, "timeout")
	spec.Command = sleeper
	spec.StartTimeout = 200 * time.Millisecond
	spec.Health = func() error { return errors.New("not answering") }
	sup := start(t, spec)
	waitFor(t, "two start timeouts", 5*time.Second, func() bool { return sup.State().TotalFailures >= 2 })
	st := sup.State()
	if !strings.Contains(st.LastError, "start timeout") {
		t.Fatalf("last error %q does not mention the start timeout", st.LastError)
	}
	if st.Healthy {
		t.Fatal("a process that never answered must not be reported healthy")
	}
}

func TestSupervisorRestartsWhenHealthChecksFail(t *testing.T) {
	spec, _ := testSpec(t, "health")
	spec.Command = sleeper
	var sick atomic.Bool
	spec.Health = func() error {
		if sick.Load() {
			return errors.New("hung")
		}
		return nil
	}
	sup := start(t, spec)
	waitFor(t, "healthy", 3*time.Second, func() bool { return sup.State().Healthy })
	first := sup.State().ChildPid
	sick.Store(true)
	waitFor(t, "kill of the hung process", 3*time.Second, func() bool { return sup.State().TotalFailures == 1 })
	if Alive(first) {
		// reaped by the supervisor; give the kernel a moment
		time.Sleep(100 * time.Millisecond)
	}
	sick.Store(false)
	waitFor(t, "healthy again", 3*time.Second, func() bool { st := sup.State(); return st.Healthy && st.ChildPid != first })
	if !strings.Contains(readFile(t, filepath.Join(filepath.Dir(spec.StatePath), "supervisor-health.log")), "health check failed") {
		t.Fatal("the log does not explain the restart")
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSupervisorCrashLoopFallsBackToRecovery(t *testing.T) {
	spec, _ := testSpec(t, "loop")
	var recovery atomic.Bool
	var loops, reported atomic.Int32
	spec.CrashLimit = 3
	spec.Command = func() (Command, error) {
		if recovery.Load() {
			return Command{Path: "/bin/sh", Args: []string{"-c", "sleep 300"}, Mode: "recovery"}, nil
		}
		return Command{Path: "/bin/sh", Args: []string{"-c", "exit 3"}}, nil
	}
	spec.OnCrashLoop = func(failures int, lastErr string) {
		loops.Add(1)
		reported.Store(int32(failures))
		recovery.Store(true)
	}
	sup := start(t, spec)
	waitFor(t, "recovery mode", 5*time.Second, func() bool { st := sup.State(); return st.Mode == "recovery" && st.Phase == "running" })
	if loops.Load() != 1 || reported.Load() != 3 {
		t.Fatalf("OnCrashLoop called %d times with %d failures, want once with 3", loops.Load(), reported.Load())
	}
	if st := sup.State(); st.LastExitCode != 3 && st.TotalFailures != 3 {
		t.Fatalf("state after the loop: %+v", st)
	}
}

func TestRequestedRestartIsNotAFailure(t *testing.T) {
	spec, _ := testSpec(t, "restart")
	spec.Command = sleeper
	var asked atomic.Int32
	spec.OnRestartRequest = func() { asked.Add(1) }
	sup := start(t, spec)
	waitFor(t, "running", 3*time.Second, func() bool { return sup.State().Phase == "running" })
	first := sup.State().ChildPid
	sup.RequestRestart()
	waitFor(t, "new process", 3*time.Second, func() bool {
		st := sup.State()
		return st.Phase == "running" && st.ChildPid != first && st.ChildPid != 0
	})
	if st := sup.State(); st.TotalFailures != 0 || st.Failures != 0 {
		t.Fatalf("a requested restart was counted as a failure: %+v", st)
	}
	if asked.Load() != 1 {
		t.Fatalf("OnRestartRequest called %d times", asked.Load())
	}
	if Alive(first) {
		time.Sleep(200 * time.Millisecond)
		if Alive(first) {
			t.Fatal("the old process is still running")
		}
	}
}

func TestOnlyOneSupervisorPerService(t *testing.T) {
	spec, _ := testSpec(t, "single")
	spec.Command = sleeper
	sup := start(t, spec)
	waitFor(t, "running", 3*time.Second, func() bool { return sup.State().Phase == "running" })
	second := NewSupervisor(spec)
	if err := second.Run(context.Background()); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second supervisor: %v, want ErrAlreadyRunning", err)
	}
	if pid, _ := strconv.Atoi(strings.TrimSpace(readFile(t, spec.PidPath))); pid != os.Getpid() {
		t.Fatalf("pid file says %d", pid)
	}
}

func TestStaleChildOfADeadSupervisorIsEnded(t *testing.T) {
	spec, _ := testSpec(t, "stale")
	// a process "left behind": it looks like a ReaderOS process and is named in the old state file
	// Two commands, so that the shell does not replace itself with "sleep"
	// and lose the command line the supervisor checks.
	stale := exec.Command("/bin/sh", "-c", "sleep 300; : readeros app")
	stale.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := stale.Start(); err != nil {
		t.Fatal(err)
	}
	go stale.Wait()
	t.Cleanup(func() { _ = syscall.Kill(-stale.Process.Pid, syscall.SIGKILL) })
	old := fmt.Sprintf(`{"service":"stale","supervisorPid":999999,"childPid":%d,"phase":"running"}`, stale.Process.Pid)
	if err := os.WriteFile(spec.StatePath, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	spec.Command = sleeper
	sup := start(t, spec)
	waitFor(t, "running", 6*time.Second, func() bool { return sup.State().Phase == "running" })
	waitFor(t, "stale process gone", 3*time.Second, func() bool { return !Alive(stale.Process.Pid) })
	if sup.State().ChildPid == stale.Process.Pid {
		t.Fatal("the supervisor adopted the stale process")
	}
}

func TestChildOnlyLeavesOpenSessionsAlone(t *testing.T) {
	// The SSH listener is stopped without its process group: sessions that
	// were forked from it keep running.
	spec, dir := testSpec(t, "sshlike")
	spec.ChildOnly = true
	pidFile := filepath.Join(dir, "session.pid")
	spec.Command = func() (Command, error) {
		return Command{Path: "/bin/sh", Args: []string{"-c", "sleep 300 & echo $! > " + pidFile + "; wait"}}, nil
	}
	sup := NewSupervisor(spec)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- sup.Run(ctx) }()
	waitFor(t, "session started", 3*time.Second, func() bool { _, err := os.Stat(pidFile); return err == nil && sup.State().Phase == "running" })
	time.Sleep(50 * time.Millisecond)
	session, _ := strconv.Atoi(strings.TrimSpace(readFile(t, pidFile)))
	listener := sup.State().ChildPid
	cancel()
	<-done
	t.Cleanup(func() { _ = syscall.Kill(session, syscall.SIGKILL) })
	waitFor(t, "listener gone", 3*time.Second, func() bool { return !Alive(listener) })
	if !Alive(session) {
		t.Fatal("stopping the listener killed the open session")
	}
}

func TestLogRotationKeepsTheDiskUsageBounded(t *testing.T) {
	dir := t.TempDir()
	log := OpenLog(dir, "svc", 1, 2) // 1 kB per file, two old files
	line := strings.Repeat("x", 99) + "\n"
	for i := 0; i < 100; i++ { // 10 kB in total
		_, _ = log.Write([]byte(line))
	}
	log.Info("scope", "last line", "key", "value with\nnewline")
	log.Close()
	entries, _ := os.ReadDir(dir)
	var names []string
	total := int64(0)
	for _, e := range entries {
		info, _ := e.Info()
		names = append(names, e.Name())
		total += info.Size()
		if info.Size() > 1024+200 {
			t.Errorf("%s has %d bytes, limit is 1 kB", e.Name(), info.Size())
		}
	}
	if strings.Join(names, " ") != "svc.log svc.log.1 svc.log.2" {
		t.Fatalf("log files: %v", names)
	}
	if total > 3*1024+400 {
		t.Fatalf("logs use %d bytes, more than three files of 1 kB", total)
	}
	last := readFile(t, filepath.Join(dir, "svc.log"))
	if !strings.Contains(last, `[INFO] scope: last line key="value with\\nnewline"`) {
		t.Fatalf("structured line not found in %q", last)
	}
	// a log directory that cannot be created must not break the caller
	broken := OpenLog(filepath.Join(dir, "svc.log", "sub"), "x", 1, 1)
	if n, err := broken.Write([]byte("still fine\n")); err != nil || n != 11 {
		t.Fatalf("write to an unusable log: %d %v", n, err)
	}
}

func TestSwitchLinkIsAtomic(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"1.0.0", "1.0.1"} {
		if err := os.MkdirAll(filepath.Join(dir, "releases", v), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "releases", v, "VERSION"), []byte(v), 0o644)
	}
	link := filepath.Join(dir, "current")
	if err := SwitchLink("releases/1.0.0", link); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var misses, reads atomic.Int64
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := os.ReadFile(filepath.Join(link, "VERSION")); err != nil {
				misses.Add(1)
			}
			reads.Add(1)
		}
	}()
	for i := 0; i < 300; i++ {
		target := "releases/1.0.0"
		if i%2 == 0 {
			target = "releases/1.0.1"
		}
		if err := SwitchLink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	if misses.Load() != 0 {
		t.Fatalf("%d of %d reads saw a missing link during the switches", misses.Load(), reads.Load())
	}
	if got, _ := os.Readlink(link); got != "releases/1.0.0" {
		t.Fatalf("link points to %s", got)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "current.*"))
	if len(left) != 0 {
		t.Fatalf("temporary links left behind: %v", left)
	}
}

func writeRelease(t *testing.T, dir string) {
	t.Helper()
	files := map[string]string{
		"bin/readeros": "binary", "tools/readeros": "#!/bin/sh\n", "tools/readeros-lib.sh": "# lib\n", "config/readeros.conf": "A=1\n",
		"runtime/readeros-pdf": "pdf", "runtime/dropbearmulti": "ssh",
	}
	rel := Manifest{Name: "readeros", Kind: "device", Version: "9.9.9", Arch: "armv7", Runtime: "r9"}
	rt := Manifest{Name: "readeros", Kind: "runtime", Version: "r9", Arch: "armv7"}
	for path, content := range files {
		full := filepath.Join(dir, path)
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		mode := os.FileMode(0o644)
		if strings.HasPrefix(path, "bin/") || strings.HasPrefix(path, "runtime/") || path == "tools/readeros" {
			mode = 0o755
		}
		if err := os.WriteFile(full, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		sum, _ := FileSHA256(full)
		mf := ManifestFile{Path: path, Bytes: int64(len(content)), SHA256: sum, Mode: fmt.Sprintf("%04o", mode)}
		if strings.HasPrefix(path, "runtime/") {
			rt.Files = append(rt.Files, mf)
		} else {
			rel.Files = append(rel.Files, mf)
		}
	}
	writeJSON := func(path string, m Manifest) {
		data := fmt.Sprintf(`{"name":%q,"kind":%q,"version":%q,"arch":%q,"runtime":%q,"files":[`, m.Name, m.Kind, m.Version, m.Arch, m.Runtime)
		for i, f := range m.Files {
			if i > 0 {
				data += ","
			}
			data += fmt.Sprintf(`{"path":%q,"bytes":%d,"sha256":%q,"mode":%q}`, f.Path, f.Bytes, f.SHA256, f.Mode)
		}
		if err := os.WriteFile(path, []byte(data+"]}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON(filepath.Join(dir, "manifest.json"), rel)
	writeJSON(filepath.Join(dir, "runtime", "manifest.json"), rt)
}

func TestVerifyReleaseDetectsDamage(t *testing.T) {
	good := t.TempDir()
	writeRelease(t, good)
	if m, problems := VerifyRelease(good); len(problems) != 0 || m.Version != "9.9.9" {
		t.Fatalf("intact release rejected: %v", problems)
	}
	damage := map[string]func(dir string){
		"SHA-256 mismatch for config/readeros.conf": func(dir string) { _ = os.WriteFile(filepath.Join(dir, "config/readeros.conf"), []byte("A=2\n"), 0o644) },
		"bin/readeros has 5 bytes":                  func(dir string) { _ = os.WriteFile(filepath.Join(dir, "bin/readeros"), []byte("short"), 0o755) },
		"missing tools/readeros-lib.sh":             func(dir string) { _ = os.Remove(filepath.Join(dir, "tools/readeros-lib.sh")) },
		"bin/readeros is not executable":            func(dir string) { _ = os.Chmod(filepath.Join(dir, "bin/readeros"), 0o644) },
		"SHA-256 mismatch for runtime/readeros-pdf": func(dir string) { _ = os.WriteFile(filepath.Join(dir, "runtime/readeros-pdf"), []byte("pdX"), 0o755) },
		"tools/readeros is a symlink": func(dir string) {
			_ = os.Remove(filepath.Join(dir, "tools/readeros"))
			_ = os.Symlink("/bin/sh", filepath.Join(dir, "tools/readeros"))
		},
		"runtime bundle missing": func(dir string) { _ = os.Remove(filepath.Join(dir, "runtime/manifest.json")) },
	}
	for want, breakIt := range damage {
		dir := t.TempDir()
		writeRelease(t, dir)
		breakIt(dir)
		_, problems := VerifyRelease(dir)
		if !strings.Contains(strings.Join(problems, "\n"), want) {
			t.Errorf("damage %q not reported; problems: %v", want, problems)
		}
	}
	// a manifest that points outside the release is refused
	evil := t.TempDir()
	writeRelease(t, evil)
	data := readFile(t, filepath.Join(evil, "manifest.json"))
	_ = os.WriteFile(filepath.Join(evil, "manifest.json"), []byte(strings.Replace(data, `"config/readeros.conf"`, `"../../etc/passwd"`, 1)), 0o644)
	if _, problems := VerifyRelease(evil); !strings.Contains(strings.Join(problems, "\n"), "unsafe path") {
		t.Errorf("path traversal not reported: %v", problems)
	}
}

func TestLayoutSeparatesSystemApplicationAndUserData(t *testing.T) {
	root := t.TempDir()
	t.Setenv("READEROS_ROOT", root)
	for _, k := range []string{"READEROS_ETC_DIR", "READEROS_BASE_DIR", "READEROS_DATA_DIR", "READEROS_LOG_DIR", "READEROS_RUN_DIR", "READEROS_BOOKS_DIR", "READEROS_EXPORTS_DIR", "READEROS_CACHE_DIR"} {
		t.Setenv(k, "")
	}
	l := LoadLayout()
	want := map[string]string{l.Base: "/opt/readeros", l.Etc: "/etc/readeros", l.Data: "/var/lib/readeros", l.Logs: "/var/log/readeros",
		l.Run: "/var/run/readeros", l.Books: "/mnt/user/Documents/Books", l.Exports: "/mnt/user/Documents/Exports", l.Cache: "/var/lib/readeros/cache"}
	for got, w := range want {
		if got != root+w {
			t.Errorf("default layout: got %s, want %s", got, root+w)
		}
	}
	// the Kindle layout file moves data and books without touching the application
	_ = os.MkdirAll(l.Etc, 0o755)
	_ = os.WriteFile(filepath.Join(l.Etc, "layout.conf"), []byte("DATA_DIR=/var/local/readeros\nBOOKS_DIR=/mnt/us/documents/Books\n"), 0o644)
	k := LoadLayout()
	if k.Data != root+"/var/local/readeros" || k.Books != root+"/mnt/us/documents/Books" || k.Base != root+"/opt/readeros" || k.Cache != root+"/var/local/readeros/cache" {
		t.Fatalf("layout.conf not applied: %+v", k)
	}
	// releases: current and previous are read from the links
	for _, v := range []string{"1.0.0", "1.0.1"} {
		_ = os.MkdirAll(filepath.Join(k.Base, "releases", v, "bin"), 0o755)
		_ = os.WriteFile(filepath.Join(k.Base, "releases", v, "bin", "readeros"), []byte("x"), 0o755)
	}
	_ = SwitchLink("releases/1.0.1", k.Current())
	_ = SwitchLink("releases/1.0.0", filepath.Join(k.Base, "previous"))
	if k.InstalledVersion() != "1.0.1" || k.PreviousVersion() != "1.0.0" {
		t.Fatalf("versions: %q %q", k.InstalledVersion(), k.PreviousVersion())
	}
	if k.StableBinary() != k.Binary() {
		t.Fatal("without a stable copy the active binary is used")
	}
}

// A press of the power key is no proof that the screen can be operated.
func TestPowerKeyIsNotProofOfUse(t *testing.T) {
	m := newMergedInput(nil)
	m.countInjected = true
	m.inject(hal.InputEvent{Kind: hal.KeyDown, Key: hal.KeyPower})
	m.inject(hal.InputEvent{Kind: hal.KeyUp, Key: hal.KeyPower})
	if n := m.RealPresses(); n != 0 {
		t.Fatalf("power key counted as use: %d", n)
	}
	m.inject(hal.InputEvent{Kind: hal.KeyDown, Key: hal.KeyNext})
	m.inject(hal.InputEvent{Kind: hal.TouchDown, X: 1, Y: 1})
	m.inject(hal.InputEvent{Kind: hal.TouchUp, X: 1, Y: 1})
	if n := m.RealPresses(); n != 2 {
		t.Fatalf("a page key and a touch must count: %d", n)
	}
	if m.Diag() != nil {
		t.Fatal("no real devices: no diagnosis")
	}
}

// flakyUSB fails the first calls, like a gadget whose system service is not
// up yet at boot.
type flakyUSB struct {
	failures int
	calls    int
	mode     string
}

func (u *flakyUSB) Status() (hal.USBStatus, error) { return hal.USBStatus{Mode: u.mode}, nil }

func (u *flakyUSB) SetMode(mode string) error {
	u.calls++
	if u.calls <= u.failures {
		return os.ErrNotExist
	}
	u.mode = mode
	return nil
}

func TestUSBDefaultModeIsRetried(t *testing.T) {
	dir := t.TempDir()
	log := OpenLog(dir, "hardware", 64, 1)
	late := &flakyUSB{failures: 3}
	if !applyUSBDefault(late, hal.USBNetwork, log, time.Millisecond, 10) {
		t.Fatal("the mode was not set although the gadget came up")
	}
	if late.calls != 4 || late.mode != hal.USBNetwork {
		t.Fatalf("calls=%d mode=%q, want 4 calls and network", late.calls, late.mode)
	}
	never := &flakyUSB{failures: 1000}
	if applyUSBDefault(never, hal.USBNetwork, log, time.Millisecond, 5) {
		t.Fatal("reported success for a gadget that never came up")
	}
	if never.calls != 5 {
		t.Fatalf("calls=%d, want exactly 5 attempts", never.calls)
	}
	text, _ := os.ReadFile(filepath.Join(dir, "hardware.log"))
	if n := strings.Count(string(text), "[ERROR]"); n != 3 {
		t.Fatalf("%d error lines, want 3 (first failure twice, final failure once):\n%s", n, text)
	}
}

// TestRescueMode: the mark, the firewall commands for every SSH port and
// their order, and what the Wi-Fi radio is told.
func TestRescueMode(t *testing.T) {
	dir := t.TempDir()
	trace := filepath.Join(dir, "trace")
	l := Layout{Run: filepath.Join(dir, "run"), Conf: hal.Config{
		"SSH_PORTS":            "22 2222",
		"SSH_RESCUE_OPEN_CMD":  "echo open %p >>" + trace,
		"SSH_RESCUE_CLOSE_CMD": "echo close %p >>" + trace,
		"WIFI_ENABLE_CMD":      "echo wifi on >>" + trace,
		"WIFI_DISABLE_CMD":     "echo wifi off >>" + trace,
		"WIFI_AT_BOOT":         "off",
	}}
	log := OpenLog(dir, "rescue", 64, 1)
	if RescueActive(l) {
		t.Fatal("active before it was switched on")
	}
	if err := SetRescue(l, log, true, "test"); err != nil {
		t.Fatal(err)
	}
	if !RescueActive(l) {
		t.Fatal("no mark")
	}
	if err := SetRescue(l, log, false, ""); err != nil {
		t.Fatal(err)
	}
	if RescueActive(l) {
		t.Fatal("mark left behind")
	}
	got, _ := os.ReadFile(trace)
	want := "open 22\nopen 2222\nwifi on\nclose 22\nclose 2222\nwifi off\n"
	if string(got) != want {
		t.Fatalf("commands:\n%s\nwant:\n%s", got, want)
	}
	// a failing firewall command is reported, the rest still happens
	l.Conf["SSH_RESCUE_OPEN_CMD"] = "exit 3"
	if err := SetRescue(l, log, true, "test"); err == nil || !RescueActive(l) {
		t.Fatalf("failing command: err %v, active %v", err, RescueActive(l))
	}
	got, _ = os.ReadFile(trace)
	if !strings.HasSuffix(string(got), "wifi on\n") {
		t.Fatalf("Wi-Fi was not switched on after the failed command:\n%s", got)
	}
}

func TestWifiAtBoot(t *testing.T) {
	for conf, want := range map[string]string{"": "keep", "WIFI_AT_BOOT=off": "off", "WIFI_AT_BOOT=on": "on", "WIFI_AUTOSTART=1": "on", "WIFI_AT_BOOT=nonsense": "keep"} {
		c := hal.Config{}
		if k, v, ok := strings.Cut(conf, "="); ok {
			c[k] = v
		}
		if got := wifiAtBoot(c); got != want {
			t.Errorf("%q: %s, want %s", conf, got, want)
		}
	}
}

// lateWifi is a radio switch that refuses the first calls (the vendor daemon
// behind it is not up yet) and then accepts some without acting on them (the
// daemon is still starting).
type lateWifi struct {
	failures, ignored, calls int
	on                       bool
}

func (w *lateWifi) Status() (hal.WifiStatus, error) { return hal.WifiStatus{Enabled: w.on}, nil }
func (w *lateWifi) Scan() ([]hal.Network, error)    { return nil, nil }
func (w *lateWifi) Connect(ssid, pass string) error { return nil }
func (w *lateWifi) Disconnect() error               { return nil }
func (w *lateWifi) SetEnabled(on bool) error {
	w.calls++
	if w.calls <= w.failures {
		return os.ErrNotExist
	}
	if w.calls > w.failures+w.ignored {
		w.on = on
	}
	return nil
}

func TestWifiAtBootIsRetried(t *testing.T) {
	dir := t.TempDir()
	log := OpenLog(dir, "hardware", 64, 1)
	late := &lateWifi{failures: 3, on: true}
	if !applyWifiAtBoot(late, "off", log, time.Millisecond, 20, 3, nil) || late.calls != 4 || late.on {
		t.Fatalf("calls=%d on=%v, want 4 calls and the radio off", late.calls, late.on)
	}
	never := &lateWifi{failures: 1000, on: true}
	if applyWifiAtBoot(never, "off", log, time.Millisecond, 5, 3, nil) || never.calls != 5 {
		t.Fatalf("calls=%d, want 5 attempts and no success", never.calls)
	}
	// a request that is accepted but not acted on (seen on the Kindle) is repeated
	deaf := &lateWifi{failures: 1, ignored: 2, on: true}
	if !applyWifiAtBoot(deaf, "off", log, time.Millisecond, 20, 3, nil) || deaf.calls != 4 || deaf.on {
		t.Fatalf("calls=%d on=%v, want 4 calls and the radio off", deaf.calls, deaf.on)
	}
	stuck := &lateWifi{ignored: 1000, on: true}
	if applyWifiAtBoot(stuck, "off", log, time.Millisecond, 6, 3, nil) || !stuck.on {
		t.Fatal("reported success for a radio that stays on")
	}
	// rescue mode wants the radio on: the switch is left alone
	rescued := &lateWifi{failures: 2, on: true}
	n := 0
	if applyWifiAtBoot(rescued, "off", log, time.Millisecond, 10, 3, func() bool { n++; return n > 1 }) || !rescued.on || rescued.calls != 1 {
		t.Fatalf("calls=%d on=%v, want one attempt and the radio still on", rescued.calls, rescued.on)
	}
	text, _ := os.ReadFile(filepath.Join(dir, "hardware.log"))
	for _, want := range []string{"switching again", "does not stay in the wanted state", "rescue mode is on"} {
		if !strings.Contains(string(text), want) {
			t.Errorf("log lacks %q", want)
		}
	}
}
