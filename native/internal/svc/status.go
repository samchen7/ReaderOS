package svc

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"readeros/internal/gfx"
	"readeros/internal/hal"
	"readeros/internal/pdf"
	"readeros/internal/store"
)

func tcpBanner(addr string, timeout time.Duration) (string, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// ServiceStatus is the state of one supervised service.
type ServiceStatus struct {
	Name            string `json:"name"`
	Unit            string `json:"unit"`
	State           State  `json:"state"`
	SupervisorAlive bool   `json:"supervisorAlive"`
	ChildAlive      bool   `json:"childAlive"`
	Responding      bool   `json:"responding"`
	RSSKB           int    `json:"rssKb"`
	Detail          string `json:"detail"`
	OK              bool   `json:"ok"`
}

// Status is the answer of `readeros status`.
type Status struct {
	Version    string          `json:"version"`
	Previous   string          `json:"previous"`
	Platform   string          `json:"platform"`
	Services   []ServiceStatus `json:"services"`
	App        *AppInfo        `json:"app,omitempty"`
	Hardware   *hal.Snapshot   `json:"hardware,omitempty"`
	SSHPorts   []string        `json:"sshPorts"`
	SSHKeys    int             `json:"sshAuthorizedKeys"`
	Addresses  []string        `json:"addresses"`
	LogDir     string          `json:"logDir"`
	DataDir    string          `json:"dataDir"`
	BooksDir   string          `json:"booksDir"`
	ExportsDir string          `json:"exportsDir"`
	Recovery   bool            `json:"recovery"`
	OK         bool            `json:"ok"`
	Problems   []string        `json:"problems"`
}

// LocalAddresses lists the IPv4 addresses of the device (not loopback).
func LocalAddresses() []string {
	var out []string
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				out = append(out, ipn.IP.String()+" ("+ifc.Name+")")
			}
		}
	}
	return out
}

func countAuthorizedKeys(l Layout) int {
	data, err := os.ReadFile(filepath.Join(sshAuthDir(l), "authorized_keys"))
	if err != nil {
		return 0
	}
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			n++
		}
	}
	return n
}

// CollectStatus inspects the services.
func CollectStatus(l Layout) Status {
	st := Status{Version: l.InstalledVersion(), Previous: l.PreviousVersion(), Platform: platform(l), SSHPorts: sshPorts(l), SSHKeys: countAuthorizedKeys(l),
		Addresses: LocalAddresses(), LogDir: l.Logs, DataDir: l.Data, BooksDir: l.Books, ExportsDir: l.Exports}
	units := map[string]string{"app": "readeros.service", "hardware": "readeros-hardware.service", "ssh": "readeros-ssh.service"}
	for _, name := range []string{"app", "hardware", "ssh"} {
		s := ServiceStatus{Name: name, Unit: units[name]}
		state, err := ReadState(l.StateFile(name))
		if err == nil {
			s.State = state
			s.SupervisorAlive = Alive(state.SupervisorPid)
			s.ChildAlive = Alive(state.ChildPid)
			if s.ChildAlive {
				s.RSSKB = RSSKB(state.ChildPid)
			}
		}
		switch name {
		case "app":
			if info, err := PingApp(l, 6*time.Second); err == nil {
				s.Responding = true
				st.App = &info
				st.Recovery = info.Role != "app" || info.State.Mode == "recovery"
				s.Detail = fmt.Sprintf("%s, view %s, %d books", info.Role, info.State.View, info.Books)
				if info.Role != "app" {
					s.Detail = "recovery screen"
				}
			} else {
				s.Detail = "control socket: " + err.Error()
			}
		case "hardware":
			client := &hal.Client{Path: l.HardwareSocket()}
			if snap, err := client.Snapshot(); err == nil {
				s.Responding = true
				st.Hardware = &snap
				s.Detail = fmt.Sprintf("light %d/%d, battery %d%%, Wi-Fi %s, USB %s", snap.Frontlight, snap.FrontlightMax, snap.Battery.Percent, snap.Wifi.State, snap.USB.Mode)
			} else {
				s.Detail = "socket: " + err.Error()
			}
		case "ssh":
			var up []string
			for _, p := range st.SSHPorts {
				if banner, err := SSHBanner(p, 2*time.Second); err == nil && strings.HasPrefix(banner, "SSH-") {
					up = append(up, p)
				}
			}
			s.Responding = len(up) > 0
			s.Detail = fmt.Sprintf("listening on port %s, %d authorized key(s)", strings.Join(up, ", "), st.SSHKeys)
			if len(up) == 0 {
				s.Detail = "no SSH banner on port " + strings.Join(st.SSHPorts, ", ")
			}
		}
		s.OK = s.SupervisorAlive && s.ChildAlive && s.Responding
		if !s.OK {
			why := s.Detail
			if !s.SupervisorAlive {
				why = "supervisor is not running"
			} else if !s.ChildAlive {
				why = "process is not running (" + s.State.Phase + ", last error: " + s.State.LastError + ")"
			}
			st.Problems = append(st.Problems, name+": "+why)
		}
		st.Services = append(st.Services, s)
	}
	if st.Recovery {
		st.Problems = append(st.Problems, "the UI is in recovery mode")
	}
	if st.SSHKeys == 0 && !l.Conf.Bool("SSH_PASSWORD_AUTH", false) {
		st.Problems = append(st.Problems, "ssh: no authorized key installed, nobody can log in")
	}
	st.OK = len(st.Problems) == 0
	return st
}

