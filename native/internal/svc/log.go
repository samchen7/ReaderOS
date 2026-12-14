package svc

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Log is a size-limited log file with rotation: <name>.log, <name>.log.1 ...
// It never grows beyond (keep+1) * max bytes, which matters on the small
// flash of an e-reader.
type Log struct {
	mu     sync.Mutex
	dir    string
	name   string
	max    int64
	keep   int
	f      *os.File
	size   int64
	Mirror bool // also write to stderr
}

// OpenLog opens (or creates) dir/name.log. A log that cannot be opened
// degrades to stderr only: logging must never stop a service.
func OpenLog(dir, name string, maxKB, keep int) *Log {
	if maxKB <= 0 {
		maxKB = 512
	}
	if keep <= 0 {
		keep = 3
	}
	l := &Log{dir: dir, name: name, max: int64(maxKB) * 1024, keep: keep}
	l.open()
	return l
}

func (l *Log) path() string { return filepath.Join(l.dir, l.name+".log") }

func (l *Log) open() {
	_ = os.MkdirAll(l.dir, 0o755)
	f, err := os.OpenFile(l.path(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		l.f = nil
		return
	}
	l.f = f
	if st, err := f.Stat(); err == nil {
		l.size = st.Size()
	}
}

func (l *Log) rotate() {
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
	base := l.path()
	_ = os.Remove(fmt.Sprintf("%s.%d", base, l.keep))
	for i := l.keep - 1; i >= 1; i-- {
		_ = os.Rename(fmt.Sprintf("%s.%d", base, i), fmt.Sprintf("%s.%d", base, i+1))
	}
	_ = os.Rename(base, base+".1")
	l.size = 0
	l.open()
}

// Write appends raw bytes (used for the output of supervised processes).
func (l *Log) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Mirror {
		os.Stderr.Write(p)
	}
	if l.f == nil {
		l.open()
	}
	if l.f != nil {
		if l.size+int64(len(p)) > l.max && l.size > 0 {
			l.rotate()
		}
		if l.f != nil {
			n, _ := l.f.Write(p)
			l.size += int64(n)
		}
	}
	return len(p), nil
}

func (l *Log) line(level, scope, msg string, kv []any) {
	var sb strings.Builder
	sb.WriteString(time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	sb.WriteString(" [" + level + "] " + scope + ": " + msg)
	for i := 0; i+1 < len(kv); i += 2 {
		v := strings.ReplaceAll(fmt.Sprint(kv[i+1]), "\n", "\\n")
		if len(v) > 2000 {
			v = v[:2000] + "..."
		}
		fmt.Fprintf(&sb, " %v=%q", kv[i], v)
	}
	sb.WriteByte('\n')
	_, _ = l.Write([]byte(sb.String()))
}

// Info logs a normal event.
func (l *Log) Info(scope, msg string, kv ...any) { l.line("INFO", scope, msg, kv) }

// Error logs a failure.
func (l *Log) Error(scope, msg string, kv ...any) { l.line("ERROR", scope, msg, kv) }

// Printf adapts the log to printf-style callers.
func (l *Log) Printf(format string, args ...any) {
	l.line("INFO", l.name, fmt.Sprintf(format, args...), nil)
}

// Close flushes and closes the file.
func (l *Log) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		_ = l.f.Sync()
		l.f.Close()
		l.f = nil
	}
}
