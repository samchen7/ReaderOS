// Command mkrelease writes the manifest of a release tree (build tool, runs
// on the build machine).
//
//	mkrelease -dir DIR -kind device|runtime -version V -arch A [-runtime RV] [-prefix runtime/] [-out FILE]
//
// Every regular file below DIR is recorded with its size, SHA-256 and mode.
// For the runtime bundle the paths are recorded as they will be inside an
// installed release (prefix "runtime/").
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"readeros/internal/svc"
)

func main() {
	dir := flag.String("dir", "", "release tree")
	kind := flag.String("kind", "device", "device | runtime")
	version := flag.String("version", "", "version of this bundle")
	arch := flag.String("arch", "", "armv7 | aarch64 | x86_64")
	runtime := flag.String("runtime", "", "runtime version a device release needs")
	prefix := flag.String("prefix", "", "path prefix recorded for every file")
	out := flag.String("out", "", "manifest file (default DIR/manifest.json)")
	builtAt := flag.String("built-at", "", "build time (default: now, UTC)")
	flag.Parse()
	if *dir == "" || *version == "" || *arch == "" {
		flag.Usage()
		os.Exit(64)
	}
	if *out == "" {
		*out = filepath.Join(*dir, "manifest.json")
	}
	if *builtAt == "" {
		*builtAt = time.Now().UTC().Format(time.RFC3339)
	}
	m := svc.Manifest{Name: "readeros", Kind: *kind, Version: *version, Arch: *arch, Runtime: *runtime, BuiltAt: *builtAt}
	outAbs, _ := filepath.Abs(*out)
	err := filepath.WalkDir(*dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if abs, _ := filepath.Abs(p); abs == outAbs {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file: releases must not contain links or devices", p)
		}
		rel, _ := filepath.Rel(*dir, p)
		rel = filepath.ToSlash(rel)
		if *kind == "device" && strings.HasPrefix(rel, "runtime/") {
			return nil // described by the runtime manifest
		}
		sum, err := svc.FileSHA256(p)
		if err != nil {
			return err
		}
		mode := "0644"
		if info.Mode().Perm()&0o100 != 0 {
			mode = "0755"
		}
		m.Files = append(m.Files, svc.ManifestFile{Path: *prefix + rel, Bytes: info.Size(), SHA256: sum, Mode: mode})
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkrelease:", err)
		os.Exit(1)
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path })
	data, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(*out, append(data, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "mkrelease:", err)
		os.Exit(1)
	}
	fmt.Printf("%s: %s %s (%s), %d files\n", *out, *kind, *version, *arch, len(m.Files))
}
