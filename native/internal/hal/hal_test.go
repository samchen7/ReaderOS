package hal

import (
	"bytes"
	"fmt"
	"image"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// shortTemp returns a temporary directory with a short path (UNIX socket
// paths are limited to about 100 bytes).
func shortTemp(t testing.TB) string {
	base := os.Getenv("READEROS_TEST_TMP")
	if base == "" {
		base = "/tmp"
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(base, "ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestBlitRotationsAndFormats(t *testing.T) {
	for _, bpp := range []int{8, 16, 32} {
		for _, rot := range []int{0, 90, 180, 270} {
			d := NewSimDisplay(60, 80, bpp)
			if err := d.SetRotation(rot); err != nil {
				t.Fatal(err)
			}
			w, h := d.Size()
			img := image.NewGray(image.Rect(0, 0, w, h))
			for i := range img.Pix {
				img.Pix[i] = 0xFF
			}
			// A black mark near the logical top-left corner.
			mark := image.Rect(2, 4, 12, 8)
			for y := mark.Min.Y; y < mark.Max.Y; y++ {
				for x := mark.Min.X; x < mark.Max.X; x++ {
					img.Pix[y*img.Stride+x] = 0
				}
			}
			if err := d.Present(img, img.Rect, RefreshFull); err != nil {
				t.Fatalf("bpp %d rot %d: %v", bpp, rot, err)
			}
			scr := d.Screen()
			want := ToPhysical(mark, 60, 80, rot)
			for y := 0; y < 80; y++ {
				for x := 0; x < 60; x++ {
					black := scr.Pix[y*scr.Stride+x] < 0x80
					if black != image.Pt(x, y).In(want) {
						t.Fatalf("bpp %d rot %d: pixel (%d,%d) black=%v, mark at %v", bpp, rot, x, y, black, want)
					}
				}
			}
			// Touch mapping is the inverse of the display mapping.
			lx, ly := Transform(want.Min.X, want.Min.Y, 60, 80, rot)
			if !image.Pt(lx, ly).In(mark) {
				t.Fatalf("rot %d: physical %v maps to logical (%d,%d), outside %v", rot, want.Min, lx, ly, mark)
			}
		}
	}
}

// The fast waveform only knows black and white: gray pixels are written as
// one of the two, in every pixel format, and only inside the region.
func TestMonoBlitForFastUpdates(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 4, 2))
	copy(img.Pix, []byte{0x00, 0x40, 0x7F, 0x80, 0xB0, 0xFF, 0x60, 0x90})
	for _, bpp := range []int{8, 16, 32} {
		f := FBFormat{W: 4, H: 2, Stride: 4 * bpp / 8, BPP: bpp}
		mem := make([]byte, f.Stride*f.H)
		for i := range mem {
			mem[i] = 0x55
		}
		if _, err := BlitMonoToFB(mem, f, img, image.Rect(0, 0, 4, 1), 0); err != nil {
			t.Fatal(err)
		}
		want := []byte{0, 0, 0, 0xFF}
		for x, w := range want {
			if got := mem[x*bpp/8]; got != w {
				t.Fatalf("%d bpp: pixel %d is %#x, want %#x", bpp, x, got, w)
			}
		}
		for _, b := range mem[f.Stride:] {
			if b != 0x55 {
				t.Fatalf("%d bpp: the second row is outside the region and was touched", bpp)
			}
		}
		// the normal blit keeps the gray levels
		if _, err := BlitToFB(mem, f, img, image.Rect(0, 1, 4, 2), 0); err != nil {
			t.Fatal(err)
		}
		if bpp == 8 && (mem[f.Stride] != 0xB0 || mem[f.Stride+2] != 0x60) {
			t.Fatalf("gray levels lost: % x", mem[f.Stride:])
		}
	}
}

func TestPartialUpdateOnlyTouchesItsRegion(t *testing.T) {
	d := NewSimDisplay(100, 100, 8)
	img := image.NewGray(image.Rect(0, 0, 100, 100))
	if err := d.Present(img, image.Rect(10, 20, 30, 40), RefreshPartial); err != nil {
		t.Fatal(err)
	}
	scr := d.Screen()
	if scr.GrayAt(15, 25).Y != 0 || scr.GrayAt(5, 5).Y != 0xFF || scr.GrayAt(31, 25).Y != 0xFF {
		t.Fatal("partial update leaked outside its rectangle")
	}
	ups := d.Updates()
	if len(ups) != 1 || ups[0].Rect != image.Rect(10, 20, 30, 40) || ups[0].Mode != RefreshPartial {
		t.Fatalf("updates: %+v", ups)
	}
	if err := d.Present(image.NewGray(image.Rect(0, 0, 50, 50)), image.Rect(0, 0, 50, 50), RefreshFull); err == nil {
		t.Fatal("wrong image size accepted")
	}
}

func TestEPDCRequestEncoding(t *testing.T) {
	sizes := map[string]int{"kindle-zelda": 88, "kindle-rex": 80, "kindle-pw2": 72, "nxp": 72, "nxp-legacy": 64}
	for name, size := range sizes {
		v, ok := EPDCVariantByName(name)
		if !ok || v.Size != size {
			t.Fatalf("%s: size %d", name, v.Size)
		}
		want := uintptr(0x40000000 | size<<16 | 0x46<<8 | 0x2E)
		if v.Request() != want {
			t.Fatalf("%s: ioctl %#x, want %#x", name, v.Request(), want)
		}
		b := v.Encode(image.Rect(8, 16, 108, 216), RefreshFull, 7)
		u32 := func(o int) uint32 { return uint32(b[o]) | uint32(b[o+1])<<8 | uint32(b[o+2])<<16 | uint32(b[o+3])<<24 }
		if len(b) != size || u32(0) != 16 || u32(4) != 8 || u32(8) != 100 || u32(12) != 200 {
			t.Fatalf("%s: rect encoded wrong: % x", name, b[:16])
		}
		if u32(16) != uint32(v.WfFull) || u32(20) != 1 || u32(24) != 7 {
			t.Fatalf("%s: waveform/mode/marker wrong", name)
		}
		if u32(v.offTemp) != 0x1000 {
			t.Fatalf("%s: temperature not set to ambient", name)
		}
		p := v.Encode(image.Rect(0, 0, 10, 10), RefreshFast, 8)
		if got := uint32(p[16]) | uint32(p[17])<<8; got != uint32(v.WfFast) || p[20] != 0 {
			t.Fatalf("%s: fast update must be a partial update with the fast waveform", name)
		}
		// DU: A2 cannot take a gray pixel to white
		if v.WfFast != 1 {
			t.Fatalf("%s: the fast waveform must be DU (1), not %d", name, v.WfFast)
		}
		p = v.Encode(image.Rect(0, 0, 10, 10), RefreshUI, 9)
		if got := uint32(p[16]) | uint32(p[17])<<8; got != uint32(v.WfUI) || p[20] != 0 || v.WfUI == 0 {
			t.Fatalf("%s: interface update must be a partial update with the interface waveform", name)
		}
	}
	// On the Kindles the interface must not use the page-turn (REAGL) waveform.
	for _, name := range []string{"kindle-zelda", "kindle-rex", "kindle-pw2"} {
		if v := epdcVariants[name]; v.WfUI == v.WfPartial || v.WfUI != 3 {
			t.Fatalf("%s: interface waveform %d, page waveform %d", name, v.WfUI, v.WfPartial)
		}
	}
	if o := EPDCProbeOrder(true); o[0] != "kindle-zelda" {
		t.Fatalf("kindle probe order: %v", o)
	}
}

func feedAll(p *EvdevParser, raw [][3]int) []InputEvent {
	var buf bytes.Buffer
	for _, e := range raw {
		buf.Write(EncodeEvent(p.EventSize, uint16(e[0]), uint16(e[1]), int32(e[2])))
	}
	ch := make(chan InputEvent, 64)
	_ = p.Run(&buf, ch)
	close(ch)
	var out []InputEvent
	for ev := range ch {
		out = append(out, ev)
	}
	return out
}

func TestEvdevMultitouchProtocolB(t *testing.T) {
	for _, size := range []int{16, 24} {
		p := &EvdevParser{EventSize: size, Keys: DefaultKeyMap(), Calib: TouchCalib{MaxX: 4095, MaxY: 4095, PhysW: 1264, PhysH: 1680}}
		evs := feedAll(p, [][3]int{
			{evAbs, absMTSlot, 0}, {evAbs, absMTTrackingID, 41}, {evAbs, absMTPositionX, 2048}, {evAbs, absMTPositionY, 1024}, {evSyn, synReport, 0},
			{evAbs, absMTPositionX, 3000}, {evSyn, synReport, 0},
			{evAbs, absMTSlot, 1}, {evAbs, absMTTrackingID, 42}, {evAbs, absMTPositionX, 10}, {evAbs, absMTPositionY, 10}, {evSyn, synReport, 0}, // second finger: ignored
			{evAbs, absMTSlot, 0}, {evAbs, absMTTrackingID, -1}, {evSyn, synReport, 0},
			{evKey, 109, 1}, {evSyn, synReport, 0}, {evKey, 109, 2}, {evKey, 109, 0}, {evSyn, synReport, 0},
			{evKey, 104, 1}, {evKey, 104, 0},
		})
		kinds := ""
		for _, e := range evs {
			kinds += fmt.Sprint(int(e.Kind))
		}
		if kinds != "0123434" {
			t.Fatalf("size %d: event kinds %s: %+v", size, kinds, evs)
		}
		if evs[0].X != 2048*1263/4095 || evs[0].Y != 1024*1679/4095 {
			t.Fatalf("calibration: %+v", evs[0])
		}
		if evs[2].X != evs[1].X {
			t.Fatalf("touch up must report the last position: %+v", evs[2])
		}
		if evs[3].Key != KeyNext || evs[5].Key != KeyPrev {
			t.Fatalf("keys: %+v", evs[3:])
		}
	}
}

// The first finger is followed whatever slot the driver gives it, positions
// are kept per slot (the kernel only sends changes), and the raw events are
// counted for diagnosis.
func TestEvdevAnySlotAndTrace(t *testing.T) {
	tr := &EventTrace{}
	p := &EvdevParser{EventSize: 16, Keys: DefaultKeyMap(), Trace: tr, Calib: TouchCalib{MaxX: 1263, MaxY: 1679, PhysW: 1264, PhysH: 1680}}
	evs := feedAll(p, [][3]int{
		// a driver that numbers its first contact 1
		{evAbs, absMTSlot, 1}, {evAbs, absMTTrackingID, 7}, {evAbs, absMTPositionX, 300}, {evAbs, absMTPositionY, 400}, {evKey, btnTouch, 1}, {evSyn, synReport, 0},
		// a second finger in slot 0 moves: ignored
		{evAbs, absMTSlot, 0}, {evAbs, absMTTrackingID, 8}, {evAbs, absMTPositionX, 900}, {evAbs, absMTPositionY, 900}, {evSyn, synReport, 0},
		// the first finger lifts, the second one stays and moves: no phantom touch
		{evAbs, absMTSlot, 1}, {evAbs, absMTTrackingID, -1}, {evSyn, synReport, 0},
		{evAbs, absMTSlot, 0}, {evAbs, absMTPositionX, 901}, {evSyn, synReport, 0},
		{evAbs, absMTTrackingID, -1}, {evKey, btnTouch, 0}, {evSyn, synReport, 0},
		// a new touch in slot 1 at the same place: the kernel sends no position again
		{evAbs, absMTSlot, 1}, {evAbs, absMTTrackingID, 9}, {evSyn, synReport, 0},
		{evAbs, absMTTrackingID, -1}, {evSyn, synReport, 0},
	})
	kinds := ""
	for _, e := range evs {
		kinds += fmt.Sprint(int(e.Kind))
	}
	if kinds != "0202" {
		t.Fatalf("event kinds %s: %+v", kinds, evs)
	}
	for _, i := range []int{0, 1, 2, 3} {
		if evs[i].X != 300 || evs[i].Y != 400 {
			t.Fatalf("event %d must be at the first finger's place: %+v", i, evs[i])
		}
	}
	raw, emitted, last := tr.Snapshot()
	if raw != 25 || emitted != 4 || len(last) != 25 || last[0] != "3/47/1" || last[24] != "0/0/0" {
		t.Fatalf("trace: raw %d emitted %d last %v", raw, emitted, last)
	}
	for i := 0; i < 100; i++ {
		tr.add(evSyn, synReport, 0, 0)
	}
	if raw, _, last := tr.Snapshot(); raw != 125 || len(last) != 64 {
		t.Fatalf("trace ring: raw %d, kept %d", raw, len(last))
	}

	// protocol A: two contacts per frame, only the first one is used
	a := &EvdevParser{EventSize: 16, Calib: TouchCalib{MaxX: 999, MaxY: 999, PhysW: 1000, PhysH: 1000}}
	evs = feedAll(a, [][3]int{
		{evKey, btnTouch, 1},
		{evAbs, absMTPositionX, 100}, {evAbs, absMTPositionY, 200}, {evSyn, synMTReport, 0},
		{evAbs, absMTPositionX, 700}, {evAbs, absMTPositionY, 800}, {evSyn, synMTReport, 0}, {evSyn, synReport, 0},
		{evKey, btnTouch, 0}, {evSyn, synMTReport, 0}, {evSyn, synReport, 0},
	})
	if len(evs) != 2 || evs[0].Kind != TouchDown || evs[0].X != 100 || evs[0].Y != 200 || evs[1].Kind != TouchUp {
		t.Fatalf("protocol A: %+v", evs)
	}
}

func TestEvdevSingleTouchAndCalibration(t *testing.T) {
	p := &EvdevParser{EventSize: 16, Keys: DefaultKeyMap(), Calib: TouchCalib{MaxX: 999, MaxY: 1999, PhysW: 200, PhysH: 100, SwapXY: true, MirrorX: true}}
	evs := feedAll(p, [][3]int{{evAbs, absX, 0}, {evAbs, absY, 1999}, {evKey, btnTouch, 1}, {evSyn, synReport, 0}, {evKey, btnTouch, 0}, {evSyn, synReport, 0}})
	if len(evs) != 2 || evs[0].Kind != TouchDown || evs[1].Kind != TouchUp {
		t.Fatalf("%+v", evs)
	}
	// raw (0,1999) -> swapped (1999,0) -> scaled (199,0) -> mirrored X (0,0)
	if evs[0].X != 0 || evs[0].Y != 0 {
		t.Fatalf("swap/mirror: %+v", evs[0])
	}
	km := ParseKeyMap(Config{"KEYS_NEXT": "193, 194"})
	if km[193] != KeyNext || km[194] != KeyNext || km[109] == KeyNext || km[104] != KeyPrev {
		t.Fatalf("key map override: %v", km)
	}
}

func TestSysfsFrontlightBatteryPowerUSB(t *testing.T) {
	root := t.TempDir()
	bl := filepath.Join(root, "class/backlight/max77796-bl")
	ps := filepath.Join(root, "class/power_supply/max77796-battery")
	ac := filepath.Join(root, "class/power_supply/usb")
	for _, d := range []string{bl, ps, ac, filepath.Join(root, "power"), filepath.Join(root, "class/net/usb0")} {
		_ = os.MkdirAll(d, 0o755)
	}
	w := func(p, v string) { _ = os.WriteFile(p, []byte(v+"\n"), 0o644) }
	w(filepath.Join(bl, "max_brightness"), "2047")
	w(filepath.Join(bl, "brightness"), "0")
	w(filepath.Join(ps, "type"), "Battery")
	w(filepath.Join(ps, "capacity"), "67")
	w(filepath.Join(ps, "status"), "Charging")
	w(filepath.Join(ac, "type"), "USB")
	w(filepath.Join(ac, "online"), "1")
	w(filepath.Join(root, "power/state"), "")
	c := Config{"SYSFS_ROOT": root, "USB_ONLINE_PATH": filepath.Join(ac, "online"),
		"USB_NETWORK_CMD":       "echo net %IFACE% %ADDR% %MASK% >> " + filepath.Join(root, "usb.log"),
		"USB_STORAGE_CMD":       "echo storage >> " + filepath.Join(root, "usb.log"),
		"POWER_PRE_SUSPEND_CMD": "echo pre >> " + filepath.Join(root, "power.log"), "POWER_POST_RESUME_CMD": "echo post >> " + filepath.Join(root, "power.log")}

	sys, problems := NewRealSystem(c, filepath.Join(root, "state"))
	if len(problems) != 0 {
		t.Fatalf("problems: %v", problems)
	}
	if err := sys.Frontlight.Set(12); err != nil {
		t.Fatal(err)
	}
	raw, _ := readInt(filepath.Join(bl, "brightness"))
	if raw < 1000 || raw > 1050 {
		t.Fatalf("raw brightness %d for level 12/24 of 2047", raw)
	}
	if lv, _ := sys.Frontlight.Get(); lv != 12 {
		t.Fatalf("level read back as %d", lv)
	}
	_ = sys.Frontlight.Set(99)
	if lv, _ := sys.Frontlight.Get(); lv != 24 {
		t.Fatalf("level not clamped: %d", lv)
	}
	if b, err := sys.Battery.Status(); err != nil || b.Percent != 67 || !b.Charging || !b.Present {
		t.Fatalf("battery: %+v %v", b, err)
	}
	if err := sys.Power.Suspend(); err != nil {
		t.Fatal(err)
	}
	if s, _ := readTrim(filepath.Join(root, "power/state")); s != "mem" {
		t.Fatalf("suspend wrote %q", s)
	}
	if s, _ := readTrim(filepath.Join(root, "power.log")); s != "pre\npost" {
		t.Fatalf("suspend hooks: %q", s)
	}
	if err := sys.USB.SetMode(USBNetwork); err != nil {
		t.Fatal(err)
	}
	st, _ := sys.USB.Status()
	if st.Mode != USBNetwork || st.Address != "192.168.15.244" || !st.Connected {
		t.Fatalf("usb: %+v", st)
	}
	_ = sys.USB.SetMode(USBStorage)
	if s, _ := readTrim(filepath.Join(root, "usb.log")); s != "net usb0 192.168.15.244 255.255.255.0\nstorage" {
		t.Fatalf("usb commands: %q", s)
	}
	if err := sys.USB.SetMode("bogus"); err == nil {
		t.Fatal("bogus USB mode accepted")
	}
	snap := sys.Snapshot()
	if snap.Battery.Percent != 67 || snap.FrontlightMax != 24 || snap.Wifi.State != "disabled" {
		t.Fatalf("snapshot: %+v", snap)
	}
	// A device without a backlight still gets the other capabilities.
	_ = os.RemoveAll(filepath.Join(root, "class/backlight"))
	sys2, problems := NewRealSystem(c, filepath.Join(root, "state"))
	if sys2.Frontlight != nil || len(problems) != 1 || sys2.Battery == nil {
		t.Fatalf("missing backlight: %v", problems)
	}
}

// fakeSupplicant speaks enough of the wpa_supplicant control protocol.
type fakeSupplicant struct {
	conn     *net.UnixConn
	networks map[string]map[string]string // id -> fields
	selected string
	state    string
	saved    int
	next     int
	psk      map[string]string // ssid -> expected passphrase ("" = open)
}

func startFakeSupplicant(t *testing.T, dir string) *fakeSupplicant {
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(dir, "wlan0"), Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSupplicant{conn: conn, networks: map[string]map[string]string{}, state: "DISCONNECTED",
		psk: map[string]string{"ReaderLab-5G": "paperwhite", "Library Guest": "", "钢琴教室": "andante88"}}
	t.Cleanup(func() { conn.Close() })
	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, err := conn.ReadFromUnix(buf)
			if err != nil {
				return
			}
			_, _ = conn.WriteToUnix([]byte("<3>CTRL-EVENT-SCAN-STARTED "), addr) // unsolicited noise
			_, _ = conn.WriteToUnix([]byte(f.reply(string(buf[:n]))), addr)
		}
	}()
	return f
}