// PrintStatus writes the human-readable status.
func PrintStatus(w io.Writer, st Status) {
	prev := st.Previous
	if prev == "" {
		prev = "none"
	}
	ver := st.Version
	if ver == "" {
		ver = "not installed"
	}
	fmt.Fprintf(w, "ReaderOS %s  (previous release: %s, platform: %s)\n", ver, prev, st.Platform)
	for _, s := range st.Services {
		state := "STOPPED"
		switch {
		case s.OK:
			state = "running"
		case s.ChildAlive:
			state = "NOT RESPONDING"
		case s.SupervisorAlive:
			state = "RESTARTING"
		}
		mode := ""
		if s.State.Mode == "recovery" {
			mode = " [recovery]"
		}
		fmt.Fprintf(w, "  %-26s %-15s pid %-6d starts %-3d failures %-3d mem %5.1f MB%s\n", s.Unit, state, s.State.ChildPid, s.State.Starts, s.State.TotalFailures, float64(s.RSSKB)/1024, mode)
		fmt.Fprintf(w, "  %-26s %s\n", "", s.Detail)
	}
	if len(st.Addresses) > 0 {
		for _, a := range st.Addresses {
			ip := strings.Fields(a)[0]
			fmt.Fprintf(w, "SSH:     ssh root@%s   %s  (ports: %s)\n", ip, strings.Join(strings.Fields(a)[1:], " "), strings.Join(st.SSHPorts, ", "))
		}
	} else {
		fmt.Fprintln(w, "SSH:     no network address yet (enable USB network or Wi-Fi)")
	}
	fmt.Fprintf(w, "Books:   %s\nExports: %s\nData:    %s\nLogs:    %s\n", st.BooksDir, st.ExportsDir, st.DataDir, st.LogDir)
	if st.OK {
		fmt.Fprintln(w, "Status:  OK")
		return
	}
	fmt.Fprintln(w, "Status:  PROBLEMS")
	for _, p := range st.Problems {
		fmt.Fprintln(w, "  - "+p)
	}
}

// ---- self test ---------------------------------------------------------------------------

// Check is one result of the self test.
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // pass | fail | warn | skip
	Detail string `json:"detail"`
}

// SelftestOptions select the parts of the self test.
type SelftestOptions struct {
	Services bool // also check the running services
	UIWalk   bool // drive the UI through "open a PDF, turn a page, go back"
	WifiScan bool
}

type checker struct{ list []Check }

func (c *checker) add(name, status, format string, args ...any) {
	c.list = append(c.list, Check{Name: name, Status: status, Detail: fmt.Sprintf(format, args...)})
}
func (c *checker) result(name string, err error, format string, args ...any) bool {
	if err != nil {
		c.add(name, "fail", "%v", err)
		return false
	}
	c.add(name, "pass", format, args...)
	return true
}

