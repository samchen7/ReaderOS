package hal

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// WpaWifi manages Wi-Fi through the wpa_supplicant control interface (the
// same UNIX datagram protocol wpa_cli uses). No shell tools are needed for
// scanning or connecting; DHCP and radio power are configurable commands
// because they differ per device.
type WpaWifi struct {
	CtrlDir        string // /var/run/wpa_supplicant
	Iface          string // wlan0
	LocalDir       string // where the client socket is bound
	EnableCmd      string
	DisableCmd     string
	DHCPCmd        string
	ConnectTimeout time.Duration
	ScanWait       time.Duration

	mu  sync.Mutex
	seq int
}

// NewWpaWifi reads the Wi-Fi settings.
//
//	WIFI_IFACE        wlan0
//	WPA_CTRL_DIR      /var/run/wpa_supplicant
//	WIFI_ENABLE_CMD   bring the radio / wpa_supplicant up
//	WIFI_DISABLE_CMD  switch the radio off
//	WIFI_DHCP_CMD     obtain an address after association (%IFACE% is replaced)
func NewWpaWifi(c Config) *WpaWifi {
	return &WpaWifi{
		CtrlDir: c.Get("WPA_CTRL_DIR", "/var/run/wpa_supplicant"), Iface: c.Get("WIFI_IFACE", "wlan0"),
		LocalDir:  c.Get("WPA_LOCAL_DIR", os.TempDir()),
		EnableCmd: c.Get("WIFI_ENABLE_CMD", ""), DisableCmd: c.Get("WIFI_DISABLE_CMD", ""), DHCPCmd: c.Get("WIFI_DHCP_CMD", ""),
		ConnectTimeout: time.Duration(c.Int("WIFI_CONNECT_TIMEOUT", 25)) * time.Second,
		ScanWait:       time.Duration(c.Int("WIFI_SCAN_WAIT_MS", 4000)) * time.Millisecond,
	}
}

var errNoSupplicant = errors.New("wpa_supplicant is not running")

// request sends one control command and returns the reply.
func (w *WpaWifi) request(cmd string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	remote := filepath.Join(w.CtrlDir, w.Iface)
	if _, err := os.Stat(remote); err != nil {
		return "", errNoSupplicant
	}
	w.seq++
	local := filepath.Join(w.LocalDir, fmt.Sprintf("readeros-wpa-%d-%d", os.Getpid(), w.seq))
	_ = os.Remove(local)
	conn, err := net.DialUnix("unixgram", &net.UnixAddr{Name: local, Net: "unixgram"}, &net.UnixAddr{Name: remote, Net: "unixgram"})
	if err != nil {
		return "", errNoSupplicant
	}
	defer os.Remove(local)
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte(cmd)); err != nil {
		return "", err
	}
	buf := make([]byte, 16384)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return "", err
		}
		if n > 0 && buf[0] == '<' { // unsolicited event, not our reply
			continue
		}
		return strings.TrimSpace(string(buf[:n])), nil
	}
}

func (w *WpaWifi) expectOK(cmd string) error {
	r, err := w.request(cmd)
	if err != nil {
		return err
	}
	if r != "OK" {
		return fmt.Errorf("wpa_supplicant refused %q: %s", strings.Fields(cmd)[0], r)
	}
	return nil
}

func parseKV(s string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			m[k] = v
		}
	}
	return m
}

func rssiToPercent(rssi int) int { return min(100, max(0, 2*(rssi+100))) }

func (w *WpaWifi) Status() (WifiStatus, error) {
	r, err := w.request("STATUS")
	if errors.Is(err, errNoSupplicant) {
		return WifiStatus{State: "disabled"}, nil
	}
	if err != nil {
		return WifiStatus{State: "disabled"}, err
	}
	kv := parseKV(r)
	st := WifiStatus{Enabled: true, SSID: kv["ssid"], IP: kv["ip_address"]}
	switch kv["wpa_state"] {
	case "COMPLETED":
		st.State = "connected"
		if sp, err := w.request("SIGNAL_POLL"); err == nil {
			if rssi, err := strconv.Atoi(parseKV(sp)["RSSI"]); err == nil {
				st.Signal = rssiToPercent(rssi)
			}
		}
	case "ASSOCIATING", "ASSOCIATED", "AUTHENTICATING", "4WAY_HANDSHAKE", "GROUP_HANDSHAKE":
		st.State = "connecting"
		st.SSID = kv["ssid"]
	default:
		st.State, st.SSID, st.IP = "disconnected", "", ""
	}
	return st, nil
}

func (w *WpaWifi) SetEnabled(on bool) error {
	cmd := w.DisableCmd
	if on {
		cmd = w.EnableCmd
	}
	if cmd == "" {
		return errors.New("Wi-Fi power control is not configured for this device")
	}
	_, err := run(strings.ReplaceAll(cmd, "%IFACE%", w.Iface), 30*time.Second)
	return err
}

