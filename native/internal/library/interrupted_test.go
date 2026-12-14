package library

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"readeros/internal/store"
)

// recLog keeps what the library says.
type recLog struct {
	mu    sync.Mutex
	lines []string
}

func (r *recLog) add(level, scope, msg string, kv []any) {
	r.mu.Lock()
	r.lines = append(r.lines, fmt.Sprint(level, " ", scope, ": ", msg, " ", kv))
	r.mu.Unlock()
}
func (r *recLog) Info(scope, msg string, kv ...any)  { r.add("INFO", scope, msg, kv) }
func (r *recLog) Error(scope, msg string, kv ...any) { r.add("ERROR", scope, msg, kv) }

// count says how many lines hold s, and forgets all lines.
func (r *recLog) count(s string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, l := range r.lines {
		if strings.Contains(l, s) {
			n++
		}
	}
	r.lines = nil
	return n
}

func gamesLib(t *testing.T, n int) (*Library, string, *recLog) {
	t.Helper()
	dir := t.TempDir()
	data, _ := store.New(filepath.Join(dir, "data"))
	cache, _ := store.New(filepath.Join(dir, "cache"))
	books := filepath.Join(dir, "Books")
	for i := 0; i < n; i++ {
		for _, folder := range []string{"1_甲", "2_乙"} {
			file := filepath.Join(books, "围棋", folder, fmt.Sprintf("%s-%02d.sgf", folder, i))
			_ = os.MkdirAll(filepath.Dir(file), 0o755)
			game := fmt.Sprintf("(;GM[1]SZ[19]PB[%s]PW[w%d];B[pd];W[dp];B[%c%c])", folder, i, 'a'+i%19, 'a'+(i/19)%19)
			if err := os.WriteFile(file, []byte(game), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	log := &recLog{}
	l, err := Open(Options{Data: data, Cache: cache, BooksDir: books, ExportsDir: filepath.Join(dir, "Exports"), Helper: helper(t), Log: log})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.WaitIndexed)
	l.Scan("test")
	if got := l.Count(""); got != 2*n {
		t.Fatalf("%d games, %d expected", got, 2*n)
	}
	return l, books, log
}

// After a hard restart the storage was remounted while the first scan walked
// it: every file that was not reached was taken for removed, and all of them
// were read again by the next scan. A folder that cannot be read to its end
// changes nothing.
func TestAFolderThatCannotBeReadToItsEndChangesNothing(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	l, books, log := gamesLib(t, 5)
	whole := l.Signature()
	log.count("")

	shut := filepath.Join(books, "围棋", "2_乙")
	if err := os.Chmod(shut, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(shut, 0o755)
	if l.Signature() == whole {
		t.Fatal("a folder that could not be read has the fingerprint of the whole one")
	}
	if changed, _ := l.Scan("test"); changed {
		t.Fatal("the scan of a folder that could not be read changed the library")
	}
	if got := l.Count(""); got != 10 {
		t.Fatalf("%d games left of 10", got)
	}
	if log.count("could not be read to its end") != 1 {
		t.Fatal("the skipped scan is not in the log")
	}

	// the storage is back: nothing has to be read again
	_ = os.Chmod(shut, 0o755)
	if l.Signature() != whole {
		t.Fatal("the fingerprint did not come back")
	}
	if changed, _ := l.Scan("test"); changed {
		t.Fatal("the scan after it found something to do")
	}
	if n := log.count("game records read"); n != 0 {
		t.Fatal("games were read again")
	}
}

// A folder that is renamed (the dashboard renumbers folders when they are
// dragged) moves its files: that is no removal. A file that is really gone
// is still named.
func TestMovedFilesAreNotLoggedAsRemoved(t *testing.T) {
	l, books, log := gamesLib(t, 5)
	log.count("")
	if err := os.Rename(filepath.Join(books, "围棋", "2_乙"), filepath.Join(books, "围棋", "7_乙")); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(books, "围棋", "1_甲", "1_甲-03.sgf")
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	l.Scan("test")
	if got := l.Count(""); got != 9 {
		t.Fatalf("%d games, 9 expected", got)
	}
	log.mu.Lock()
	lines := append([]string(nil), log.lines...)
	log.mu.Unlock()
	removed, moved := 0, 0
	for _, line := range lines {
		switch {
		case strings.Contains(line, "file removed"):
			removed++
			if !strings.Contains(line, "1_甲-03.sgf") {
				t.Fatalf("a file that only moved is called removed: %s", line)
			}
		case strings.Contains(line, "files moved"):
			moved++
			if !strings.Contains(line, "5") {
				t.Fatalf("five files moved: %s", line)
			}
		}
	}
	if removed != 1 || moved != 1 {
		t.Fatalf("removed %d, moved %d lines: %v", removed, moved, lines)
	}
}