// minimalPDF builds a one-page PDF with a line of text.
func minimalPDF(text string) []byte {
	var sb strings.Builder
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, sb.Len())
		fmt.Fprintf(&sb, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	sb.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 400] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>")
	stream := "BT /F1 24 Tf 30 300 Td (" + text + ") Tj ET\n0 0 0 rg 30 100 240 60 re f\n"
	obj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(stream), stream))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	xref := sb.Len()
	fmt.Fprintf(&sb, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&sb, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&sb, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return []byte(sb.String())
}

func writable(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	p := filepath.Join(dir, ".readeros-write-test")
	if err := store.AtomicWrite(p, []byte("ok\n"), 0o644); err != nil {
		return err
	}
	return os.Remove(p)
}

func rootAccount(l Layout) error {
	read := func(name string) (string, error) {
		data, err := os.ReadFile(l.Root + "/etc/" + name)
		return string(data), err
	}
	passwd, err := read("passwd")
	if err != nil {
		return err
	}
	shell := ""
	for _, line := range strings.Split(passwd, "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 7 && f[0] == "root" {
			if f[2] != "0" {
				return fmt.Errorf("root has uid %s in /etc/passwd", f[2])
			}
			shell = f[6]
		}
	}
	if shell == "" {
		return fmt.Errorf("no root entry with a shell in /etc/passwd")
	}
	// A sandbox root holds configuration only; its programs are the host's.
	if _, err := os.Stat(shell); err != nil {
		return fmt.Errorf("root's shell %s does not exist", shell)
	}
	group, err := read("group")
	if err != nil {
		return err
	}
	if !strings.Contains("\n"+group, "\nroot:") {
		return fmt.Errorf("no root group in /etc/group")
	}
	if shadow, err := read("shadow"); err == nil && !strings.Contains("\n"+shadow, "\nroot:") {
		return fmt.Errorf("/etc/shadow exists but has no root entry")
	}
	return nil
}

func memAvailableKB() int {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	var free, avail int
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.Atoi(f[1])
		switch f[0] {
		case "MemAvailable:":
			avail = n
		case "MemFree:", "Cached:", "Buffers:":
			free += n
		}
	}
	if avail > 0 {
		return avail
	}
	return free
}

