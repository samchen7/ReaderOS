package dict

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeDemo(t *testing.T, dir, name string, src []Source) string {
	t.Helper()
	base := filepath.Join(dir, name)
	if err := Write(base, Info{Name: name, Description: "test"}, src); err != nil {
		t.Fatal(err)
	}
	return base
}

func TestWriteAndLookup(t *testing.T) {
	dir := t.TempDir()
	src := []Source{
		{Word: "run", Text: "[rʌn]\nv. 跑；运行", Syn: []string{"ran", "running", "runs"}},
		{Word: "Apple", Text: "n. 苹果公司"},
		{Word: "apple", Text: "n. 苹果"},
		{Word: "read", Text: "v. 读"},
		{Word: "reader", Text: "n. 读者"},
		{Word: "学习", Text: "xué xí\n从阅读、听讲、研究、实践中获得知识或技能。"},
		{Word: "学", Text: "xué\n学习。"},
	}
	// enough words for several index blocks and several dictzip chunks
	for i := 0; i < 3000; i++ {
		src = append(src, Source{Word: fmt.Sprintf("word%04d", i), Text: fmt.Sprintf("article %d %s", i, strings.Repeat("lorem ipsum ", 10+i%7))})
	}
	base := writeDemo(t, dir, "demo", src)
	d, err := OpenInfo(base + ".ifo")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d.Words != len(src) || d.Name != "demo" {
		t.Fatalf("info: %d words, name %q", d.Words, d.Name)
	}
	es, err := d.Lookup("apple")
	if err != nil || len(es) != 2 {
		t.Fatalf("apple: %v %v", es, err)
	}
	if es[0].Word != "Apple" || es[1].Text != "n. 苹果" {
		t.Errorf("apple entries: %+v", es)
	}
	for i := 0; i < 3000; i += 37 {
		w := fmt.Sprintf("word%04d", i)
		es, err := d.Lookup(w)
		if err != nil || len(es) != 1 || !strings.HasPrefix(es[0].Text, fmt.Sprintf("article %d lorem", i)) {
			t.Fatalf("%s: %v %v", w, es, err)
		}
	}
	if es, _ := d.Lookup("ran"); len(es) != 1 || es[0].Word != "run" {
		t.Errorf("synonym: %+v", es)
	}
	if es, _ := d.Lookup("nothing"); len(es) != 0 {
		t.Errorf("unexpected: %+v", es)
	}
	ws, err := d.Prefix("rea", 10)
	if err != nil || strings.Join(ws, ",") != "read,reader" {
		t.Errorf("prefix: %v %v", ws, err)
	}
	if ws, _ := d.Prefix("word00", 5); len(ws) != 5 || ws[0] != "word0000" {
		t.Errorf("prefix limit: %v", ws)
	}

	// the article file is a valid gzip file as a whole
	f, _ := os.Open(base + ".dict.dz")
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	all, err := io.ReadAll(zr)
	if err != nil || len(all) < 3*dzChunk {
		t.Fatalf("gzip: %d bytes, %v", len(all), err)
	}
}

