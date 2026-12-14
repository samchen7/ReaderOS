// Package pinyin is the Chinese input of the on-screen keyboard: it turns
// the letters typed so far into the characters and words they can stand for.
//
// The table (table.txt.gz, made by cmd/mkpinyin) comes from
// rime-pinyin-simp, Apache License 2.0; see
// third_party/src/rime-pinyin-simp-koreader. It is unpacked at the first
// use, not at start: a reader who never types Chinese does not pay for it.
package pinyin

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"strings"
	"sync"
)

//go:embed table.txt.gz
var packed []byte

var (
	once  sync.Once
	table map[string]string // code -> candidates, separated by spaces
)

func load() {
	once.Do(func() {
		table = map[string]string{}
		zr, err := gzip.NewReader(bytes.NewReader(packed))
		if err != nil {
			return
		}
		raw, err := io.ReadAll(zr)
		if err != nil {
			return
		}
		text := string(raw)
		for text != "" {
			line := text
			if i := strings.IndexByte(text, '\n'); i >= 0 {
				line, text = text[:i], text[i+1:]
			} else {
				text = ""
			}
			if i := strings.IndexByte(line, ' '); i > 0 {
				table[line[:i]] = line[i+1:]
			}
		}
	})
}

// MaxCode is the longest run of letters the keyboard keeps before a
// candidate has to be chosen.
const MaxCode = 24

// Candidate is one thing the typed letters can stand for.
type Candidate struct {
	Text string
	Used int // how many of the letters it takes
}

// Candidates returns what code (lower-case letters) can stand for, best
// first: what the whole of it spells, then what shorter and shorter
// beginnings of it spell. A candidate that takes only the beginning leaves
// the rest of the letters to be chosen next, so "nihao" is typed as 你, 好
// when the table has no word for it.
func Candidates(code string, limit int) []Candidate {
	load()
	var out []Candidate
	seen := map[string]bool{}
	for n := len(code); n >= 1 && len(out) < limit; n-- {
		list, ok := table[code[:n]]
		for ok && list != "" && len(out) < limit {
			s := list
			if i := strings.IndexByte(list, ' '); i >= 0 {
				s, list = list[:i], list[i+1:]
			} else {
				list = ""
			}
			if !seen[s] {
				seen[s] = true
				out = append(out, Candidate{Text: s, Used: n})
			}
		}
	}
	return out
}
