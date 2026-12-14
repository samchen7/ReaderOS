// Package lock keeps the screen lock: a numeric passcode that is asked for
// when the device starts and when it wakes up.
//
// It keeps other people from reading on the device. It does not encrypt
// anything: the books and the notes on the storage stay readable for
// whoever gets at the storage.
package lock

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	MinDigits = 4
	MaxDigits = 8
	rounds    = 20000

	// freeTries wrong passcodes cost nothing; every further one doubles the
	// wait, from firstWait up to maxWait.
	freeTries = 5
	firstWait = 30 * time.Second
	maxWait   = 15 * time.Minute
)

// Config is the stored passcode: a salted, iterated hash and its length (the
// lock screen checks the entry as soon as it is complete).
type Config struct {
	Salt   string `json:"salt"`
	Hash   string `json:"hash"`
	Digits int    `json:"digits"`
	Rounds int    `json:"rounds"`
}

// Attempts counts wrong passcodes since the last right one.
type Attempts struct {
	Fails int       `json:"fails"`
	Until time.Time `json:"until"` // no entry is accepted before this time
}

// Valid reports whether pin can be used as a passcode.
func Valid(pin string) error {
	if len(pin) < MinDigits || len(pin) > MaxDigits {
		return fmt.Errorf("the passcode needs %d to %d digits", MinDigits, MaxDigits)
	}
	for _, r := range pin {
		if r < '0' || r > '9' {
			return errors.New("the passcode may contain digits only")
		}
	}
	return nil
}

func digest(salt []byte, pin string, n int) []byte {
	sum := sha256.Sum256(append(append([]byte{}, salt...), pin...))
	for i := 1; i < n; i++ {
		sum = sha256.Sum256(append(sum[:], salt...))
	}
	return sum[:]
}

// Load reads the passcode file. It returns nil without an error when no
// passcode is set.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.Salt == "" || c.Hash == "" || c.Digits < MinDigits || c.Digits > MaxDigits || c.Rounds < 1 {
		return nil, fmt.Errorf("%s: not a passcode file", path)
	}
	return &c, nil
}

// Set stores a new passcode and forgets earlier wrong attempts.
func Set(path, pin string) error {
	if err := Valid(pin); err != nil {
		return err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	c := Config{Salt: hex.EncodeToString(salt), Hash: hex.EncodeToString(digest(salt, pin, rounds)), Digits: len(pin), Rounds: rounds}
	if err := writeJSON(path, c); err != nil {
		return err
	}
	_ = os.Remove(attemptsPath(path))
	return nil
}

// Clear removes the passcode: the device is no longer locked.
func Clear(path string) error {
	_ = os.Remove(attemptsPath(path))
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Check reports whether pin is the stored passcode.
func (c *Config) Check(pin string) bool {
	salt, err1 := hex.DecodeString(c.Salt)
	want, err2 := hex.DecodeString(c.Hash)
	if err1 != nil || err2 != nil || len(pin) != c.Digits {
		return false
	}
	return subtle.ConstantTimeCompare(digest(salt, pin, c.Rounds), want) == 1
}

func attemptsPath(path string) string { return path + ".attempts" }

// LoadAttempts returns the wrong attempts recorded for the passcode file.
func LoadAttempts(path string) Attempts {
	var a Attempts
	if data, err := os.ReadFile(attemptsPath(path)); err == nil {
		_ = json.Unmarshal(data, &a)
	}
	return a
}

// Wait returns how long entries are still refused.
func (a Attempts) Wait(now time.Time) time.Duration {
	if d := a.Until.Sub(now); d > 0 {
		// A clock that was set back must not lock the owner out for longer
		// than the longest wait.
		return min(d, maxWait)
	}
	return 0
}

// Failed records one more wrong passcode and returns the new state. It is
// kept in a file: restarting the device does not reset the count.
func Failed(path string, now time.Time) Attempts {
	a := LoadAttempts(path)
	a.Fails++
	a.Until = time.Time{}
	if a.Fails >= freeTries {
		wait := maxWait
		if shift := a.Fails - freeTries; shift < 6 {
			wait = min(firstWait<<shift, maxWait)
		}
		a.Until = now.Add(wait)
	}
	_ = writeJSON(attemptsPath(path), a)
	return a
}

// Succeeded forgets the wrong attempts.
func Succeeded(path string) { _ = os.Remove(attemptsPath(path)) }

func writeJSON(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(append(data, '\n')); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
