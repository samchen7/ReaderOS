// Package svc is the service layer of ReaderOS on a device: file system
// layout, logging, process supervision, the control socket and the entry
// points of the individual services.
package svc

import (
	"os"
	"path/filepath"
	"strings"

	"readeros/internal/hal"
)

// Version is set at build time (-ldflags "-X readeros/internal/svc.Version=...").
var Version = "dev"

// Layout holds the directories ReaderOS uses. System files, the application,
// the user's books and the user's notes live in separate places so that an
// update or a rollback replaces only the application.
//
//	Base     /opt/readeros             releases/<version>, current -> releases/<v>, recovery/, tools/
//	Etc      /etc/readeros             readeros.conf, device.conf, layout.conf, ssh/
//	Data     /var/lib/readeros         reading positions, notes, bookmarks, handwriting, settings
//	Cache    <Data>/cache              covers, extracted text, PDF metadata (can be deleted)
//	Logs     /var/log/readeros
//	Run      /var/run/readeros         sockets, pid and state files (volatile)
//	Books    /mnt/user/Documents/Books     PDFs copied here are found automatically
//	Exports  /mnt/user/Documents/Exports   exported notes
//
// layout.conf (written by the installer after probing the device) may move
// any of them, for example Data to /var/local/readeros on a Kindle where
// /var/lib is volatile.
type Layout struct {
	Root    string // prefix for sandbox installs ("" on a device)
	Base    string
	Etc     string
	Data    string
	Cache   string
	Logs    string
	Run     string
	Books   string
	Exports string
	Dicts   string // StarDict dictionaries, next to the books
	Conf    hal.Config
}

// LoadLayout reads the configuration. READEROS_ROOT prefixes every default
// path (sandbox tests); READEROS_<KEY> overrides a single value verbatim.
func LoadLayout() Layout {
	root := strings.TrimRight(os.Getenv("READEROS_ROOT"), "/")
	etc := root + "/etc/readeros"
	if v := os.Getenv("READEROS_ETC_DIR"); v != "" {
		etc = v
	}
	conf := hal.LoadConfig(filepath.Join(etc, "layout.conf"), filepath.Join(etc, "device.conf"), filepath.Join(etc, "readeros.conf"))
	dir := func(key, def string) string {
		if v, ok := os.LookupEnv("READEROS_" + key); ok && v != "" {
			return v
		}
		if v := conf[key]; v != "" {
			return root + v
		}
		return root + def
	}
	l := Layout{Root: root, Etc: etc, Conf: conf}
	l.Base = dir("BASE_DIR", "/opt/readeros")
	l.Data = dir("DATA_DIR", "/var/lib/readeros")
	l.Logs = dir("LOG_DIR", "/var/log/readeros")
	l.Run = dir("RUN_DIR", "/var/run/readeros")
	l.Books = dir("BOOKS_DIR", "/mnt/user/Documents/Books")
	l.Exports = dir("EXPORTS_DIR", "/mnt/user/Documents/Exports")
	if v, ok := os.LookupEnv("READEROS_DICT_DIR"); ok && v != "" {
		l.Dicts = v
	} else if v := conf["DICT_DIR"]; v != "" {
		l.Dicts = root + v
	} else {
		l.Dicts = filepath.Join(filepath.Dir(l.Books), "Dictionaries")
	}
	if v, ok := os.LookupEnv("READEROS_CACHE_DIR"); ok && v != "" {
		l.Cache = v
	} else if v := conf["CACHE_DIR"]; v != "" {
		l.Cache = root + v
	} else {
		l.Cache = filepath.Join(l.Data, "cache")
	}
	return l
}

// Current is the active release directory (a symlink switched atomically).
func (l Layout) Current() string { return filepath.Join(l.Base, "current") }

// Binary is the ReaderOS executable of the active release.
func (l Layout) Binary() string { return filepath.Join(l.Current(), "bin", "readeros") }

// StableBinary is the known-good copy used by the supervisors and by the
// recovery screen. It is only replaced after an update passed its checks.
func (l Layout) StableBinary() string {
	p := filepath.Join(l.Base, "recovery", "readeros")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return l.Binary()
}

// Tool is a maintenance script of the installed tool set.
func (l Layout) Tool(name string) string { return filepath.Join(l.Base, "tools", name) }

// LockFile holds the passcode of the screen lock.
func (l Layout) LockFile() string { return filepath.Join(l.Data, "system", "lock.json") }

// PowerOffImage is the picture that is painted before the device powers off
// or reboots: POWEROFF_IMAGE, or the one of the active release.
func (l Layout) PowerOffImage() string {
	if v := l.Conf.Get("POWEROFF_IMAGE", ""); v != "" {
		return l.Root + v
	}
	return filepath.Join(l.Current(), "assets", "poweroff.png")
}

// PDFHelper is the renderer of the active release.
func (l Layout) PDFHelper() string {
	if v := os.Getenv("READEROS_PDF_HELPER"); v != "" {
		return v
	}
	return filepath.Join(l.Current(), "runtime", "readeros-pdf")
}

// Dropbear returns the SSH server binary: the stable copy first, so that a
// broken release can never take SSH down.
func (l Layout) Dropbear() string {
	for _, p := range []string{filepath.Join(l.Base, "recovery", "dropbearmulti"), filepath.Join(l.Current(), "runtime", "dropbearmulti")} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return filepath.Join(l.Base, "recovery", "dropbearmulti")
}

func (l Layout) HardwareSocket() string { return filepath.Join(l.Run, "hardware.sock") }
func (l Layout) AppSocket() string      { return filepath.Join(l.Run, "app.sock") }

// StateFile is where the supervisor of a service publishes its state.
func (l Layout) StateFile(service string) string {
	return filepath.Join(l.Run, service+".state.json")
}

// InstalledVersion is the version of the active release ("" when none).
func (l Layout) InstalledVersion() string {
	target, err := os.Readlink(l.Current())
	if err != nil {
		return ""
	}
	return filepath.Base(target)
}

// PreviousVersion is the release a rollback would return to ("" when none).
func (l Layout) PreviousVersion() string {
	target, err := os.Readlink(filepath.Join(l.Base, "previous"))
	if err != nil {
		return ""
	}
	if _, err := os.Stat(filepath.Join(l.Base, "previous", "bin", "readeros")); err != nil {
		return ""
	}
	return filepath.Base(target)
}