func (f *fakeSupplicant) ssidOf(id string) string {
	raw := f.networks[id]["ssid"]
	var b []byte
	fmt.Sscanf(raw, "%x", &b)
	return string(b)
}

func (f *fakeSupplicant) reply(cmd string) string {
	fields := strings.SplitN(cmd, " ", 4)
	switch fields[0] {
	case "STATUS":
		if f.state == "COMPLETED" {
			return "bssid=aa:bb\nssid=" + f.ssidOf(f.selected) + "\nwpa_state=COMPLETED\nip_address=10.0.0.7\n"
		}
		return "wpa_state=" + f.state + "\n"
	case "SIGNAL_POLL":
		return "RSSI=-60\nLINKSPEED=54\n"
	case "SCAN":
		return "OK\n"
	case "SCAN_RESULTS":
		return "bssid / frequency / signal level / flags / ssid\n" +
			"aa:bb:cc:00:00:01\t5180\t-57\t[WPA2-PSK-CCMP][ESS]\tReaderLab-5G\n" +
			"aa:bb:cc:00:00:02\t2412\t-80\t[WPA2-PSK-CCMP][ESS]\tReaderLab-5G\n" +
			"aa:bb:cc:00:00:03\t2437\t-71\t[ESS]\tLibrary Guest\n" +
			"aa:bb:cc:00:00:04\t2462\t-78\t[WPA2-PSK-CCMP][ESS]\t\\xe9\\x92\\xa2\\xe7\\x90\\xb4\\xe6\\x95\\x99\\xe5\\xae\\xa4\n" +
			"aa:bb:cc:00:00:05\t2462\t-90\t[ESS]\t\n"
	case "LIST_NETWORKS":
		out := "network id / ssid / bssid / flags\n"
		for id := range f.networks {
			out += id + "\t" + f.ssidOf(id) + "\tany\t\n"
		}
		return out
	case "ADD_NETWORK":
		id := fmt.Sprint(f.next)
		f.next++
		f.networks[id] = map[string]string{}
		return id + "\n"
	case "SET_NETWORK":
		if len(fields) < 4 || f.networks[fields[1]] == nil {
			return "FAIL\n"
		}
		f.networks[fields[1]][fields[2]] = fields[3]
		return "OK\n"
	case "SELECT_NETWORK":
		n := f.networks[fields[1]]
		if n == nil {
			return "FAIL\n"
		}
		f.selected = fields[1]
		want, exists := f.psk[f.ssidOf(fields[1])]
		got := strings.Trim(n["psk"], `"`)
		if exists && ((want == "" && n["key_mgmt"] == "NONE") || (want != "" && got == want)) {
			f.state = "COMPLETED"
		} else {
			f.state = "SCANNING"
		}
		return "OK\n"
	case "REMOVE_NETWORK":
		delete(f.networks, fields[1])
		return "OK\n"
	case "SAVE_CONFIG":
		f.saved++
		return "OK\n"
	case "DISCONNECT":
		f.state = "DISCONNECTED"
		return "OK\n"
	}
	return "UNKNOWN COMMAND\n"
}

