// Package dict reads dictionaries in the StarDict format from a folder on
// the user storage. Nothing is loaded into memory but a thin index: every
// lookup reads a few kilobytes from the files. The device has little memory
// and a slow processor; a dictionary of a million words must not cost more
// than a small one.
//
// A StarDict dictionary is a set of files with one base name:
//
//	NAME.ifo             description (text, key=value)
//	NAME.idx             the words, sorted, each with the place of its article
//	NAME.dict[.dz]       the articles; .dz is dictzip (gzip in chunks)
//	NAME.syn             other spellings pointing at words (optional)
package dict

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Entry is one article.
type Entry struct {
	Word string // the headword as the dictionary writes it
	Text string // the article as plain text
	Dict string // the name of the dictionary
}

// Dict is one opened dictionary. It is safe for use by several goroutines.
type Dict struct {
	Name  string
	Words int

	base     string // path without extension
	seq      string // sametypesequence
	bits     int    // 32 or 64: width of the offsets in .idx
	idxSize  int64
	synWords int

	mu   sync.Mutex
	idx  *index // loaded on first use
	syn  *index // nil without a .syn file
	data *dataFile
	err  error // why the dictionary cannot be used
}

// OpenInfo reads the .ifo file. The other files are opened on first use.
func OpenInfo(ifoPath string) (*Dict, error) {
	raw, err := os.ReadFile(ifoPath)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r", ""), "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "StarDict's dict ifo file") {
		return nil, errors.New("not a StarDict .ifo file")
	}
	d := &Dict{base: strings.TrimSuffix(ifoPath, ".ifo"), bits: 32}
	for _, line := range lines[1:] {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "bookname":
			d.Name = v
		case "wordcount":
			d.Words, _ = strconv.Atoi(v)
		case "synwordcount":
			d.synWords, _ = strconv.Atoi(v)
		case "idxfilesize":
			d.idxSize, _ = strconv.ParseInt(v, 10, 64)
		case "sametypesequence":
			d.seq = v
		case "idxoffsetbits":
			if v == "64" {
				d.bits = 64
			}
		}
	}
	if d.Name == "" {
		d.Name = strings.TrimSuffix(baseName(ifoPath), ".ifo")
	}
	if d.Words <= 0 {
		return nil, errors.New("the .ifo file gives no word count")
	}
	return d, nil
}

