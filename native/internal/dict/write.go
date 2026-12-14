package dict

import (
	"bufio"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"sort"
	"strings"
)

// Source is one article to be written.
type Source struct {
	Word string
	Text string   // plain text
	Syn  []string // other spellings that lead to this article
}

// Info describes a dictionary that is written.
type Info struct {
	Name        string
	Description string // one line: source and licence
	// SynOfWords keeps another spelling that is a headword itself: a lookup
	// of it then shows its own article and the one it leads to. That is
	// what a simplified spelling needs that is also a traditional character
	// of its own (干 leads to 乾 and 幹 and is a word itself).
	SynOfWords bool
}

// dzChunk is the size of a dictzip chunk; 58315 is what the dictzip tool uses.
const dzChunk = 58315

// Write stores the articles as a StarDict dictionary: base.ifo, base.idx,
// base.dict.dz and, with other spellings, base.syn. It is used by the
// converter on the computer and by the tests; the device only reads.
func Write(base string, info Info, src []Source) error {
	type item struct {
		word string
		text []byte
	}
	var items []item
	for _, s := range src {
		w := strings.TrimSpace(s.Word)
		t := tidy(s.Text)
		if w == "" || t == "" || len(w) >= maxWord || strings.ContainsRune(w, 0) {
			continue
		}
		items = append(items, item{w, []byte(t)})
	}
	if len(items) == 0 {
		return errors.New("no articles")
	}
	sort.SliceStable(items, func(i, j int) bool { return Compare(items[i].word, items[j].word) < 0 })
	// same word twice: one article
	merged := items[:1]
	for _, it := range items[1:] {
		last := &merged[len(merged)-1]
		if last.word == it.word {
			if !bytes.Equal(last.text, it.text) {
				last.text = append(append(last.text, '\n'), it.text...)
			}
			continue
		}
		merged = append(merged, it)
	}
	items = merged

	var idx bytes.Buffer
	number := map[string]uint32{}
	dz, err := newDzWriter(base + ".dict.dz")
	if err != nil {
		return err
	}
	var off uint32
	for i, it := range items {
		if uint64(off)+uint64(len(it.text)) > 1<<32-1 {
			dz.abort()
			return errors.New("the articles are larger than 4 GB")
		}
		idx.WriteString(it.word)
		idx.WriteByte(0)
		var p [8]byte
		binary.BigEndian.PutUint32(p[:], off)
		binary.BigEndian.PutUint32(p[4:], uint32(len(it.text)))
		idx.Write(p[:])
		if err := dz.write(it.text); err != nil {
			dz.abort()
			return err
		}
		off += uint32(len(it.text))
		number[it.word] = uint32(i)
	}
	if err := dz.close(); err != nil {
		return err
	}
	if err := os.WriteFile(base+".idx", idx.Bytes(), 0o644); err != nil {
		return err
	}

	type syn struct {
		word string
		n    uint32
	}
	var syns []syn
	seen := map[string]bool{}
	for _, s := range src {
		n, ok := number[strings.TrimSpace(s.Word)]
		if !ok {
			continue
		}
		for _, alt := range s.Syn {
			alt = strings.TrimSpace(alt)
			_, isWord := number[alt]
			key := fmt.Sprintf("%s\x00%d", alt, n)
			if alt == "" || alt == strings.TrimSpace(s.Word) || (isWord && !info.SynOfWords) || len(alt) >= maxWord || seen[key] {
				continue
			}
			seen[key] = true
			syns = append(syns, syn{alt, n})
		}
	}
	_ = os.Remove(base + ".syn")
	if len(syns) > 0 {
		sort.SliceStable(syns, func(i, j int) bool { return Compare(syns[i].word, syns[j].word) < 0 })
		var b bytes.Buffer
		for _, s := range syns {
			b.WriteString(s.word)
			b.WriteByte(0)
			var p [4]byte
			binary.BigEndian.PutUint32(p[:], s.n)
			b.Write(p[:])
		}
		if err := os.WriteFile(base+".syn", b.Bytes(), 0o644); err != nil {
			return err
		}
	}

	var ifo strings.Builder
	ifo.WriteString("StarDict's dict ifo file\nversion=2.4.2\n")
	fmt.Fprintf(&ifo, "bookname=%s\nwordcount=%d\n", oneLine(info.Name), len(items))
	if len(syns) > 0 {
		fmt.Fprintf(&ifo, "synwordcount=%d\n", len(syns))
	}
	fmt.Fprintf(&ifo, "idxfilesize=%d\n", idx.Len())
	if d := oneLine(info.Description); d != "" {
		fmt.Fprintf(&ifo, "description=%s\n", d)
	}
	ifo.WriteString("sametypesequence=m\n")
	return os.WriteFile(base+".ifo", []byte(ifo.String()), 0o644)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// dzWriter writes a dictzip file: gzip whose data is compressed in chunks
// that can be unpacked one by one, with a table of the chunk sizes in the
// header. The table is only known at the end, so the chunks are collected in
// a temporary file first.
type dzWriter struct {
	path  string
	tmp   *os.File
	w     *bufio.Writer
	buf   []byte
	sizes []uint16
	crc   uint32
	total uint32
}

func newDzWriter(path string) (*dzWriter, error) {
	tmp, err := os.Create(path + ".part")
	if err != nil {
		return nil, err
	}
	return &dzWriter{path: path, tmp: tmp, w: bufio.NewWriterSize(tmp, 1<<20)}, nil
}

func (z *dzWriter) abort() {
	z.tmp.Close()
	os.Remove(z.path + ".part")
}

func (z *dzWriter) write(p []byte) error {
	z.crc = crc32.Update(z.crc, crc32.IEEETable, p)
	z.total += uint32(len(p))
	z.buf = append(z.buf, p...)
	for len(z.buf) >= dzChunk {
		if err := z.flush(z.buf[:dzChunk]); err != nil {
			return err
		}
		z.buf = z.buf[dzChunk:]
	}
	return nil
}

// flush compresses one chunk with a compressor of its own, so that nothing
// in it refers to the chunk before, and leaves the stream open.
func (z *dzWriter) flush(chunk []byte) error {
	var b bytes.Buffer
	fw, err := flate.NewWriter(&b, flate.BestCompression)
	if err != nil {
		return err
	}
	if _, err := fw.Write(chunk); err != nil {
		return err
	}
	if err := fw.Flush(); err != nil {
		return err
	}
	if b.Len() > 0xffff {
		return errors.New("a chunk does not fit the dictzip table")
	}
	z.sizes = append(z.sizes, uint16(b.Len()))
	_, err = z.w.Write(b.Bytes())
	return err
}

func (z *dzWriter) close() error {
	if len(z.buf) > 0 {
		if err := z.flush(z.buf); err != nil {
			z.abort()
			return err
		}
	}
	if len(z.sizes) > (0xffff-10)/2 {
		z.abort()
		return errors.New("too many chunks for one dictzip file")
	}
	z.w.Write([]byte{0x01, 0x00, 0x00, 0xff, 0xff}) // the final, empty block
	var tail [8]byte
	binary.LittleEndian.PutUint32(tail[:], z.crc)
	binary.LittleEndian.PutUint32(tail[4:], z.total)
	z.w.Write(tail[:])
	if err := z.w.Flush(); err != nil {
		z.abort()
		return err
	}
	if err := z.tmp.Close(); err != nil {
		os.Remove(z.path + ".part")
		return err
	}
	defer os.Remove(z.path + ".part")

	body, err := os.ReadFile(z.path + ".part")
	if err != nil {
		return err
	}
	n := len(z.sizes)
	var head bytes.Buffer
	head.Write([]byte{0x1f, 0x8b, 8, 4, 0, 0, 0, 0, 2, 0xff}) // FEXTRA; no time, unknown system
	var u [2]byte
	put := func(v int) {
		binary.LittleEndian.PutUint16(u[:], uint16(v))
		head.Write(u[:])
	}
	put(10 + 2*n) // XLEN
	head.WriteString("RA")
	put(6 + 2*n)
	put(1)       // version
	put(dzChunk) // chunk length
	put(n)
	for _, s := range z.sizes {
		put(int(s))
	}
	out, err := os.Create(z.path)
	if err != nil {
		return err
	}
	if _, err := out.Write(head.Bytes()); err == nil {
		_, err = out.Write(body)
		if err != nil {
			out.Close()
			return err
		}
	} else {
		out.Close()
		return err
	}
	return out.Close()
}