func TestSetLookupForms(t *testing.T) {
	dir := t.TempDir()
	writeDemo(t, filepath.Join(dir), "en", []Source{
		{Word: "walk", Text: "v. 走"}, {Word: "study", Text: "v. 学习"}, {Word: "stop", Text: "v. 停"},
		{Word: "make", Text: "v. 做"}, {Word: "leaf", Text: "n. 叶"}, {Word: "happy", Text: "adj. 高兴"},
		{Word: "light", Text: "n. 光"}, {Word: "lighthouse", Text: "n. 灯塔"},
	})
	if err := os.MkdirAll(filepath.Join(dir, "zh"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeDemo(t, filepath.Join(dir, "zh"), "zh", []Source{{Word: "学习", Text: "xué xí"}, {Word: "学", Text: "xué"}, {Word: "光", Text: "guāng"}})
	// what macOS leaves next to a copied file must not count as a dictionary
	if err := os.WriteFile(filepath.Join(dir, "._en.ifo"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewSet(dir)
	if n := s.Names(); len(n) != 2 {
		t.Fatalf("names: %v (problems %v)", n, s.Problems())
	}
	for q, want := range map[string]string{
		"walked": "walk", "Walking,": "walk", "studies": "study", "stopped": "stop", "making": "make",
		"leaves": "leaf", "happily": "happy", "walk the dog": "walk", "“light”": "light",
		"学习了一个": "学习", "学校": "学", "光。": "光",
	} {
		r := s.Lookup(q)
		if !r.Found() || r.Word != want {
			t.Errorf("%q: found %q, want %q", q, r.Word, want)
		}
	}
	if r := s.Lookup("zzz"); r.Found() {
		t.Errorf("zzz: %+v", r)
	}
	if r := s.Lookup("  \n "); r.Found() || r.Query != "" {
		t.Errorf("empty: %+v", r)
	}
	if got := strings.Join(s.Suggest("li", 5), ","); got != "light,lighthouse" {
		t.Errorf("suggest: %s", got)
	}
	if got := strings.Join(s.Suggest("学", 5), ","); got != "学,学习" {
		t.Errorf("suggest zh: %s", got)
	}

	// a dictionary that is added later is found without a restart
	writeDemo(t, dir, "more", []Source{{Word: "zzz", Text: "sleep"}})
	if r := s.Lookup("zzz"); !r.Found() {
		t.Errorf("the new dictionary was not found: %v", s.Problems())
	}
}

func TestBrokenFiles(t *testing.T) {
	dir := t.TempDir()
	base := writeDemo(t, dir, "ok", []Source{{Word: "a", Text: "first"}, {Word: "b", Text: "second"}})
	if err := os.WriteFile(filepath.Join(dir, "bad.ifo"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "noidx.ifo"), []byte("StarDict's dict ifo file\nversion=2.4.2\nbookname=noidx\nwordcount=3\nidxfilesize=10\nsametypesequence=m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewSet(dir)
	if r := s.Lookup("b"); !r.Found() || r.Entries[0].Text != "second" {
		t.Fatalf("lookup next to broken files: %+v", r)
	}
	if p := strings.Join(s.Problems(), "\n"); !strings.Contains(p, "bad.ifo") || !strings.Contains(p, "noidx") {
		t.Errorf("problems: %s", p)
	}
	// a cut index is an error, not a crash
	raw, _ := os.ReadFile(base + ".idx")
	if err := os.WriteFile(base+".idx", raw[:len(raw)-3], 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := OpenInfo(base + ".ifo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Lookup("a"); err == nil {
		t.Error("a cut index was accepted")
	}
}

func TestArticleFields(t *testing.T) {
	if got := articleText([]byte("fə'nɛtɪk\x00meaning"), "tm"); got != "[fə'nɛtɪk]\nmeaning" {
		t.Errorf("tm: %q", got)
	}
	if got := articleText([]byte("<b>bold</b><br>second&nbsp;&amp; <i>more</i><style>x{}</style>"), "h"); got != "bold\nsecond & more" {
		t.Errorf("h: %q", got)
	}
	if got := articleText([]byte("mplain\x00hx<br/>y"), ""); got != "plain\nx\ny" {
		t.Errorf("typed: %q", got)
	}
	if got := articleText([]byte("line one\\nline two\r\n\n\n  three  "), "m"); got != "line one\nline two\nthree" {
		t.Errorf("tidy: %q", got)
	}
}

// A plain (uncompressed) article file and 64-bit offsets, as other tools
// write them.
func TestPlainDictAnd64Bit(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "plain")
	text := "alphabeta"
	var idx []byte
	put := func(word string, off, size int) {
		idx = append(idx, word...)
		idx = append(idx, 0, 0, 0, 0, 0, 0, 0, 0, byte(off), 0, 0, 0, byte(size))
	}
	put("a", 0, 5)
	put("b", 5, 4)
	os.WriteFile(base+".dict", []byte(text), 0o644)
	os.WriteFile(base+".idx", idx, 0o644)
	os.WriteFile(base+".ifo", []byte(fmt.Sprintf("StarDict's dict ifo file\nversion=3.0.0\nbookname=Plain\nwordcount=2\nidxfilesize=%d\nidxoffsetbits=64\nsametypesequence=m\n", len(idx))), 0o644)
	d, err := OpenInfo(base + ".ifo")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if es, err := d.Lookup("B"); err != nil || len(es) != 1 || es[0].Text != "beta" {
		t.Errorf("plain: %+v %v", es, err)
	}
}
