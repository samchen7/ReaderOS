// mkbook turns an EPUB into a PDF that is typeset for the screen of the
// device. ReaderOS reads PDF; an EPUB is converted on the computer, once,
// and the device has nothing to lay out.
//
//	mkbook [-out DIR] [-font-size 10.5] BOOK.epub ...
//
// The chapters of the EPUB are joined into one HTML page with a style sheet
// of its own (the style of the book is not used: every converted book looks
// the same), and a Chromium browser prints that page into a PDF whose pages
// have the size and the proportions of the screen, so a page fills it at the
// size it was set in. The browser runs without a window, with a profile of
// its own, and loads nothing from the network.
package main

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// The page: the screen of the device is 1264 x 1680 dots at 300 to the inch.
const (
	pageW = "4.213in"
	pageH = "5.6in"
)

func main() {
	out := flag.String("out", "", "folder for the PDFs (default: next to each EPUB)")
	size := flag.Float64("font-size", 10.5, "size of the text in points; a page is shown at its real size")
	chrome := flag.String("chrome", "", "the Chromium browser to print with (default: the installed Google Chrome, Chromium or Edge)")
	keep := flag.Bool("keep-html", false, "keep the joined HTML page next to the PDF")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: mkbook [-out DIR] [-font-size PT] BOOK.epub ...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	browser, err := findBrowser(*chrome)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkbook:", err)
		os.Exit(1)
	}
	failed := false
	for _, in := range flag.Args() {
		dir := *out
		if dir == "" {
			dir = filepath.Dir(in)
		}
		pdf := filepath.Join(dir, strings.TrimSuffix(filepath.Base(in), filepath.Ext(in))+".pdf")
		if err := convert(browser, in, pdf, *size, *keep); err != nil {
			fmt.Fprintf(os.Stderr, "mkbook: %s: %v\n", in, err)
			failed = true
			continue
		}
		fmt.Println(pdf)
	}
	if failed {
		os.Exit(1)
	}
}

func findBrowser(given string) (string, error) {
	if given != "" {
		return given, nil
	}
	for _, p := range []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
	} {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", errors.New("no Chromium browser found (Google Chrome, Chromium or Edge): name one with -chrome")
}

func convert(browser, in, pdf string, size float64, keep bool) error {
	work, err := os.MkdirTemp("", "mkbook-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	book, err := readEPUB(in, filepath.Join(work, "book"))
	if err != nil {
		return err
	}
	page := filepath.Join(work, "book", "mkbook.html")
	if err := os.WriteFile(page, []byte(book.HTML(size)), 0o644); err != nil {
		return err
	}
	if keep {
		_ = os.WriteFile(strings.TrimSuffix(pdf, ".pdf")+".html", []byte(book.HTML(size)), 0o644)
	}
	if err := os.MkdirAll(filepath.Dir(pdf), 0o755); err != nil {
		return err
	}
	tmp := pdf + ".part"
	cmd := exec.Command(browser,
		"--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
		"--disable-extensions", "--disable-background-networking", "--disable-sync", "--disable-component-update",
		"--host-resolver-rules=MAP * ~NOTFOUND", // nothing is fetched: the book is on the disk
		"--user-data-dir="+filepath.Join(work, "profile"),
		"--no-pdf-header-footer", "--print-to-pdf="+tmp,
		(&url.URL{Scheme: "file", Path: page}).String())
	if msg, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("the browser failed: %v\n%s", err, msg)
	}
	if fi, err := os.Stat(tmp); err != nil || fi.Size() == 0 {
		return errors.New("the browser wrote no PDF")
	}
	return os.Rename(tmp, pdf)
}

// ---- EPUB ---------------------------------------------------------------------

// Book is what mkbook takes from an EPUB.
type Book struct {
	Title, Author, Language string
	Chapters                []string // the inside of <body> of each file of the spine
}

type container struct {
	Rootfiles []struct {
		Path string `xml:"full-path,attr"`
	} `xml:"rootfiles>rootfile"`
}

type opf struct {
	Title    string `xml:"metadata>title"`
	Creator  string `xml:"metadata>creator"`
	Language string `xml:"metadata>language"`
	Items    []struct {
		ID   string `xml:"id,attr"`
		Href string `xml:"href,attr"`
		Type string `xml:"media-type,attr"`
	} `xml:"manifest>item"`
	Spine []struct {
		IDRef  string `xml:"idref,attr"`
		Linear string `xml:"linear,attr"`
	} `xml:"spine>itemref"`
}

