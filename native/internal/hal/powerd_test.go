package hal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The front light of a Kindle is set through its power daemon, in the
// daemon's levels; a level set by hand switches the daemon's adaptation to
// the room off, and setting the level it has changes nothing.
func TestPowerdFrontlight(t *testing.T) {
	dir := t.TempDir()
	put := func(prop, v string) {
		if err := os.WriteFile(filepath.Join(dir, prop), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(prop string) string {
		b, _ := os.ReadFile(filepath.Join(dir, prop))
		return strings.TrimSpace(string(b))
	}
	put("flIntensity", "4")
	put("flAuto", "1")
	put("flMaxIntensity", "24")
	fl := NewPowerdFrontlight(Config{
		"FRONTLIGHT_POWERD_GET": "cat " + dir + "/%s",
		"FRONTLIGHT_POWERD_SET": "echo %[2]d > " + dir + "/%[1]s; echo %[1]s=%[2]d >> " + dir + "/calls",
	})
	if fl.Max() != 24 {
		t.Fatalf("max %d", fl.Max())
	}
	if n, err := fl.Get(); err != nil || n != 4 {
		t.Fatalf("get: %d %v", n, err)
	}
	if err := fl.Set(4); err != nil || read("flAuto") != "1" || read("calls") != "" {
		t.Fatalf("setting the level it has: err=%v auto=%s calls=%q", err, read("flAuto"), read("calls"))
	}
	if err := fl.Set(10); err != nil || read("flIntensity") != "10" || read("flAuto") != "0" {
		t.Fatalf("set 10: err=%v level=%s auto=%s", err, read("flIntensity"), read("flAuto"))
	}
	if got := read("calls"); got != "flAuto=0\nflIntensity=10" {
		t.Fatalf("calls: %q", got)
	}
	if err := fl.Set(99); err != nil || read("flIntensity") != "24" {
		t.Fatalf("above the highest level: err=%v level=%s", err, read("flIntensity"))
	}
	// the daemon is not there (the first seconds after a boot): an error, no guess
	gone := NewPowerdFrontlight(Config{"FRONTLIGHT_POWERD_GET": "false %s", "FRONTLIGHT_POWERD_SET": "false %s %d"})
	if _, err := gone.Get(); err == nil {
		t.Fatal("no error without the daemon")
	}
	if gone.Max() != 24 {
		t.Fatalf("max without the daemon: %d", gone.Max())
	}
	if err := gone.Set(3); err == nil {
		t.Fatal("set without the daemon reported no error")
	}
}
