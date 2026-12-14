package svc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ManifestFile is one file of a release.
type ManifestFile struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	Mode   string `json:"mode"`
}

// Manifest describes a release (manifest.json) or the runtime bundle
// (runtime/manifest.json).
type Manifest struct {
	Name    string         `json:"name"`
	Kind    string         `json:"kind"`
	Version string         `json:"version"`
	Arch    string         `json:"arch"`
	Runtime string         `json:"runtime,omitempty"` // runtime version a release needs
	BuiltAt string         `json:"builtAt"`
	Files   []ManifestFile `json:"files"`
}

// FileSHA256 hashes a file.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func readManifest(path string) (Manifest, error) {
	var m Manifest
	data, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("%s: %v", path, err)
	}
	return m, nil
}

// VerifyRelease checks an unpacked release against its manifests: every file
// is present with the recorded size, SHA-256 and executable bit, nothing
// points outside the release, and the runtime matches the release. It
// returns the manifest and the list of problems.
func VerifyRelease(dir string) (Manifest, []string) {
	var problems []string
	m, err := readManifest(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return m, []string{err.Error()}
	}
	if m.Version == "" || len(m.Files) == 0 {
		problems = append(problems, "manifest.json has no version or no files")
	}
	check := func(label string, files []ManifestFile) {
		for _, f := range files {
			if strings.Contains(f.Path, "..") || filepath.IsAbs(f.Path) {
				problems = append(problems, label+": unsafe path "+f.Path)
				continue
			}
			p := filepath.Join(dir, f.Path)
			st, err := os.Lstat(p)
			if err != nil {
				problems = append(problems, label+": missing "+f.Path)
				continue
			}
			if st.Mode()&os.ModeSymlink != 0 {
				problems = append(problems, label+": "+f.Path+" is a symlink")
				continue
			}
			if st.Size() != f.Bytes {
				problems = append(problems, fmt.Sprintf("%s: %s has %d bytes, manifest says %d", label, f.Path, st.Size(), f.Bytes))
				continue
			}
			sum, err := FileSHA256(p)
			if err != nil || sum != f.SHA256 {
				problems = append(problems, label+": SHA-256 mismatch for "+f.Path)
			}
			if f.Mode == "0755" && st.Mode().Perm()&0o100 == 0 {
				problems = append(problems, label+": "+f.Path+" is not executable")
			}
		}
	}
	check("release", m.Files)
	rt, err := readManifest(filepath.Join(dir, "runtime", "manifest.json"))
	switch {
	case err != nil:
		problems = append(problems, "runtime bundle missing: "+err.Error())
	case m.Runtime != "" && rt.Version != m.Runtime:
		problems = append(problems, fmt.Sprintf("release needs runtime %s but runtime %s is installed", m.Runtime, rt.Version))
	default:
		if rt.Arch != m.Arch {
			problems = append(problems, fmt.Sprintf("runtime is built for %s, release for %s", rt.Arch, m.Arch))
		}
		check("runtime", rt.Files)
	}
	for _, need := range []string{"bin/readeros", "runtime/readeros-pdf", "runtime/dropbearmulti", "tools/readeros", "tools/readeros-lib.sh"} {
		if _, err := os.Stat(filepath.Join(dir, need)); err != nil {
			problems = append(problems, "required file missing: "+need)
		}
	}
	return m, problems
}

// HostArch names the architecture this binary runs on, in manifest terms.
func HostArch() string {
	switch runtime.GOARCH {
	case "arm":
		return "armv7"
	case "arm64":
		return "aarch64"
	case "amd64":
		return "x86_64"
	}
	return runtime.GOARCH
}

// SwitchLink points link at target atomically: a reader sees either the old
// or the new target, never a missing link (rename(2) over the old symlink).
func SwitchLink(target, link string) error {
	if target == "" || link == "" {
		return errors.New("switch-link needs a target and a link")
	}
	if st, err := os.Lstat(link); err == nil && st.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("%s exists and is not a symlink", link)
	}
	tmp := fmt.Sprintf("%s.new.%d", link, os.Getpid())
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if d, err := os.Open(filepath.Dir(link)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}