func TestWpaSupplicantWifi(t *testing.T) {
	dir := shortTemp(t)
	w := NewWpaWifi(Config{"WPA_CTRL_DIR": dir, "WPA_LOCAL_DIR": dir, "WIFI_SCAN_WAIT_MS": "10", "WIFI_CONNECT_TIMEOUT": "2",
		"WIFI_DHCP_CMD": "echo dhcp %IFACE% > " + filepath.Join(dir, "dhcp.log")})
	if st, err := w.Status(); err != nil || st.State != "disabled" {
		t.Fatalf("without supplicant: %+v %v", st, err)
	}
	f := startFakeSupplicant(t, dir)
	st, err := w.Status()
	if err != nil || st.State != "disconnected" || !st.Enabled {
		t.Fatalf("status: %+v %v", st, err)
	}
	nets, err := w.Scan()
	if err != nil || len(nets) != 3 {
		t.Fatalf("scan: %+v %v", nets, err)
	}
	if nets[0].SSID != "ReaderLab-5G" || nets[0].Signal != 86 || !nets[0].Secured {
		t.Fatalf("strongest AP: %+v", nets[0])
	}
	if nets[1].SSID != "Library Guest" || nets[1].Secured || nets[2].SSID != "钢琴教室" {
		t.Fatalf("scan list: %+v", nets)
	}
	if err := w.Connect("ReaderLab-5G", "wrong-password"); err != ErrWifiAuth {
		t.Fatalf("wrong password: %v", err)
	}
	if len(f.networks) != 0 {
		t.Fatal("failed network profile was not removed")
	}
	if err := w.Connect("ReaderLab-5G", "paperwhite"); err != nil {
		t.Fatal(err)
	}
	st, _ = w.Status()
	if st.State != "connected" || st.SSID != "ReaderLab-5G" || st.IP != "10.0.0.7" || st.Signal != 80 {
		t.Fatalf("connected status: %+v", st)
	}
	if f.saved != 1 {
		t.Fatal("configuration was not saved")
	}
	if s, _ := readTrim(filepath.Join(dir, "dhcp.log")); s != "dhcp wlan0" {
		t.Fatalf("dhcp hook: %q", s)
	}
	if err := w.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if st, _ := w.Status(); st.State != "disconnected" {
		t.Fatalf("after disconnect: %+v", st)
	}
	if err := w.Connect("Library Guest", ""); err != nil {
		t.Fatalf("open network: %v", err)
	}
	if err := w.Connect("钢琴教室", "andante88"); err != nil {
		t.Fatalf("UTF-8 SSID: %v", err)
	}
	if nets, _ := w.Scan(); !nets[0].Known {
		t.Fatalf("known flag missing: %+v", nets)
	}
	if err := w.Connect("ReaderLab-5G", "short"); err != ErrWifiAuth {
		t.Fatalf("short passphrase: %v", err)
	}
}

