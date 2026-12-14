// Package store is a tiny JSON document store. Every write is atomic and
// durable (temporary file, fsync, rename, fsync of the directory), so a power
// cut leaves either the old or the new version of a file, never a torn one.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Store is rooted at one directory; all paths are relative to it.
type Store struct{ Root string }

// New creates the root directory if needed.
func New(root string) (*Store, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	return &Store{Root: root}, nil
}

// Path resolves a relative path and refuses to leave the root.
func (s *Store) Path(rel string) (string, error) {
	p := filepath.Join(s.Root, rel)
	if p != s.Root && !strings.HasPrefix(p, s.Root+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes store root: %s", rel)
	}
	return p, nil
}

// ReadJSON loads a document. A missing file yields found=false. A corrupt
// file is moved aside (kept for diagnosis) and also reported as not found, so
// the caller falls back to its defaults instead of failing.
func (s *Store) ReadJSON(rel string, v any) (found bool, err error) {
	p, err := s.Path(rel)
	if err != nil {
		return false, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		_ = os.Rename(p, fmt.Sprintf("%s.corrupt-%d", p, time.Now().UnixMilli()))
		return false, nil
	}
	return true, nil
}

// WriteJSON stores a document atomically.
func (s *Store) WriteJSON(rel string, v any) error {
	data, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return s.WriteFile(rel, append(data, '\n'))
}

// WriteFile stores bytes atomically and durably.
func (s *Store) WriteFile(rel string, data []byte) error {
	p, err := s.Path(rel)
	if err != nil {
		return err
	}
	return AtomicWrite(p, data, 0o644)
}

// AtomicWrite writes a file through a temporary sibling and rename.
func AtomicWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.%d.tmp", path, os.Getpid(), time.Now().UnixNano())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync() // make the rename itself durable
		_ = d.Close()
	}
	return nil
}

// ReadFile returns nil, nil for a missing file.
func (s *Store) ReadFile(rel string) ([]byte, error) {
	p, err := s.Path(rel)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// Exists reports whether a file is present.
func (s *Store) Exists(rel string) bool {
	p, err := s.Path(rel)
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

// Remove deletes one file inside the store. Missing files are fine.
func (s *Store) Remove(rel string) {
	if p, err := s.Path(rel); err == nil && p != s.Root {
		_ = os.Remove(p)
	}
}

// CleanTemp removes temporary files left behind by an interrupted write.
// Returns how many were removed.
func (s *Store) CleanTemp() int {
	n := 0
	_ = filepath.WalkDir(s.Root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".tmp") {
			if os.Remove(p) == nil {
				n++
			}
		}
		return nil
	})
	return n
}