// Selftest checks an installation on the machine it runs on.
func Selftest(l Layout, opt SelftestOptions) []Check {
	c := &checker{}
	plat := platform(l)
	c.add("binary", "pass", "readeros %s for %s/%s, platform %s", Version, runtime.GOOS, runtime.GOARCH, plat)

	// release layout
	if target, err := os.Readlink(l.Current()); err != nil {
		c.add("release", "fail", "%s is not a symlink to a release: %v", l.Current(), err)
	} else if _, err := os.Stat(filepath.Join(l.Current(), "manifest.json")); err != nil {
		c.add("release", "fail", "active release %s has no manifest", target)
	} else {
		c.add("release", "pass", "current -> %s, previous: %s", target, orNone(l.PreviousVersion()))
	}
	for _, d := range []struct{ name, dir string }{{"data", l.Data}, {"cache", l.Cache}, {"logs", l.Logs}, {"run", l.Run}, {"books", l.Books}, {"exports", l.Exports}} {
		c.result("dir-"+d.name, writable(d.dir), "%s is writable", d.dir)
	}

	// font
	cv := gfx.New(240, 60)
	cv.Clear(gfx.White)
	cv.Text(4, 44, "书库 Abc", 34, gfx.Black)
	dark := 0
	for _, p := range cv.Gray.Pix {
		if p < 0x80 {
			dark++
		}
	}
	if dark > 200 {
		c.add("font", "pass", "embedded font renders Latin and CJK (%d dark pixels)", dark)
	} else {
		c.add("font", "fail", "text rendering produced %d dark pixels", dark)
	}

	// PDF engine
	helper := l.PDFHelper()
	if out, err := exec.Command(helper, "--version").Output(); err != nil {
		c.add("pdf-engine", "fail", "%s does not run: %v", helper, err)
	} else {
		sample := filepath.Join(l.Run, "selftest.pdf")
		_ = os.MkdirAll(l.Run, 0o755)
		_ = os.WriteFile(sample, minimalPDF("ReaderOS selftest"), 0o644)
		client := pdf.New(helper)
		pages, err := client.Open(sample)
		var detail string
		if err == nil && pages != 1 {
			err = fmt.Errorf("sample has %d pages", pages)
		}
		if err == nil {
			img, rerr := client.Render(1, 300)
			err = rerr
			if err == nil {
				n := 0
				for _, p := range img.Pix {
					if p < 0x80 {
						n++
					}
				}
				if n < 500 {
					err = fmt.Errorf("rendered page is blank (%d dark pixels)", n)
				}
				detail = fmt.Sprintf("%dx%d", img.Rect.Dx(), img.Rect.Dy())
			}
		}
		if err == nil {
			chars, terr := client.Text(1)
			err = terr
			if text := pdf.PlainText(chars); err == nil && !strings.Contains(text, "ReaderOS selftest") {
				err = fmt.Errorf("text extraction returned %q", text)
			}
		}
		client.Close()
		_ = os.Remove(sample)
		c.result("pdf-engine", err, "%s opens, renders (%s) and extracts text", strings.TrimSpace(string(out)), detail)
	}

	// SSH files and the root account
	db := l.Dropbear()
	if out, err := exec.Command(db, "dropbear", "-V").CombinedOutput(); err != nil {
		c.add("ssh-binary", "fail", "%s does not run: %v", db, err)
	} else {
		c.add("ssh-binary", "pass", "%s", strings.TrimSpace(string(out)))
	}
	hostKey := filepath.Join(SSHKeyDir(l), "dropbear_ed25519_host_key")
	if st, err := os.Stat(hostKey); err != nil {
		c.add("ssh-hostkey", "warn", "no host key yet (%s); it is created when the SSH service starts", hostKey)
	} else if st.Mode().Perm()&0o077 != 0 {
		c.add("ssh-hostkey", "fail", "%s has mode %o, must be 600", hostKey, st.Mode().Perm())
	} else {
		c.add("ssh-hostkey", "pass", "%s (generated on this device)", hostKey)
	}
	auth := filepath.Join(sshAuthDir(l), "authorized_keys")
	if st, err := os.Stat(auth); err != nil {
		c.add("ssh-authorized-keys", "fail", "%s is missing: public-key login is impossible", auth)
	} else if st.Mode().Perm()&0o022 != 0 {
		c.add("ssh-authorized-keys", "fail", "%s has mode %o, must not be writable by others", auth, st.Mode().Perm())
	} else if n := countAuthorizedKeys(l); n == 0 {
		c.add("ssh-authorized-keys", "fail", "%s contains no key", auth)
	} else {
		c.add("ssh-authorized-keys", "pass", "%d key(s), mode %o", n, st.Mode().Perm())
	}
	if data, err := os.ReadFile(auth); err == nil && strings.Contains(string(data), "PRIVATE KEY") {
		c.add("ssh-no-private-key", "fail", "authorized_keys contains a private key")
	}
	c.result("root-account", rootAccount(l), "root (uid 0) with a valid shell, group and shadow entry")

	if kb := memAvailableKB(); kb > 0 {
		status := "pass"
		if kb < 48*1024 {
			status = "warn"
		}
		c.add("memory", status, "%d MB available", kb/1024)
	}

	if !opt.Services {
		return c.list
	}

	// running services
	st := CollectStatus(l)
	for _, s := range st.Services {
		if s.OK {
			c.add("service-"+s.Name, "pass", "%s: %s (pid %d, %.1f MB)", s.Unit, s.Detail, s.State.ChildPid, float64(s.RSSKB)/1024)
		} else {
			c.add("service-"+s.Name, "fail", "%s: %s", s.Unit, s.Detail)
		}
	}
	if st.App != nil {
		a := st.App
		if a.Role == "app" && a.State.Mode == "readeros" {
			c.add("ui", "pass", "ReaderOS UI is up: view %s, %d books, %dx%d rotation %d", a.State.View, a.Books, a.State.Width, a.State.Height, a.State.Rotation)
		} else {
			c.add("ui", "fail", "the UI is in recovery mode")
		}
		d := a.Display
		c.add("display", "pass", "%s %dx%d %d bpp; refreshes so far: %d full, %d page, %d interface, %d fast", d.Backend, d.PhysW, d.PhysH, d.BitsPerPixel, d.UpdatesFull, d.UpdatesPartial, d.UpdatesUI, d.UpdatesFast)
		joined := strings.Join(a.Inputs, "; ")
		switch {
		case len(a.Inputs) == 0:
			c.add("input", "fail", "no input device is open")
		case plat != "sim" && !strings.Contains(joined, "touch=true"):
			c.add("input", "fail", "no touch screen among: %s", joined)
		case plat != "sim" && !strings.Contains(joined, "keys=true"):
			c.add("input", "warn", "touch found but no key device among: %s", joined)
		default:
			c.add("input", "pass", "%s", joined)
		}
		if a.Hardware {
			c.add("ui-hardware-link", "pass", "the UI reaches the hardware service")
		} else {
			c.add("ui-hardware-link", "fail", "the UI cannot reach the hardware service")
		}
		pdfs, _ := filepath.Glob(filepath.Join(l.Books, "*.pdf"))
		if len(pdfs) > 0 && a.Books == 0 {
			c.add("library", "fail", "%d PDF files in %s but the library is empty", len(pdfs), l.Books)
		} else {
			c.add("library", "pass", "%d PDF files in %s, %d books listed", len(pdfs), l.Books, a.Books)
		}
	}
	if st.Hardware != nil {
		h := st.Hardware
		client := &hal.Client{Path: l.HardwareSocket()}
		if h.FrontlightMax > 0 {
			c.result("brightness", client.SetFrontlight(h.Frontlight), "front light answers: level %d of %d (set to the same level)", h.Frontlight, h.FrontlightMax)
		} else {
			c.add("brightness", "warn", "no adjustable front light found")
		}
		if h.Battery.Present {
			c.add("battery", "pass", "%d%%, charging: %v", h.Battery.Percent, h.Battery.Charging)
		} else {
			c.add("battery", "warn", "no battery gauge found")
		}
		c.add("wifi", "pass", "radio state: %s %s %s", h.Wifi.State, h.Wifi.SSID, h.Wifi.IP)
		if opt.WifiScan {
			nets, err := client.WifiScan()
			c.result("wifi-scan", err, "%d networks in range", len(nets))
		}
		c.add("usb", "pass", "mode %s %s", h.USB.Mode, h.USB.Address)
		for _, e := range h.Errors {
			c.add("hardware-warning", "warn", "%s", e)
		}
	}
	if opt.UIWalk {
		if info, err := PingApp(l, 8*time.Second); err == nil && info.State.Locked {
			// Nothing can be driven through a lock screen, and nothing should.
			c.add("ui-walk", "warn", "skipped: the screen is locked (the passcode has to be entered on the device)")
		} else {
			c.result("ui-walk", uiWalk(l), "opened a PDF through the UI, turned a page with the key path and returned to the library")
		}
	}
	return c.list
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// uiWalk drives the running UI through the control socket: library -> first
// book -> reader -> next page -> back. It proves the whole chain (library,
// PDF engine, input dispatch, display refresh) on the device itself.
func uiWalk(l Layout) error {
	call := func(req CtlRequest) error {
		_, err := CtlCall(l.AppSocket(), req, 10*time.Second)
		return err
	}
	wait := func(what string, cond func(AppInfo) bool) (AppInfo, error) {
		deadline := time.Now().Add(25 * time.Second)
		var info AppInfo
		var err error
		for time.Now().Before(deadline) {
			info, err = PingApp(l, 8*time.Second)
			if err == nil && cond(info) {
				return info, nil
			}
			time.Sleep(250 * time.Millisecond)
		}
		if err == nil {
			err = fmt.Errorf("state is %s/%s page %d", info.State.Mode, info.State.View, info.State.Page)
		}
		return info, fmt.Errorf("%s: %v", what, err)
	}
	info, err := PingApp(l, 8*time.Second)
	if err != nil {
		return err
	}
	if info.Role != "app" || info.State.Mode != "readeros" {
		return fmt.Errorf("the UI is in recovery mode")
	}
	for i := 0; i < 4 && info.State.View != "library"; i++ { // go home first
		if err := call(CtlRequest{Cmd: "key", Key: "home"}); err != nil {
			return err
		}
		time.Sleep(600 * time.Millisecond)
		if info, err = PingApp(l, 8*time.Second); err != nil {
			return err
		}
	}
	if info.State.View != "library" {
		return fmt.Errorf("cannot reach the library (view %s)", info.State.View)
	}
	if info.Books == 0 {
		return fmt.Errorf("the library is empty: copy a PDF to %s first", l.Books)
	}
	touchable := func() (map[string][4]int, error) {
		rep, err := CtlCall(l.AppSocket(), CtlRequest{Cmd: "hits"}, 10*time.Second)
		if err != nil {
			return nil, err
		}
		var hits map[string][4]int
		_ = json.Unmarshal(rep.Data, &hits)
		return hits, nil
	}
	tap := func(id string) (map[string][4]int, error) {
		if err := call(CtlRequest{Cmd: "tap", ID: id}); err != nil {
			return nil, err
		}
		time.Sleep(800 * time.Millisecond)
		return touchable()
	}
	hits, err := touchable()
	if err != nil {
		return err
	}
	// The first book of the first shelf that has one, in the first folder
	// that has one: a shelf shows its folders, and a book may lie some
	// folders down. The shelves of PDF files only: a game record does not
	// open in the reader. (The shelf stays where the check found its book.)
	book := ""
	for _, shelf := range []string{"book", "score", "copybook"} {
		if _, ok := hits["category:"+shelf]; !ok {
			continue
		}
		if hits, err = tap("category:" + shelf); err != nil {
			return err
		}
		if _, inside := hits["folder:up"]; inside { // the chip of the shelf that is shown leads to its top
			if hits, err = tap("category:" + shelf); err != nil {
				return err
			}
		}
		for depth := 0; depth < 8; depth++ {
			for id := range hits {
				if strings.HasPrefix(id, "book:") && (book == "" || id < book) {
					book = id
				}
			}
			if _, folder := hits["folder:dir:0"]; book != "" || !folder {
				break
			}
			if hits, err = tap("folder:dir:0"); err != nil {
				return err
			}
		}
		if book != "" {
			break
		}
	}
	if book == "" {
		return fmt.Errorf("no book on the shelves of the library")
	}
	if err := call(CtlRequest{Cmd: "tap", ID: book}); err != nil {
		return err
	}
	if _, err := wait("book page", func(i AppInfo) bool { return i.State.View == "detail" }); err != nil {
		return err
	}
	time.Sleep(450 * time.Millisecond)
	// The book is opened where its reader left it, and left there again: a
	// check that runs with every installation must not cost a reading
	// position. So the page is turned forwards and, if that moved, back.
	if err := call(CtlRequest{Cmd: "tap", ID: "detail:read"}); err != nil {
		return err
	}
	first, err := wait("open the PDF", func(i AppInfo) bool { return i.State.View == "reader" && !i.State.Loading && i.State.Page >= 1 })
	if err != nil {
		return err
	}
	if err := call(CtlRequest{Cmd: "key", Key: "next"}); err != nil {
		return err
	}
	turned, err := wait("turn the page", func(i AppInfo) bool {
		return i.State.View == "reader" && !i.State.Loading && (i.State.Page != first.State.Page || i.State.Segment != first.State.Segment || i.State.Metrics.PageTurns > first.State.Metrics.PageTurns || i.State.Toast != "")
	})
	if err != nil {
		return err
	}
	if turned.State.Page != first.State.Page || turned.State.Segment != first.State.Segment { // not on the last page: go back
		_ = call(CtlRequest{Cmd: "key", Key: "prev"})
		if _, err := wait("turn the page back", func(i AppInfo) bool {
			return i.State.View == "reader" && !i.State.Loading && i.State.Page == first.State.Page && i.State.Segment == first.State.Segment
		}); err != nil {
			return err
		}
	}
	time.Sleep(300 * time.Millisecond)
	for i := 0; i < 3; i++ {
		_ = call(CtlRequest{Cmd: "key", Key: "home"})
		time.Sleep(500 * time.Millisecond)
	}
	_, err = wait("return to the library", func(i AppInfo) bool { return i.State.View == "library" })
	return err
}
