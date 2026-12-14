package lock

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSetCheckClear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "system", "lock.json")
	if c, err := Load(path); c != nil || err != nil {
		t.Fatalf("no file: %v %v", c, err)
	}
	for _, bad := range []string{"", "123", "123456789", "12a4", "12 4"} {
		if Set(path, bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := Set(path, "4821"); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil || c == nil || c.Digits != 4 {
		t.Fatalf("load: %+v %v", c, err)
	}
	if !c.Check("4821") || c.Check("4822") || c.Check("482") || c.Check("48210") {
		t.Fatal("check")
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "4821") {
		t.Fatal("the passcode is stored in the clear")
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	// a new passcode gets a new salt
	_ = Set(path, "4821")
	c2, _ := Load(path)
	if c2.Salt == c.Salt || c2.Hash == c.Hash {
		t.Fatal("salt reused")
	}
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(path); c != nil || err == nil {
		t.Fatal("a damaged file must be an error, not 'no passcode'")
	}
	if err := Clear(path); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(path); c != nil || err != nil {
		t.Fatalf("after clear: %v %v", c, err)
	}
	if err := Clear(path); err != nil {
		t.Fatal("clearing twice must not fail")
	}
}

func TestAttempts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock.json")
	_ = Set(path, "4821")
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	for i := 1; i < freeTries; i++ {
		if a := Failed(path, now); a.Wait(now) != 0 || a.Fails != i {
			t.Fatalf("attempt %d: %+v", i, a)
		}
	}
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute, 15 * time.Minute}
	for i, w := range want {
		a := Failed(path, now)
		if a.Wait(now) != w {
			t.Fatalf("wait %d: %v, want %v", i, a.Wait(now), w)
		}
		if a.Wait(now.Add(w)) != 0 {
			t.Fatal("the wait must end")
		}
	}
	// kept across a restart, capped when the clock was set back, gone after a success
	if a := LoadAttempts(path); a.Fails != freeTries-1+len(want) || a.Wait(now.Add(-24*time.Hour)) != maxWait {
		t.Fatalf("reloaded: %+v", a)
	}
	Succeeded(path)
	if a := LoadAttempts(path); a.Fails != 0 || a.Wait(now) != 0 {
		t.Fatalf("after a success: %+v", a)
	}
	// a new passcode forgets the attempts as well
	Failed(path, now)
	_ = Set(path, "1111")
	if a := LoadAttempts(path); a.Fails != 0 {
		t.Fatal("attempts survive a new passcode")
	}
}
