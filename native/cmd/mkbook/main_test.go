package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeEPUB(t *testing.T, files map[string]string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "book.epub")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for n, body := range files {
		w, _ := z.Create(n)
		_, _ = w.Write([]byte(body))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	return name
}

const testOPF = `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0">
 <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
  <dc:title>  The
   Lamp </dc:title><dc:creator>A. Writer</dc:creator><dc:language>en</dc:language>
 </metadata>
 <manifest>
  <item id="c2" href="text/two.xhtml" media-type="application/xhtml+xml"/>
  <item id="c1" href="text/one%20a.xhtml" media-type="application/xhtml+xml"/>
  <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml"/>
  <item id="pic" href="img/lamp.png" media-type="image/png"/>
  <item id="css" href="style.css" media-type="text/css"/>
 </manifest>
 <spine><itemref idref="c1"/><itemref idref="nav" linear="no"/><itemref idref="c2"/><itemref idref="gone"/></spine>
</package>`

func TestReadEPUB(t *testing.T) {
	name := writeEPUB(t, map[string]string{
		"mimetype":               "application/epub+zip",
		"META-INF/container.xml": `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`,
		"OEBPS/content.opf":      testOPF,
		"OEBPS/text/one a.xhtml": `<?xml version="1.0"?><html><head><title>x</title><link href="../style.css" rel="stylesheet"/><style>p{color:red}</style></head>
<body class="b"><h2 class="t" style="font-size:40px"><a id="ch1"/>Chapter One</h2><p style="margin:9em">It was <i>dark</i>. <a href="two.xhtml#ch2">Next</a> <a href="http://example.com/x">out</a></p>
<img src="../img/lamp.png" width="900" alt="lamp"/><img src="http://example.com/track.png"/><script>alert(1)</script></body></html>`,
		"OEBPS/text/two.xhtml": `<html><body><h2 id="ch2">Chapter Two</h2><p>The end.</p></body></html>`,
		"OEBPS/nav.xhtml":      `<html><body><p>Contents</p></body></html>`,
		"OEBPS/img/lamp.png":   "\x89PNG\r\n\x1a\n....",
		"OEBPS/style.css":      "p{color:red}",
	})
	dir := t.TempDir()
	b, err := readEPUB(name, dir)
	if err != nil {
		t.Fatal(err)
	}
	if b.Title != "The Lamp" || b.Author != "A. Writer" || b.Language != "en" || len(b.Chapters) != 2 {
		t.Fatalf("book: %q %q %q, %d chapters", b.Title, b.Author, b.Language, len(b.Chapters))
	}
	one := b.Chapters[0]
	for _, want := range []string{`<a id="ch1"></a>Chapter One`, `<i>dark</i>`, `href="#ch2"`, `href="#"`, `src="OEBPS/img/lamp.png"`, `src=""`} {
		if !strings.Contains(one, want) {
			t.Errorf("chapter one lacks %s:\n%s", want, one)
		}
	}
	for _, not := range []string{"style=", "class=", "alert", "color:red", "example.com", "width=", "stylesheet"} {
		if strings.Contains(one, not) {
			t.Errorf("chapter one still has %s:\n%s", not, one)
		}
	}
	if !strings.Contains(b.Chapters[1], "The end.") {
		t.Errorf("the chapters are in the order of the spine: %q", b.Chapters[1])
	}
	if _, err := os.Stat(filepath.Join(dir, "OEBPS", "img", "lamp.png")); err != nil {
		t.Errorf("the picture was not unpacked: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "OEBPS", "style.css")); err == nil {
		t.Error("only pictures are unpacked")
	}
	page := b.HTML(10.5)
	for _, want := range []string{`<html lang="en">`, "<title>The Lamp</title>", "size: 4.213in 5.6in", "font-size: 10.50pt", "hyphens: manual", `<section class="mkbook-file">`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if strings.Contains(page, "%!") {
		t.Error("the style sheet was not filled in")
	}
}

func TestNotAnEPUB(t *testing.T) {
	plain := filepath.Join(t.TempDir(), "x.epub")
	_ = os.WriteFile(plain, []byte("hello"), 0o644)
	if _, err := readEPUB(plain, t.TempDir()); err == nil {
		t.Error("a text file is not an EPUB")
	}
	empty := writeEPUB(t, map[string]string{"mimetype": "application/epub+zip"})
	if _, err := readEPUB(empty, t.TempDir()); err == nil {
		t.Error("an EPUB without contents")
	}
	locked := writeEPUB(t, map[string]string{"META-INF/encryption.xml": "<x/>", "META-INF/rights.xml": "<x/>", "META-INF/container.xml": "<container/>"})
	if _, err := readEPUB(locked, t.TempDir()); err == nil || !strings.Contains(err.Error(), "protected") {
		t.Errorf("a protected book: %v", err)
	}
}