// decodeSSID undoes wpa_supplicant's printf-style escaping (\xNN, \\, \").
func decodeSSID(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var out []byte
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case 'x':
				if i+3 < len(s) {
					if b, err := hex.DecodeString(s[i+2 : i+4]); err == nil {
						out = append(out, b[0])
						i += 3
						continue
					}
				}
			case '\\', '"':
				out = append(out, s[i+1])
				i++
				continue
			}
		}
		out = append(out, s[i])
	}
	return string(out)
}

func (w *WpaWifi) known() map[string]string {
	ids := map[string]string{}
	r, err := w.request("LIST_NETWORKS")
	if err != nil {
		return ids
	}
	for i, line := range strings.Split(r, "\n") {
		f := strings.Split(line, "\t")
		if i == 0 || len(f) < 2 {
			continue
		}
		ids[decodeSSID(f[1])] = f[0]
	}
	return ids
}

func (w *WpaWifi) Scan() ([]Network, error) {
	if r, err := w.request("SCAN"); err != nil {
		return nil, err
	} else if r != "OK" && !strings.Contains(r, "BUSY") {
		return nil, fmt.Errorf("scan refused: %s", r)
	}
	time.Sleep(w.ScanWait)
	r, err := w.request("SCAN_RESULTS")
	if err != nil {
		return nil, err
	}
	known := w.known()
	best := map[string]Network{}
	for i, line := range strings.Split(r, "\n") {
		f := strings.Split(line, "\t")
		if i == 0 || len(f) < 5 || f[4] == "" {
			continue
		}
		ssid := decodeSSID(f[4])
		rssi, _ := strconv.Atoi(f[2])
		n := Network{SSID: ssid, Signal: rssiToPercent(rssi), Secured: strings.Contains(f[3], "WPA") || strings.Contains(f[3], "WEP") || strings.Contains(f[3], "SAE")}
		_, n.Known = known[ssid]
		if old, ok := best[ssid]; !ok || n.Signal > old.Signal {
			best[ssid] = n
		}
	}
	out := make([]Network, 0, len(best))
	for _, n := range best {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Signal != out[j].Signal {
			return out[i].Signal > out[j].Signal
		}
		return out[i].SSID < out[j].SSID
	})
	return out, nil
}

// ErrWifiAuth is returned when the network rejected the connection.
var ErrWifiAuth = errors.New("could not join the network (wrong password or out of range)")

func (w *WpaWifi) Connect(ssid, passphrase string) error {
	if ssid == "" {
		return errors.New("empty SSID")
	}
	if strings.ContainsAny(passphrase, "\r\n") {
		return errors.New("invalid passphrase")
	}
	if passphrase != "" && (len(passphrase) < 8 || len(passphrase) > 63) {
		return ErrWifiAuth
	}
	id, existed := w.known()[ssid]
	if !existed {
		r, err := w.request("ADD_NETWORK")
		if err != nil {
			return err
		}
		if _, err := strconv.Atoi(r); err != nil {
			return fmt.Errorf("ADD_NETWORK failed: %s", r)
		}
		id = r
		if err := w.expectOK(fmt.Sprintf("SET_NETWORK %s ssid %s", id, hex.EncodeToString([]byte(ssid)))); err != nil {
			return err
		}
	}
	if passphrase != "" {
		if err := w.expectOK(fmt.Sprintf(`SET_NETWORK %s psk "%s"`, id, passphrase)); err != nil {
			return err
		}
	} else if !existed {
		if err := w.expectOK(fmt.Sprintf("SET_NETWORK %s key_mgmt NONE", id)); err != nil {
			return err
		}
	}
	if err := w.expectOK("SELECT_NETWORK " + id); err != nil {
		return err
	}
	deadline := time.Now().Add(w.ConnectTimeout)
	for time.Now().Before(deadline) {
		time.Sleep(400 * time.Millisecond)
		st, err := w.Status()
		if err == nil && st.State == "connected" && st.SSID == ssid {
			_, _ = w.request("SAVE_CONFIG")
			if w.DHCPCmd != "" {
				if _, err := run(strings.ReplaceAll(w.DHCPCmd, "%IFACE%", w.Iface), 40*time.Second); err != nil {
					return fmt.Errorf("joined %s but DHCP failed: %w", ssid, err)
				}
			}
			return nil
		}
	}
	if !existed {
		_, _ = w.request("REMOVE_NETWORK " + id)
	}
	_, _ = w.request("DISCONNECT")
	return ErrWifiAuth
}

func (w *WpaWifi) Disconnect() error { return w.expectOK("DISCONNECT") }