func TestSimSystemOverRPC(t *testing.T) {
	dir := shortTemp(t)
	nets := filepath.Join(dir, "nets.json")
	_ = os.WriteFile(nets, []byte(`[{"ssid":"A","signal":80,"secured":true,"password":"12345678"},{"ssid":"B","signal":40,"secured":false}]`), 0o644)
	sys, sim := NewSimSystem(Config{"SIM_WIFI_NETWORKS": nets}, dir)
	srv := &Server{Sys: sys, Sim: sim}
	sock := filepath.Join(dir, "hw.sock")
	if err := srv.Listen(sock); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()
	if err := (&Server{Sys: sys}).Listen(sock); err == nil {
		t.Fatal("second server on the same socket must be refused")
	}
	c := &Client{Path: sock}
	if err := c.Ping(); err != nil {
		t.Fatal(err)
	}
	if err := c.SetFrontlight(17); err != nil {
		t.Fatal(err)
	}
	snap, err := c.Snapshot()
	if err != nil || snap.Frontlight != 17 || snap.Battery.Percent != 82 || snap.Wifi.State != "disconnected" || snap.USB.Address == "" {
		t.Fatalf("snapshot: %+v %v", snap, err)
	}
	list, err := c.WifiScan()
	if err != nil || len(list) != 2 || list[0].SSID != "A" {
		t.Fatalf("scan: %+v %v", list, err)
	}
	if err := c.WifiConnect("A", "bad"); err != ErrWifiAuth {
		t.Fatalf("auth error must survive the RPC boundary: %v", err)
	}
	if err := c.WifiConnect("A", "12345678"); err != nil {
		t.Fatal(err)
	}
	if snap, _ := c.Snapshot(); snap.Wifi.SSID != "A" || snap.Wifi.State != "connected" {
		t.Fatalf("wifi: %+v", snap.Wifi)
	}
	if err := c.USBSetMode(USBStorage); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Suspend() }()
	select {
	case <-done:
		t.Fatal("suspend returned before wake")
	case <-time.After(150 * time.Millisecond):
	}
	// a second request while the device is on its way down is refused, not queued
	if err := c.Suspend(); err == nil || !strings.Contains(err.Error(), "already under way") {
		t.Fatalf("second suspend: %v", err)
	}
	if err := c.SimWake(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("suspend did not return after wake")
	}
	if st := sim.State(); st.Suspends != 1 || st.USBMode != USBStorage || st.Frontlight != 17 {
		t.Fatalf("sim state: %+v", st)
	}
	// Fault injection and an unreachable service.
	sim.Edit(func(s *SimState) { s.Fail = map[string]string{"frontlight.set": "i2c timeout"} })
	if err := c.SetFrontlight(3); err == nil || !strings.Contains(err.Error(), "i2c timeout") {
		t.Fatalf("injected fault: %v", err)
	}
	srv.Close()
	if err := c.Ping(); err != ErrUnavailable {
		t.Fatalf("closed service: %v", err)
	}
}

