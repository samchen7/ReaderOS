package hal

import (
	"os"
	"path/filepath"
)

// IsKindle reports whether the system looks like a Kindle (lab126 tools).
func IsKindle(c Config) bool {
	if v := c.Get("PLATFORM", ""); v != "" {
		return v == "kindle"
	}
	for _, p := range []string{"/usr/bin/lipc-get-prop", "/etc/prettyversion.txt"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// NewRealSystem builds the real hardware-service capabilities. A capability
// whose device node is missing is left nil and reported; the others keep
// working.
func NewRealSystem(c Config, stateDir string) (*System, []string) {
	var problems []string
	sys := &System{Kind: "real"}
	// FRONTLIGHT_BACKEND: "powerd" (a Kindle: ask its power daemon, see
	// PowerdFrontlight), "sysfs" (write the driver's value), or "auto".
	backend := c.Get("FRONTLIGHT_BACKEND", "auto")
	if backend == "auto" {
		backend = "sysfs"
		if IsKindle(c) {
			backend = "powerd"
		}
	}
	if backend == "powerd" {
		sys.Frontlight = NewPowerdFrontlight(c)
	} else if fl, err := NewSysfsFrontlight(c); err == nil {
		sys.Frontlight = fl
	} else {
		problems = append(problems, err.Error())
	}
	if b, err := NewSysfsBattery(c); err == nil {
		sys.Battery = b
	} else {
		problems = append(problems, err.Error())
	}
	sys.Power = NewLinuxPower(c)
	sys.Wifi = NewWpaWifi(c)
	sys.USB = NewCommandUSB(c, stateDir)
	return sys, problems
}

// NewSimSystem builds the simulated capabilities.
func NewSimSystem(c Config, stateDir string) (*System, *Sim) {
	sim := NewSim(filepath.Join(stateDir, "sim-hardware.json"), c.Get("SIM_WIFI_NETWORKS", ""))
	return sim.System(), sim
}
