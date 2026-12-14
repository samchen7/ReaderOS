package dict

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// Set is the dictionaries of one folder. The folder is read again when its
// content changes, so a dictionary copied to the device is found without a
// restart.
type Set struct {
	dir string

	mu     sync.Mutex
	stamp  string
	dicts  []*Dict
	broken []string // files that could not be opened, with the reason
}

// NewSet returns the dictionaries below dir. Nothing is read before the
// first use.
func NewSet(dir string) *Set { return &Set{dir: dir} }

// Dir is the folder the dictionaries are read from.
func (s *Set) Dir() string { return s.dir }

// listing finds the .ifo files, at most three folders deep.
func (s *Set) listing() (paths []string, stamp string) {
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") { // also the "._name" files macOS leaves on FAT
				continue
			}
			p := filepath.Join(dir, name)
			if e.IsDir() {
				if depth < 3 {
					walk(p, depth+1)
				}
				continue
			}
			if strings.HasSuffix(strings.ToLower(name), ".ifo") {
				if info, err := e.Info(); err == nil {
					paths = append(paths, p)
					stamp += fmt.Sprintf("%s|%d|%d\n", p, info.Size(), info.ModTime().UnixNano())
				}
			}
		}
	}
	walk(s.dir, 1)
	sort.Strings(paths)
	return paths, stamp
}

// refresh opens the dictionaries when the folder changed. Called with s.mu held.
func (s *Set) refresh() {
	paths, stamp := s.listing()
	if stamp == s.stamp && (s.dicts != nil || len(paths) == 0) {
		return
	}
	for _, d := range s.dicts {
		d.Close()
	}
	s.dicts, s.broken, s.stamp = nil, nil, stamp
	for _, p := range paths {
		d, err := OpenInfo(p)
		if err != nil {
			s.broken = append(s.broken, filepath.Base(p)+": "+err.Error())
			continue
		}
		s.dicts = append(s.dicts, d)
	}
}

func (s *Set) list() []*Dict {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh()
	return append([]*Dict(nil), s.dicts...)
}

// Names lists the dictionaries that were found.
func (s *Set) Names() []string {
	var out []string
	for _, d := range s.list() {
		out = append(out, d.Name)
	}
	return out
}

// Problems lists the dictionaries that cannot be used, with the reason.
func (s *Set) Problems() []string {
	ds := s.list()
	s.mu.Lock()
	out := append([]string(nil), s.broken...)
	s.mu.Unlock()
	for _, d := range ds {
		d.mu.Lock()
		if d.err != nil {
			out = append(out, d.err.Error())
		}
		d.mu.Unlock()
	}
	return out
}

// Result is what a lookup found.
type Result struct {
	Query   string  // what was asked for, cleaned
	Word    string  // the form that was found ("" = nothing); differs from Query for "running" -> "run"
	Entries []Entry // one per dictionary article
}

// Found reports whether there is an article.
func (r Result) Found() bool { return len(r.Entries) > 0 }

// Lookup looks a word up in all dictionaries. When the word itself has no
// article the base form of an English word (walked -> walk) or the longest
// beginning of a Chinese phrase (学习了 -> 学习) is tried.
func (s *Set) Lookup(query string) Result {
	res := Result{Query: Clean(query)}
	if res.Query == "" {
		return res
	}
	ds := s.list()
	for _, form := range forms(res.Query) {
		for _, d := range ds {
			es, err := d.Lookup(form)
			if err != nil {
				continue
			}
			res.Entries = append(res.Entries, es...)
		}
		if len(res.Entries) > 0 {
			res.Word = form
			return res
		}
	}
	return res
}

// Suggest returns headwords that begin with prefix, from all dictionaries.
func (s *Set) Suggest(prefix string, limit int) []string {
	prefix = Clean(prefix)
	if prefix == "" || limit <= 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, d := range s.list() {
		ws, err := d.Prefix(prefix, limit)
		if err != nil {
			continue
		}
		for _, w := range ws {
			if k := foldASCII(w); !seen[k] {
				seen[k] = true
				out = append(out, w)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return Compare(out[i], out[j]) < 0 })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Clean prepares text for a lookup: one line, no punctuation around it.
func Clean(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
	})
	if r := []rune(s); len(r) > 64 {
		s = strings.TrimSpace(string(r[:64]))
	}
	return s
}

func isHan(r rune) bool { return unicode.Is(unicode.Han, r) }

// forms lists what to look for, the most likely first.
func forms(q string) []string {
	out := []string{q}
	seen := map[string]bool{q: true}
	add := func(f string) {
		if f != "" && !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	runes := []rune(q)
	if isHan(runes[0]) {
		// a selection often runs past the word: try its beginnings
		n := 0
		for n < len(runes) && isHan(runes[n]) {
			n++
		}
		for l := min(n, 8); l >= 1; l-- {
			add(string(runes[:l]))
		}
		return out
	}
	word := q
	if i := strings.IndexByte(q, ' '); i > 0 {
		word = Clean(q[:i]) // a phrase without an article: its first word
		add(word)
	}
	for _, f := range baseForms(strings.ToLower(word)) {
		add(f)
	}
	return out
}

// baseForms guesses the dictionary form of an English word. The guesses are
// only tried; wrong ones find nothing.
func baseForms(w string) []string {
	var out []string
	cut := func(suffix string, repl ...string) {
		if !strings.HasSuffix(w, suffix) || len(w) <= len(suffix)+1 {
			return
		}
		stem := w[:len(w)-len(suffix)]
		for _, r := range repl {
			out = append(out, stem+r)
		}
		// stopped -> stop, running -> run
		if n := len(stem); n >= 3 && stem[n-1] == stem[n-2] && (suffix == "ed" || suffix == "ing" || suffix == "er" || suffix == "est") {
			out = append(out, stem[:n-1])
		}
	}
	if w != strings.ToLower(w) {
		out = append(out, strings.ToLower(w))
	}
	cut("'s", "")
	cut("’s", "")
	cut("ies", "y")
	cut("ves", "f", "fe")
	cut("es", "", "e")
	cut("s", "")
	cut("ied", "y")
	cut("ed", "", "e")
	cut("ing", "", "e")
	cut("ier", "y")
	cut("iest", "y")
	cut("er", "", "e")
	cut("est", "", "e")
	cut("ily", "y")
	cut("ly", "")
	return out
}