// In network mode the link state of the gadget interface tells whether a
// computer is attached (the idle sleep depends on it).
func TestCommandUSBReportsAttachedHost(t *testing.T) {
	root := t.TempDir()
	state := t.TempDir()
	usb := NewCommandUSB(Config{"SYSFS_ROOT": root, "USB_NETWORK_CMD": "true", "USB_STORAGE_CMD": "true"}, state)
	if err := usb.SetMode(USBNetwork); err != nil {
		t.Fatal(err)
	}
	st, _ := usb.Status()
	if st.Mode != USBNetwork || st.Address != "" || st.Connected {
		t.Fatalf("no interface yet: %+v", st)
	}
	dir := filepath.Join(root, "class/net/usb0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "carrier"), []byte("0\n"), 0o644)
	st, _ = usb.Status()
	if st.Address != "192.168.15.244" || st.Connected {
		t.Fatalf("interface up, cable not attached: %+v", st)
	}
	_ = os.WriteFile(filepath.Join(dir, "carrier"), []byte("1\n"), 0o644)
	st, _ = usb.Status()
	if !st.Connected {
		t.Fatalf("a computer is attached: %+v", st)
	}
	if err := usb.SetMode(USBStorage); err != nil {
		t.Fatal(err)
	}
	st, _ = usb.Status()
	if st.Connected || st.Address != "" {
		t.Fatalf("storage mode must not report a network host: %+v", st)
	}
}
