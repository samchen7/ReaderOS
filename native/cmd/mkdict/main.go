// mkdict converts free dictionary data into the StarDict files ReaderOS
// reads. It runs on the computer; the device only reads the result.
//
//	go run ./cmd/mkdict -format tsv    -name NAME -in words.tsv   -out DIR/base
//	go run ./cmd/mkdict -format ecdict -name NAME -in ecdict.csv  -out DIR/base
//	go run ./cmd/mkdict -format cedict -name NAME -in cedict.txt  -out DIR/base
//
// Formats:
//
//	tsv     word <TAB> article [<TAB> other|spellings]; "\n" in the article
//	        is a line break; lines that begin with # are skipped
//	ecdict  the CSV of the ECDICT project (English words, Chinese meanings)
//	cedict  the text file of CC-CEDICT (Chinese words, pinyin, English meanings)
//	moe     the spreadsheet (.xlsx) of a dictionary of the Ministry of Education
//	        of Taiwan (國語辭典簡編本 and its relatives). The articles stay as
//	        they are, in traditional characters: the licence (CC BY-ND 3.0 TW
//	        with a usage notice) forbids changing them or converting them to
//	        simplified characters. With -cedict the simplified spellings lead
//	        to the traditional words, so that both can be looked up.
package main

import (
	"bufio"
	"encoding/csv"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"readeros/internal/dict"
)

func main() {
	format := flag.String("format", "tsv", "tsv, ecdict, cedict or moe")
	name := flag.String("name", "", "the name shown above the articles")
	desc := flag.String("desc", "", "source and licence, one line")
	in := flag.String("in", "", "the source file")
	out := flag.String("out", "", "the path of the result without extension")
	minimal := flag.Bool("common", false, "ecdict: only words that carry a frequency or an exam tag")
	cedict := flag.String("cedict", "", "moe: the CC-CEDICT text file, for the simplified spellings that lead to the traditional words")
	lookup := flag.String("lookup", "", "look a word up in the dictionaries of the folder -in, to check a result")
	flag.Parse()
	if *lookup != "" && *in != "" {
		set := dict.NewSet(*in)
		res := set.Lookup(*lookup)
		fmt.Printf("dictionaries: %s\nquery %q, found as %q\n", strings.Join(set.Names(), ", "), res.Query, res.Word)
		for _, e := range res.Entries {
			fmt.Printf("--- %s · %s\n%s\n", e.Word, e.Dict, e.Text)
		}
		for _, p := range set.Problems() {
			fmt.Println("problem:", p)
		}
		return
	}
	if *name == "" || *in == "" || *out == "" {
		flag.Usage()
		os.Exit(2)
	}
	f, err := os.Open(*in)
	if err != nil {
		fail(err)
	}
	defer f.Close()
	var src []dict.Source
	info := dict.Info{Name: *name, Description: *desc}
	switch *format {
	case "tsv":
		src, err = readTSV(f)
	case "ecdict":
		src, err = readECDICT(f, *minimal)
	case "cedict":
		src, err = readCEDICT(f)
	case "moe":
		var simp *simplifier
		if *cedict != "" {
			if simp, err = loadSimplifier(*cedict); err != nil {
				fail(err)
			}
		}
		src, err = readMOE(*in, simp)
		info.SynOfWords = true
	default:
		err = fmt.Errorf("unknown format %q", *format)
	}
	if err != nil {
		fail(err)
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		fail(err)
	}
	if err := dict.Write(*out, info, src); err != nil {
		fail(err)
	}
	d, err := dict.OpenInfo(*out + ".ifo")
	if err != nil {
		fail(err)
	}
	fmt.Printf("%s: %d words from %d source lines\n", *out, d.Words, len(src))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "mkdict:", err)
	os.Exit(1)
}

func readTSV(r io.Reader) ([]dict.Source, error) {
	var out []dict.Source
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "#") || strings.TrimSpace(line) == "" {
			continue
		}
		cols := strings.SplitN(line, "\t", 3)
		if len(cols) < 2 {
			continue
		}
		s := dict.Source{Word: cols[0], Text: strings.ReplaceAll(cols[1], `\n`, "\n")}
		if len(cols) == 3 {
			s.Syn = strings.Split(cols[2], "|")
		}
		out = append(out, s)
	}
	return out, sc.Err()
}

