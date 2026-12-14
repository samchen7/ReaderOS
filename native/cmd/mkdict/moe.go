package main

import (
	"archive/zip"
	"bufio"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"readeros/internal/dict"
)

// ---- reading a spreadsheet ---------------------------------------------------------------

// readXLSX returns the rows of the first sheet as text, column A first.
func readXLSX(path string) ([][]string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	open := func(name string) (io.ReadCloser, error) {
		for _, f := range zr.File {
			if f.Name == name {
				return f.Open()
			}
		}
		return nil, fmt.Errorf("%s is missing: not a spreadsheet this tool reads", name)
	}

	// the shared strings: <si> holds one string, in one or more <t>
	var shared []string
	if rc, err := open("xl/sharedStrings.xml"); err == nil {
		dec := xml.NewDecoder(bufio.NewReaderSize(rc, 1<<20))
		var cur strings.Builder
		inSI, inT, inPhonetic := false, false, 0
		for {
			tok, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				rc.Close()
				return nil, err
			}
			switch t := tok.(type) {
			case xml.StartElement:
				switch t.Name.Local {
				case "si":
					inSI = true
					cur.Reset()
				case "rPh":
					inPhonetic++ // phonetic guides are not part of the text
				case "t":
					inT = inSI && inPhonetic == 0
				}
			case xml.EndElement:
				switch t.Name.Local {
				case "si":
					shared = append(shared, cur.String())
					inSI = false
				case "rPh":
					inPhonetic--
				case "t":
					inT = false
				}
			case xml.CharData:
				if inT {
					cur.Write(t)
				}
			}
		}
		rc.Close()
	}

	rc, err := open("xl/worksheets/sheet1.xml")
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	dec := xml.NewDecoder(bufio.NewReaderSize(rc, 1<<20))
	var rows [][]string
	var row []string
	var col int
	var typ string
	var val strings.Builder
	inV, inT := false, false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				row = nil
			case "c":
				typ, col = "", len(row)
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "t":
						typ = a.Value
					case "r":
						col = columnIndex(a.Value)
					}
				}
				val.Reset()
			case "v":
				inV = true
			case "t":
				inT = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inV = false
			case "t":
				inT = false
			case "c":
				s := val.String()
				if typ == "s" {
					if i, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && i >= 0 && i < len(shared) {
						s = shared[i]
					} else {
						s = ""
					}
				}
				for len(row) <= col {
					row = append(row, "")
				}
				row[col] = s
			case "row":
				rows = append(rows, row)
			}
		case xml.CharData:
			if inV || inT {
				val.Write(t)
			}
		}
	}
	if len(rows) == 0 {
		return nil, errors.New("the sheet is empty")
	}
	return rows, nil
}

// columnIndex turns the cell name "AB12" into the column number (A = 0).
func columnIndex(ref string) int {
	n := 0
	for _, c := range ref {
		if c < 'A' || c > 'Z' {
			break
		}
		n = n*26 + int(c-'A') + 1
	}
	return max(0, n-1)
}

// ---- the dictionaries of the Ministry of Education ---------------------------------------

// readMOE reads the columns 字詞名, 部首字, 總筆畫數, 注音一式, 漢語拼音, 相似詞,
// 相反詞, 釋義 and 多音參見訊息. Nothing of an article is rewritten; the fields
// are put below each other.
func readMOE(path string, simp *simplifier) ([]dict.Source, error) {
	rows, err := readXLSX(path)
	if err != nil {
		return nil, err
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[strings.TrimSpace(h)] = i
	}
	for _, need := range []string{"字詞名", "釋義"} {
		if _, ok := col[need]; !ok {
			return nil, fmt.Errorf("the column %q is missing: not a dictionary sheet of the Ministry of Education", need)
		}
	}
	get := func(row []string, name string) string {
		if i, ok := col[name]; ok && i < len(row) {
			return cellText(row[i])
		}
		return ""
	}
	var out []dict.Source
	for _, row := range rows[1:] {
		word, def := get(row, "字詞名"), get(row, "釋義")
		if word == "" || def == "" {
			continue
		}
		var b strings.Builder
		sound := strings.TrimSpace(get(row, "漢語拼音") + "　" + get(row, "注音一式"))
		if sound = strings.Trim(sound, "　"); sound != "" {
			b.WriteString(sound + "\n")
		}
		if []rune(word)[0] > 0x2E7F && len([]rune(word)) == 1 {
			if rad, strokes := get(row, "部首字"), get(row, "總筆畫數"); rad != "" && strokes != "" {
				b.WriteString("部首：" + rad + "　總筆畫：" + strokes + "\n")
			}
		}
		b.WriteString(def + "\n")
		if s := get(row, "相似詞"); s != "" {
			b.WriteString("相似詞：" + s + "\n")
		}
		if s := get(row, "相反詞"); s != "" {
			b.WriteString("相反詞：" + s + "\n")
		}
		if s := get(row, "多音參見訊息"); s != "" {
			b.WriteString(s + "\n")
		}
		src := dict.Source{Word: word, Text: b.String()}
		if simp != nil {
			src.Syn = simp.spellings(word)
		}
		out = append(out, src)
	}
	return out, nil
}

// cellText undoes what the spreadsheet format does to a line break
// ("_x000D_" is its spelling of a carriage return).
func cellText(s string) string {
	s = strings.ReplaceAll(s, "_x000D_", "")
	s = strings.ReplaceAll(s, "\r", "")
	return strings.TrimSpace(s)
}

// ---- simplified spellings --------------------------------------------------------------

// simplifier knows how CC-CEDICT spells traditional words and characters in
// simplified characters. It is used for the index only: a simplified
// spelling leads to the traditional word; the articles are not touched.
type simplifier struct {
	words map[string][]string   // traditional word -> simplified spellings
	chars map[rune]map[rune]int // traditional character -> simplified, with how often
}

func loadSimplifier(path string) (*simplifier, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := &simplifier{words: map[string][]string{}, chars: map[rune]map[rune]int{}}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, " ", 3)
		if len(parts) < 3 {
			continue
		}
		trad, simp := parts[0], parts[1]
		tr, sr := []rune(trad), []rune(simp)
		if len(tr) != len(sr) {
			continue
		}
		if trad != simp && !contains(s.words[trad], simp) {
			s.words[trad] = append(s.words[trad], simp)
		}
		for i := range tr {
			if s.chars[tr[i]] == nil {
				s.chars[tr[i]] = map[rune]int{}
			}
			s.chars[tr[i]][sr[i]]++
		}
	}
	if len(s.chars) == 0 {
		return nil, errors.New("no words in the CC-CEDICT file")
	}
	return s, sc.Err()
}

func contains(list []string, s string) bool {
	for _, l := range list {
		if l == s {
			return true
		}
	}
	return false
}

// spellings returns the simplified spellings of a traditional word: those
// CC-CEDICT lists for the word, else the word with every character replaced
// by its most usual simplified form.
func (s *simplifier) spellings(word string) []string {
	if w := s.words[word]; len(w) > 0 {
		return w
	}
	r := []rune(word)
	changed := false
	for i, c := range r {
		best, n := c, 0
		var cands []rune
		for to := range s.chars[c] {
			cands = append(cands, to)
		}
		sort.Slice(cands, func(a, b int) bool { return cands[a] < cands[b] }) // the same result on every run
		for _, to := range cands {
			if k := s.chars[c][to]; k > n {
				best, n = to, k
			}
		}
		if best != c {
			r[i], changed = best, true
		}
	}
	if !changed {
		return nil
	}
	return []string{string(r)}
}
