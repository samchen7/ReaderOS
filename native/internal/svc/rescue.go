package svc

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"readeros/internal/hal"
)

// Rescue mode.
//
// Normally the device is reached over the USB cable only: Wi-Fi is off after
// a boot (WIFI_AT_BOOT=off) and the firewall lets SSH in on the USB network
// alone (SSH_FIREWALL_CMD). Rescue mode adds a second way in for the case
// that something is wrong: it turns Wi-Fi on and opens the SSH ports on the
// Wi-Fi interface (SSH_RESCUE_OPEN_CMD). SSH itself does not change: public
// keys only.
//
// It is switched on
//   - by hand on the recovery screen, or with "readeros rescue on",
//   - by itself when the reader UI cannot run and the recovery screen comes
//     up in its place, and when the boot gate has to give up on ReaderOS.
// It ends with "readeros rescue off" or with the next boot (the mark lives
// in the volatile run directory, as do the firewall rules).

func rescueFlag(l Layout) string { return filepath.Join(l.Run, "rescue") }

// RescueActive reports whether rescue mode is on.
func RescueActive(l Layout) bool {
	_, err := os.Stat(rescueFlag(l))
	return err == nil
}

// forEachPort runs a command template (%p = port) for every SSH port.
func forEachPort(l Layout, log *Log, key string) error {
	tmpl := l.Conf.Get(key, "")
	if tmpl == "" {
		return nil
	}
	var first error
	for _, p := range sshPorts(l) {
		out, err := exec.Command("/bin/sh", "-c", strings.ReplaceAll(tmpl, "%p", p)).CombinedOutput()
		if err != nil {
			if log != nil {
				log.Error("rescue", key+" failed", "port", p, "error", err.Error(), "output", strings.TrimSpace(string(out)))
			}
			if first == nil {
				first = fmt.Errorf("%s (port %s): %v", key, p, err)
			}
		}
	}
	return first
}

// setWifi switches the radio through the hardware service, or with the
// configured command when the service does not answer (the recovery screen
// must not depend on it).
func setWifi(l Layout, on bool) error {
	client := &hal.Client{Path: l.HardwareSocket()}
	err := client.WifiEnable(on)
	if err == nil {
		return nil
	}
	key := "WIFI_DISABLE_CMD"
	if on {
		key = "WIFI_ENABLE_CMD"
	}
	cmd := l.Conf.Get(key, "")
	if cmd == "" {
		return err
	}
	if out, cerr := exec.Command("/bin/sh", "-c", cmd).CombinedOutput(); cerr != nil {
		return fmt.Errorf("%s: %v (%s)", key, cerr, strings.TrimSpace(string(out)))
	}
	return nil
}

// SetRescue switches rescue mode on or off. Switching on does as much as it
// can and reports the first thing that failed.
func SetRescue(l Layout, log *Log, on bool, reason string) error {
	if !on {
		err := forEachPort(l, log, "SSH_RESCUE_CLOSE_CMD")
		_ = os.Remove(rescueFlag(l))
		if wifiAtBoot(l.Conf) == "off" {
			if werr := setWifi(l, false); werr != nil && err == nil {
				err = werr
			}
		}
		if log != nil {
			log.Info("rescue", "rescue mode off")
		}
		return err
	}
	_ = os.MkdirAll(l.Run, 0o755)
	mark := fmt.Sprintf("since %s: %s\n", time.Now().UTC().Format(time.RFC3339), reason)
	if err := os.WriteFile(rescueFlag(l), []byte(mark), 0o644); err != nil {
		return err
	}
	err := forEachPort(l, log, "SSH_RESCUE_OPEN_CMD")
	if werr := setWifi(l, true); werr != nil && err == nil {
		err = werr
	}
	if log != nil {
		log.Info("rescue", "rescue mode on: Wi-Fi enabled, SSH reachable over Wi-Fi", "reason", reason)
	}
	return err
}

// wifiAtBoot is what happens to the Wi-Fi radio when the hardware service
// starts: "off", "on" or "keep" (the default; WIFI_AUTOSTART=1 is the old
// spelling of "on").
func wifiAtBoot(conf hal.Config) string {
	switch v := conf.Get("WIFI_AT_BOOT", ""); v {
	case "off", "on", "keep":
		return v
	}
	if conf.Bool("WIFI_AUTOSTART", false) {
		return "on"
	}
	return "keep"
}