// readECDICT reads the columns word, phonetic, definition, translation, pos,
// collins, oxford, tag, bnc, frq, exchange, detail, audio. The article is
// the phonetic spelling and the Chinese meanings; the inflected forms of the
// exchange column lead to the word.
func readECDICT(r io.Reader, common bool) ([]dict.Source, error) {
	cr := csv.NewReader(bufio.NewReaderSize(r, 1<<20))
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	head, err := cr.Read()
	if err != nil {
		return nil, err
	}
	col := map[string]int{}
	for i, h := range head {
		col[strings.TrimSpace(strings.TrimPrefix(h, "\xef\xbb\xbf"))] = i
	}
	for _, need := range []string{"word", "phonetic", "translation", "exchange"} {
		if _, ok := col[need]; !ok {
			return nil, fmt.Errorf("the column %q is missing: not the ECDICT CSV", need)
		}
	}
	get := func(rec []string, name string) string {
		if i, ok := col[name]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	var out []dict.Source
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			continue // a damaged line is not worth the whole dictionary
		}
		word, tr := get(rec, "word"), get(rec, "translation")
		if word == "" || tr == "" {
			continue
		}
		if common {
			known := get(rec, "tag") != "" || get(rec, "collins") != "" && get(rec, "collins") != "0" || get(rec, "oxford") == "1"
			for _, n := range []string{"bnc", "frq"} {
				if v := get(rec, n); v != "" && v != "0" {
					known = true
				}
			}
			if !known {
				continue
			}
		}
		var b strings.Builder
		if ph := get(rec, "phonetic"); ph != "" {
			b.WriteString("[" + ph + "]\n")
		}
		b.WriteString(strings.ReplaceAll(tr, `\n`, "\n"))
		s := dict.Source{Word: word, Text: b.String()}
		for _, part := range strings.Split(get(rec, "exchange"), "/") {
			kind, form, ok := strings.Cut(part, ":")
			if ok && form != "" && strings.Contains("pdi3rts", kind) && len(kind) == 1 {
				s.Syn = append(s.Syn, form)
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// readCEDICT reads lines like
//
//	學習 学习 [xue2 xi2] /to learn/to study/
//
// The simplified spelling is the word, the traditional one leads to it.
func readCEDICT(r io.Reader) ([]dict.Source, error) {
	var out []dict.Source
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lb, rb := strings.Index(line, " ["), strings.Index(line, "] /")
		if lb < 0 || rb < lb {
			continue
		}
		words := strings.Fields(line[:lb])
		if len(words) != 2 {
			continue
		}
		defs := strings.Split(strings.Trim(line[rb+2:], "/"), "/")
		for i, d := range defs {
			defs[i] = cedictText(d)
		}
		s := dict.Source{Word: words[1], Text: Pinyin(line[lb+2:rb]) + "\n" + strings.Join(defs, "; ")}
		if words[0] != words[1] {
			s.Syn = []string{words[0]}
		}
		out = append(out, s)
	}
	return out, sc.Err()
}

// cedictText rewrites the pinyin inside a meaning ("see 學習|学习[xue2 xi2]").
func cedictText(s string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '[')
		j := strings.IndexByte(s, ']')
		if i < 0 || j < i {
			break
		}
		b.WriteString(s[:i+1] + Pinyin(s[i+1:j]) + "]")
		s = s[j+1:]
	}
	b.WriteString(s)
	return b.String()
}

// Pinyin turns numbered pinyin into pinyin with tone marks: "xue2 xi2" ->
// "xué xí", "lu:4" -> "lǜ", "r5" -> "r".
func Pinyin(s string) string {
	parts := strings.Fields(s)
	for i, p := range parts {
		parts[i] = syllable(p)
	}
	return strings.Join(parts, " ")
}

var toneMarks = map[rune][]rune{
	'a': []rune("āáǎà"), 'e': []rune("ēéěè"), 'i': []rune("īíǐì"), 'o': []rune("ōóǒò"), 'u': []rune("ūúǔù"), 'ü': []rune("ǖǘǚǜ"),
	'A': []rune("ĀÁǍÀ"), 'E': []rune("ĒÉĚÈ"), 'O': []rune("ŌÓǑÒ"),
}

func syllable(p string) string {
	if p == "" {
		return p
	}
	tone := int(p[len(p)-1] - '0')
	if tone < 1 || tone > 5 {
		return p // not a syllable: a letter, a comma, a middle dot
	}
	r := []rune(strings.NewReplacer("u:", "ü", "U:", "Ü", "v", "ü").Replace(p[:len(p)-1]))
	if tone == 5 {
		return string(r)
	}
	at := -1
	lower := []rune(strings.ToLower(string(r)))
	for i, c := range lower { // a and e take the mark; in "ou" the o does
		if c == 'a' || c == 'e' || (c == 'o' && i+1 < len(lower) && lower[i+1] == 'u') {
			at = i
			break
		}
	}
	if at < 0 { // otherwise the last vowel
		for i := len(lower) - 1; i >= 0; i-- {
			if strings.ContainsRune("aeiouü", lower[i]) {
				at = i
				break
			}
		}
	}
	if at < 0 {
		return string(r)
	}
	if marks, ok := toneMarks[r[at]]; ok {
		r[at] = marks[tone-1]
	}
	return string(r)
}