const maxEntry = 64 << 20 // no file of a book is larger

// readEPUB reads the book and unpacks its pictures below dir, where the
// joined page finds them under the paths the chapters name.
func readEPUB(file, dir string) (*Book, error) {
	z, err := zip.OpenReader(file)
	if err != nil {
		return nil, fmt.Errorf("not an EPUB: %v", err)
	}
	defer z.Close()
	files := map[string]*zip.File{}
	for _, f := range z.File {
		files[path.Clean(f.Name)] = f
	}
	read := func(name string) ([]byte, error) {
		f := files[path.Clean(name)]
		if f == nil {
			return nil, fmt.Errorf("%s is missing in the EPUB", name)
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return io.ReadAll(io.LimitReader(r, maxEntry))
	}
	if _, enc := files["META-INF/encryption.xml"]; enc {
		if _, rights := files["META-INF/rights.xml"]; rights {
			return nil, errors.New("the book is copy protected")
		}
	}
	var c container
	data, err := read("META-INF/container.xml")
	if err != nil {
		return nil, err
	}
	if err := xml.Unmarshal(data, &c); err != nil || len(c.Rootfiles) == 0 {
		return nil, errors.New("the EPUB does not name its contents")
	}
	root := c.Rootfiles[0].Path
	data, err = read(root)
	if err != nil {
		return nil, err
	}
	var o opf
	if err := xml.Unmarshal(data, &o); err != nil {
		return nil, fmt.Errorf("cannot read %s: %v", root, err)
	}
	base := path.Dir(root)
	href := map[string]string{}
	for _, it := range o.Items {
		p, err := url.PathUnescape(it.Href)
		if err != nil {
			p = it.Href
		}
		p = path.Join(base, p)
		href[it.ID] = p
		if strings.HasPrefix(it.Type, "image/") {
			if err := unpack(files[p], filepath.Join(dir, filepath.FromSlash(p))); err != nil {
				return nil, err
			}
		}
	}
	b := &Book{Title: clean(o.Title), Author: clean(o.Creator), Language: clean(o.Language)}
	if b.Language == "" {
		b.Language = "en"
	}
	for _, it := range o.Spine {
		p := href[it.IDRef]
		if p == "" || it.Linear == "no" {
			continue
		}
		data, err := read(p)
		if err != nil {
			return nil, err
		}
		if body := chapter(string(data), path.Dir(p)); strings.TrimSpace(body) != "" {
			b.Chapters = append(b.Chapters, body)
		}
	}
	if len(b.Chapters) == 0 {
		return nil, errors.New("the EPUB has no text")
	}
	return b, nil
}

func unpack(f *zip.File, to string) error {
	if f == nil {
		return nil // named, but not there: the book is printed without it
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	w, err := os.Create(to)
	if err != nil {
		return err
	}
	defer w.Close()
	_, err = io.Copy(w, io.LimitReader(r, maxEntry))
	return err
}

func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

var (
	bodyRe     = regexp.MustCompile(`(?is)<body[^>]*>(.*)</body>`)
	dropRe     = regexp.MustCompile(`(?is)<(script|style)\b.*?</(script|style)>|<link\b[^>]*>|<meta\b[^>]*>|<\?xml[^>]*\?>|<!--.*?-->`)
	styleRe    = regexp.MustCompile(`(?is)\s(style|class|bgcolor|width|height|align|face|color|size)\s*=\s*("[^"]*"|'[^']*')`)
	selfRe     = regexp.MustCompile(`(?is)<(a|span|div|p|i|b|em|strong|h[1-6]|td|th|tr|li|section|blockquote|sup|sub|small|cite|u)\b([^<>]*?)/>`)
	srcRe      = regexp.MustCompile(`(?is)(<(?:img|image)\b[^>]*?\s(?:src|xlink:href|href)\s*=\s*)("[^"]*"|'[^']*')`)
	hrefRe     = regexp.MustCompile(`(?is)(<a\b[^>]*?\shref\s*=\s*)("[^"]*"|'[^']*')`)
	coverImgRe = regexp.MustCompile(`(?is)^\s*(<(div|p|span|svg|section|figure)\b[^>]*>\s*)*<(img|image)\b[^>]*>\s*(</(div|p|span|svg|section|figure)>\s*)*$`)
)

// chapter is the text of one file of the book as it goes into the joined
// page: what its <body> holds, without the looks the book gives it, with
// the pictures under their paths from the root of the EPUB.
func chapter(doc, dir string) string {
	m := bodyRe.FindStringSubmatch(doc)
	if m == nil {
		return ""
	}
	s := dropRe.ReplaceAllString(m[1], "")
	s = selfRe.ReplaceAllString(s, "<$1$2></$1>") // <a id="x"/> is not closed in HTML
	s = styleRe.ReplaceAllString(s, "")
	s = srcRe.ReplaceAllStringFunc(s, func(tag string) string {
		p := srcRe.FindStringSubmatch(tag)
		ref := html.UnescapeString(strings.Trim(p[2], `"'`))
		if u, err := url.Parse(ref); err != nil || u.Scheme != "" || u.Host != "" {
			return p[1] + `""` // nothing from outside the book
		} else {
			return p[1] + `"` + html.EscapeString((&url.URL{Path: path.Join(dir, u.Path)}).String()) + `"`
		}
	})
	// links: inside the book they lead to the place of that name in the
	// joined page; the others lead nowhere on a device without a browser
	s = hrefRe.ReplaceAllStringFunc(s, func(tag string) string {
		p := hrefRe.FindStringSubmatch(tag)
		ref := html.UnescapeString(strings.Trim(p[2], `"'`))
		if i := strings.LastIndex(ref, "#"); i >= 0 && !strings.Contains(ref, "://") {
			return p[1] + `"` + html.EscapeString(ref[i:]) + `"`
		}
		return p[1] + `"#"`
	})
	if coverImgRe.MatchString(s) {
		return `<div class="mkbook-picture">` + s + `</div>`
	}
	return s
}

// HTML is the joined page.
func (b *Book) HTML(size float64) string {
	var w strings.Builder
	fmt.Fprintf(&w, "<!DOCTYPE html>\n<html lang=%q>\n<head>\n<meta charset=\"utf-8\">\n<title>%s</title>\n", b.Language, html.EscapeString(b.Title))
	if b.Author != "" {
		fmt.Fprintf(&w, "<meta name=\"author\" content=%q>\n", b.Author)
	}
	fmt.Fprintf(&w, "<style>\n"+css+"</style>\n</head>\n<body>\n", pageW, pageH, size)
	for _, c := range b.Chapters {
		w.WriteString("<section class=\"mkbook-file\">\n")
		w.WriteString(c)
		w.WriteString("\n</section>\n")
	}
	w.WriteString("</body>\n</html>\n")
	return w.String()
}

// The page is shown at its real size on a screen of 300 dots to the inch:
// a serif face with sturdy strokes, lines of about 50 letters, small margins
// (the frame of the device is the margin). The lines are justified, but no
// word is split at the end of a line: every word can be selected, looked up
// in the dictionary and found by the search as it is.
const css = `@page { size: %s %s; margin: 0.24in 0.2in 0.26in; }
html { font-family: Charter, "Bitstream Charter", "Iowan Old Style", Georgia, "Songti SC", serif; font-size: %.2fpt; line-height: 1.36; }
body { margin: 0; color: #000; background: #fff; text-rendering: optimizeLegibility; font-kerning: normal; }
section.mkbook-file { break-before: page; }
section.mkbook-file:first-child { break-before: auto; }
p { margin: 0; text-indent: 1.3em; text-align: justify; hyphens: manual; -webkit-hyphens: manual; orphans: 2; widows: 2; }
h1, h2, h3, h4, h5, h6 { font-weight: bold; text-align: center; line-height: 1.25; margin: 1.6em 0 0.9em; break-after: avoid; hyphens: none; }
h1 { font-size: 1.5em; } h2 { font-size: 1.25em; } h3 { font-size: 1.1em; } h4, h5, h6 { font-size: 1em; }
h1 + p, h2 + p, h3 + p, h4 + p, hr + p, blockquote + p { text-indent: 0; }
blockquote { margin: 0.7em 1.3em; }
pre { font-family: inherit; white-space: pre-wrap; margin: 0.7em 0 0.7em 1.3em; }
ul, ol { margin: 0.6em 0; padding-left: 1.6em; }
table { border-collapse: collapse; margin: 0.7em auto; font-size: 0.92em; }
td, th { padding: 0.1em 0.4em; vertical-align: top; text-align: left; }
hr { border: 0; border-top: 0.6pt solid #000; width: 30%%; margin: 1.2em auto; }
img, svg { max-width: 100%%; max-height: 4.9in; height: auto; display: block; margin: 0.6em auto; break-inside: avoid; }
.mkbook-picture { text-align: center; }
a { color: inherit; text-decoration: none; }
sup, sub { line-height: 0; font-size: 0.75em; }
`