func baseName(p string) string {
	if i := strings.LastIndexAny(p, "/\\"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// load opens the index and the article file. Called with d.mu held.
func (d *Dict) load() error {
	if d.idx != nil || d.err != nil {
		return d.err
	}
	fail := func(err error) error {
		d.err = fmt.Errorf("%s: %w", d.Name, err)
		return d.err
	}
	if _, err := os.Stat(d.base + ".idx"); err != nil {
		if _, gz := os.Stat(d.base + ".idx.gz"); gz == nil {
			return fail(errors.New("the index is compressed (.idx.gz); unpack it with gunzip first"))
		}
		return fail(err)
	}
	idx, err := openIndex(d.base+".idx", d.bits/8+4)
	if err != nil {
		return fail(err)
	}
	if idx.count != d.Words {
		idx.close()
		return fail(fmt.Errorf("the index holds %d words, the description says %d", idx.count, d.Words))
	}
	data, err := openData(d.base)
	if err != nil {
		idx.close()
		return fail(err)
	}
	d.idx, d.data = idx, data
	if d.synWords > 0 {
		if syn, err := openIndex(d.base+".syn", 4); err == nil {
			d.syn = syn
		}
	}
	return nil
}

// Close releases the files.
func (d *Dict) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.idx != nil {
		d.idx.close()
		d.idx = nil
	}
	if d.syn != nil {
		d.syn.close()
		d.syn = nil
	}
	if d.data != nil {
		d.data.close()
		d.data = nil
	}
}

// Lookup returns the articles of a word. Upper and lower case of the letters
// A to Z are the same word, as in the order of the index.
func (d *Dict) Lookup(word string) ([]Entry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.load(); err != nil {
		return nil, err
	}
	var out []Entry
	seen := map[int]bool{}
	add := func(e indexEntry) error {
		if seen[e.n] {
			return nil
		}
		seen[e.n] = true
		off, size := d.place(e.payload)
		raw, err := d.data.read(off, size)
		if err != nil {
			return err
		}
		if text := articleText(raw, d.seq); text != "" {
			out = append(out, Entry{Word: e.word, Text: text, Dict: d.Name})
		}
		return nil
	}
	hits, err := d.idx.find(word, 8)
	if err != nil {
		return nil, err
	}
	for _, e := range hits {
		if err := add(e); err != nil {
			return nil, err
		}
	}
	if d.syn != nil {
		syns, err := d.syn.find(word, 8)
		if err != nil {
			return out, nil // a broken synonym file must not hide the words
		}
		for _, s := range syns {
			e, err := d.idx.at(int(binary.BigEndian.Uint32(s.payload)))
			if err != nil {
				continue
			}
			if err := add(e); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// Prefix returns up to limit headwords that begin with prefix.
func (d *Dict) Prefix(prefix string, limit int) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.load(); err != nil {
		return nil, err
	}
	return d.idx.prefix(prefix, limit)
}

func (d *Dict) place(payload []byte) (off int64, size int) {
	if d.bits == 64 {
		return int64(binary.BigEndian.Uint64(payload)), int(binary.BigEndian.Uint32(payload[8:]))
	}
	return int64(binary.BigEndian.Uint32(payload)), int(binary.BigEndian.Uint32(payload[4:]))
}

// ---- index (.idx and .syn) ---------------------------------------------------------------

// sparseStep: one word in this many is kept in memory. A lookup reads the
// words between two of them from the file (about a kilobyte).
const sparseStep = 32

// maxWord is the longest headword the format allows (255 bytes and the NUL).
const maxWord = 256

type index struct {
	f       *os.File
	size    int64
	payload int // bytes after the word's NUL
	count   int
	keys    []byte   // the kept words, one after the other
	keyEnd  []uint32 // end of word i in keys
	fileOff []int64  // where the block of word i*sparseStep starts in the file
}

type indexEntry struct {
	n       int // number of the word in the index
	word    string
	payload []byte
}

func openIndex(path string, payload int) (*index, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	x := &index{f: f, size: st.Size(), payload: payload}
	r := bufio.NewReaderSize(f, 256<<10)
	var pos int64
	skip := make([]byte, payload)
	for {
		word, err := r.ReadSlice(0)
		if err == io.EOF && len(word) == 0 {
			break
		}
		if err != nil || len(word) > maxWord {
			f.Close()
			return nil, fmt.Errorf("%s is damaged near byte %d", baseName(path), pos)
		}
		if x.count%sparseStep == 0 {
			x.keys = append(x.keys, word[:len(word)-1]...)
			x.keyEnd = append(x.keyEnd, uint32(len(x.keys)))
			x.fileOff = append(x.fileOff, pos)
		}
		pos += int64(len(word))
		if _, err := io.ReadFull(r, skip); err != nil {
			f.Close()
			return nil, fmt.Errorf("%s ends in the middle of a word", baseName(path))
		}
		pos += int64(payload)
		x.count++
	}
	return x, nil
}

func (x *index) close() { x.f.Close() }

func (x *index) key(i int) []byte {
	start := uint32(0)
	if i > 0 {
		start = x.keyEnd[i-1]
	}
	return x.keys[start:x.keyEnd[i]]
}

// block reads the words of sparse block b.
func (x *index) block(b int) ([]indexEntry, error) {
	if b < 0 || b >= len(x.fileOff) {
		return nil, nil
	}
	end := x.size
	if b+1 < len(x.fileOff) {
		end = x.fileOff[b+1]
	}
	buf := make([]byte, end-x.fileOff[b])
	if _, err := x.f.ReadAt(buf, x.fileOff[b]); err != nil {
		return nil, err
	}
	var out []indexEntry
	for n := b * sparseStep; len(buf) > 0; n++ {
		i := bytes.IndexByte(buf, 0)
		if i < 0 || i+1+x.payload > len(buf) {
			return nil, errors.New("the index is damaged")
		}
		out = append(out, indexEntry{n: n, word: string(buf[:i]), payload: buf[i+1 : i+1+x.payload]})
		buf = buf[i+1+x.payload:]
	}
	return out, nil
}

// at returns word number n.
func (x *index) at(n int) (indexEntry, error) {
	if n < 0 || n >= x.count {
		return indexEntry{}, errors.New("no such word")
	}
	es, err := x.block(n / sparseStep)
	if err != nil {
		return indexEntry{}, err
	}
	if n%sparseStep >= len(es) {
		return indexEntry{}, errors.New("the index is damaged")
	}
	return es[n%sparseStep], nil
}

// startBlock is the last block whose first word sorts before w: the place
// to start reading from, since equal words may begin in the block before.
func (x *index) startBlock(w string) int {
	lo, hi := 0, len(x.fileOff) // first block whose key >= w
	for lo < hi {
		mid := (lo + hi) / 2
		if foldCompare(string(x.key(mid)), w) < 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return max(0, lo-1)
}

// scan calls fn for the words from the place where w would stand, in order,
// until fn returns false.
func (x *index) scan(w string, fn func(e indexEntry) bool) error {
	for b := x.startBlock(w); b < len(x.fileOff); b++ {
		es, err := x.block(b)
		if err != nil {
			return err
		}
		for _, e := range es {
			if foldCompare(e.word, w) < 0 {
				continue
			}
			if !fn(e) {
				return nil
			}
		}
	}
	return nil
}

// find returns the words equal to w (ignoring the case of A to Z).
func (x *index) find(w string, limit int) ([]indexEntry, error) {
	var out []indexEntry
	err := x.scan(w, func(e indexEntry) bool {
		if foldCompare(e.word, w) != 0 || len(out) >= limit {
			return false
		}
		out = append(out, e)
		return true
	})
	return out, err
}

func (x *index) prefix(p string, limit int) ([]string, error) {
	var out []string
	fp := foldASCII(p)
	err := x.scan(p, func(e indexEntry) bool {
		if !strings.HasPrefix(foldASCII(e.word), fp) || len(out) >= limit {
			return false
		}
		if len(out) == 0 || out[len(out)-1] != e.word {
			out = append(out, e.word)
		}
		return true
	})
	return out, err
}

// foldASCII lowers A to Z and nothing else, as the StarDict order does.
func foldASCII(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if b[j] >= 'A' && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

// foldCompare compares two words the way the index is sorted, ignoring the
// case of A to Z (the order of the bytes otherwise).
func foldCompare(a, b string) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			if ca < cb {
				return -1
			}
			return 1
		}
	}
	return len(a) - len(b)
}

// Compare is the full order of a StarDict index: without case first, then
// by the bytes. Tools that write an index sort with it.
func Compare(a, b string) int {
	if c := foldCompare(a, b); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

// ---- articles (.dict and .dict.dz) ---------------------------------------------------------

// maxArticle bounds what one lookup reads; a longer article is cut.
const maxArticle = 256 << 10

type dataFile struct {
	f *os.File
	// dictzip
	dz       bool
	chunkLen int
	chunkOff []int64 // where each compressed chunk starts; one more at the end
	lastN    int     // number of the chunk in last
	last     []byte
	// a plain gzip file is unpacked into memory when it is small
	whole []byte
}

func openData(base string) (*dataFile, error) {
	if f, err := os.Open(base + ".dict"); err == nil {
		return &dataFile{f: f}, nil
	}
	f, err := os.Open(base + ".dict.dz")
	if err != nil {
		return nil, errors.New("the article file (.dict or .dict.dz) is missing")
	}
	d := &dataFile{f: f, dz: true, lastN: -1}
	if err := d.readDictzipHeader(); err != nil {
		// gzip without the chunk table: usable only when it fits in memory
		if _, serr := f.Seek(0, io.SeekStart); serr != nil {
			f.Close()
			return nil, err
		}
		zr, zerr := gzip.NewReader(f)
		if zerr != nil {
			f.Close()
			return nil, err
		}
		whole, rerr := io.ReadAll(io.LimitReader(zr, 16<<20+1))
		if rerr != nil || len(whole) > 16<<20 {
			f.Close()
			return nil, fmt.Errorf("%s.dict.dz is gzip without a dictzip table and too large to unpack in memory; unpack it with gunzip", baseName(base))
		}
		d.dz, d.whole = false, whole
	}
	return d, nil
}

func (d *dataFile) close() { d.f.Close() }

func (d *dataFile) readDictzipHeader() error {
	r := bufio.NewReader(d.f)
	head := make([]byte, 10)
	if _, err := io.ReadFull(r, head); err != nil || head[0] != 0x1f || head[1] != 0x8b || head[2] != 8 {
		return errors.New("not a gzip file")
	}
	flags := head[3]
	pos := int64(10)
	var sizes []int
	if flags&4 != 0 { // FEXTRA
		var n [2]byte
		if _, err := io.ReadFull(r, n[:]); err != nil {
			return err
		}
		extra := make([]byte, binary.LittleEndian.Uint16(n[:]))
		if _, err := io.ReadFull(r, extra); err != nil {
			return err
		}
		pos += 2 + int64(len(extra))
		for len(extra) >= 4 {
			id, l := string(extra[:2]), int(binary.LittleEndian.Uint16(extra[2:]))
			if 4+l > len(extra) {
				break
			}
			sub := extra[4 : 4+l]
			if id == "RA" && l >= 6 {
				d.chunkLen = int(binary.LittleEndian.Uint16(sub[2:]))
				n := int(binary.LittleEndian.Uint16(sub[4:]))
				if 6+2*n > l {
					return errors.New("the dictzip table is damaged")
				}
				for i := 0; i < n; i++ {
					sizes = append(sizes, int(binary.LittleEndian.Uint16(sub[6+2*i:])))
				}
			}
			extra = extra[4+l:]
		}
	}
	if d.chunkLen == 0 || len(sizes) == 0 {
		return errors.New("no dictzip table")
	}
	for _, bit := range []byte{8, 16} { // FNAME, FCOMMENT
		if flags&bit != 0 {
			s, err := r.ReadSlice(0)
			if err != nil {
				return err
			}
			pos += int64(len(s))
		}
	}
	if flags&2 != 0 { // FHCRC
		pos += 2
	}
	d.chunkOff = make([]int64, 0, len(sizes)+1)
	for _, s := range sizes {
		d.chunkOff = append(d.chunkOff, pos)
		pos += int64(s)
	}
	d.chunkOff = append(d.chunkOff, pos)
	return nil
}

func (d *dataFile) chunk(n int) ([]byte, error) {
	if n == d.lastN {
		return d.last, nil
	}
	if n < 0 || n+1 >= len(d.chunkOff) {
		return nil, errors.New("the article lies outside the file")
	}
	comp := make([]byte, d.chunkOff[n+1]-d.chunkOff[n])
	if _, err := d.f.ReadAt(comp, d.chunkOff[n]); err != nil {
		return nil, err
	}
	// Every chunk is a deflate stream of its own that was flushed, not
	// ended: the reader runs out of input after the last byte of the chunk.
	fr := flate.NewReader(bytes.NewReader(comp))
	out := make([]byte, d.chunkLen)
	got, err := io.ReadFull(fr, out)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, fmt.Errorf("cannot unpack the article file: %w", err)
	}
	if got == 0 {
		return nil, errors.New("cannot unpack the article file")
	}
	d.lastN, d.last = n, out[:got]
	return d.last, nil
}

func (d *dataFile) read(off int64, size int) ([]byte, error) {
	if size < 0 || off < 0 {
		return nil, errors.New("the index is damaged")
	}
	size = min(size, maxArticle)
	if d.whole != nil {
		if off+int64(size) > int64(len(d.whole)) {
			return nil, errors.New("the article lies outside the file")
		}
		return d.whole[off : off+int64(size)], nil
	}
	if !d.dz {
		buf := make([]byte, size)
		if _, err := d.f.ReadAt(buf, off); err != nil {
			return nil, err
		}
		return buf, nil
	}
	out := make([]byte, 0, size)
	for len(out) < size {
		pos := off + int64(len(out))
		c, err := d.chunk(int(pos / int64(d.chunkLen)))
		if err != nil {
			return nil, err
		}
		in := int(pos % int64(d.chunkLen))
		if in >= len(c) {
			return nil, errors.New("the article lies outside the file")
		}
		out = append(out, c[in:min(len(c), in+size-len(out))]...)
	}
	return out, nil
}

// ---- article text ----------------------------------------------------------------------

// articleText turns the fields of an article into plain text. seq is the
// sametypesequence of the dictionary ("" = every field names its type).
func articleText(raw []byte, seq string) string {
	var parts []string
	field := func(typ byte, b []byte) {
		switch typ {
		case 'm', 'l', 'w', 'y':
			parts = append(parts, string(b))
		case 't':
			if s := strings.TrimSpace(string(b)); s != "" {
				parts = append(parts, "["+s+"]")
			}
		case 'h', 'x', 'g', 'k':
			parts = append(parts, stripMarkup(string(b)))
		}
	}
	for i := 0; len(raw) > 0; i++ {
		var typ byte
		last := false
		if seq != "" {
			if i >= len(seq) {
				break
			}
			typ, last = seq[i], i == len(seq)-1
		} else {
			typ, raw = raw[0], raw[1:]
		}
		upper := typ >= 'A' && typ <= 'Z'
		switch {
		case last:
			field(typ, raw)
			raw = nil
		case upper:
			if len(raw) < 4 {
				raw = nil
				break
			}
			n := int(binary.BigEndian.Uint32(raw))
			if n < 0 || 4+n > len(raw) {
				raw = nil
				break
			}
			field(typ, raw[4:4+n])
			raw = raw[4+n:]
		default:
			n := bytes.IndexByte(raw, 0)
			if n < 0 {
				field(typ, raw)
				raw = nil
				break
			}
			field(typ, raw[:n])
			raw = raw[n+1:]
		}
	}
	return tidy(strings.Join(parts, "\n"))
}

var (
	reBreak  = regexp.MustCompile(`(?i)<\s*(br|/p|/div|/li|/tr|/h[1-6]|/dt|/dd)\s*/?\s*>`)
	reDrop   = regexp.MustCompile(`(?is)<(style|script)\b.*?</(style|script)\s*>`)
	reTag    = regexp.MustCompile(`<[^<>]{0,400}>`)
	reSpaces = regexp.MustCompile(`[ \t\x{00A0}]+`)
)

func stripMarkup(s string) string {
	s = reDrop.ReplaceAllString(s, "")
	s = reBreak.ReplaceAllString(s, "\n")
	s = reTag.ReplaceAllString(s, "")
	return html.UnescapeString(s)
}

// tidy removes what a small screen has no use for: control characters,
// runs of spaces and empty lines.
func tidy(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\r", ""), "")
	s = strings.ReplaceAll(s, `\n`, "\n") // some converters leave the two characters
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(reSpaces.ReplaceAllString(strings.Map(func(r rune) rune {
			switch {
			case r < 0x20 || r == 0x7f:
				return ' '
			case r >= 0xE000 && r <= 0xF8FF, r >= 0x200B && r <= 0x200D, r == 0xFEFF:
				return -1 // private signs of some source's own font; zero-width marks
			}
			return r
		}, l), " "))
		if l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}
