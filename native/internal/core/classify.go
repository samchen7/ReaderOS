package core

import (
	"regexp"
	"strings"
	"sync"
)

// Content types. The folder a file lies in decides its type: nothing is
// guessed from the file name.
const (
	TypeBook     = "book"
	TypeScore    = "score"
	TypeCopybook = "copybook"
	TypeGo       = "go"      // game records of Go (weiqi): SGF files, and PDFs about the game
	TypeDrawing  = "drawing" // drawings (素描) to look at and copy: pictures, and books of them as PDFs
	// KindCover is not a content type: a picture in the gallery folder.
	KindCover = "cover"
	// KindFolderPicture is not a content type either: the picture of the
	// folder it lies in (see IsFolderPictureName).
	KindFolderPicture = "folder-picture"
	// KindVault and KindLockedPicture are the files of a locked folder of
	// the gallery: the file that makes the folder a locked one, and a
	// picture that only the password of the folder opens.
	KindVault         = "vault"
	KindLockedPicture = "locked-picture"
)

// The files of a locked folder of the gallery (see the vault package, which
// writes and reads them).
const (
	VaultFile        = "vault.json"
	LockedPictureExt = ".rosp"
)

// The folders inside the Books folder that the user sorts files into on a
// computer. The first name of each list is the one ReaderOS creates; the
// others are accepted too (the case of the letters does not matter, and a
// number that only puts the folder in its place is not part of the name:
// "02_钢琴谱" is "钢琴谱", see FolderLabel).
//
// BookFolders is different: books lie anywhere outside the other folders,
// so ReaderOS makes no folder for them. A folder of one of these names is
// the shelf of the books when the user keeps one next to the others; the
// folders inside it are the sections.
var (
	ScoreFolders    = []string{"Scores", "钢琴谱", "乐谱", "琴谱", "曲谱"}
	CopybookFolders = []string{"Copybooks", "字帖"}
	GoFolders       = []string{"Go", "围棋", "棋谱", "Weiqi"}
	DrawingFolders  = []string{"Drawings", "素描", "Drawing", "Sketches"}
	CoverFolders    = []string{"Gallery", "图库", "Covers", "封面", "Pictures", "图片"}
	BookFolders     = []string{"书架", "书籍", "图书", "阅读", "Shelf", "Reading"}
)

// orderPrefix is the number in front of a folder name that only keeps the
// folders in the order the user wants: "01_", "3-", "12.", "2、".
var orderPrefix = regexp.MustCompile(`^[0-9]{1,3}[_.\-、]+\s*(\S.*)$`)

// FolderLabel is the name of a folder as it is shown and compared: without
// the number that puts it in order, and with spaces for underscores.
func FolderLabel(name string) string {
	labelMu.Lock()
	label, ok := labels[name]
	labelMu.Unlock()
	if ok {
		return label
	}
	label = name
	if m := orderPrefix.FindStringSubmatch(name); m != nil {
		label = m[1]
	}
	label = strings.Join(strings.Fields(strings.ReplaceAll(label, "_", " ")), " ")
	labelMu.Lock()
	if len(labels) >= maxLabels {
		clear(labels) // a bound, not an eviction policy: folder names are few
	}
	labels[name] = label
	labelMu.Unlock()
	return label
}

// labels remembers FolderLabel: listing a folder classifies every file of
// the library, and each classification asks for the label of its top folder
// several times. The regular expression is slow on the device.
var (
	labelMu sync.Mutex
	labels  = map[string]string{}
)

const maxLabels = 8192

// FolderLess is the order of two folders of one place: those with a number
// in front by their numbers (2 before 10), then the others by name.
func FolderLess(a, b string) bool {
	na, oka := orderNumber(a)
	nb, okb := orderNumber(b)
	switch {
	case oka != okb:
		return oka
	case oka && na != nb:
		return na < nb
	}
	return a < b
}

func orderNumber(name string) (int, bool) {
	if orderPrefix.FindStringSubmatch(name) == nil {
		return 0, false
	}
	n := 0
	for i := 0; i < len(name) && name[i] >= '0' && name[i] <= '9'; i++ {
		n = n*10 + int(name[i]-'0')
	}
	return n, true
}

// fileOrder is the number in front of a file name that only gives the file
// its place among the files of its folder: "03_红楼梦.pdf". Only an
// underscore counts, so that "3-4 定式" and "10.5 练习" keep their names.
var fileOrder = regexp.MustCompile(`^([0-9]{1,3})_(\S.*)$`)

// fileOrderOf takes the name of a file apart: the number that gives it its
// place (ok false without one) and the name without that number and without
// the extension.
func fileOrderOf(name string) (n int, rest string, ok bool) {
	base := BaseName(name)
	m := fileOrder.FindStringSubmatch(base)
	if m == nil {
		return 0, base, false
	}
	for _, c := range m[1] {
		n = n*10 + int(c-'0')
	}
	return n, m[2], true
}

// FileLabel is the name of a file as a list shows it: without the number
// that puts it in order, without its extension, and with spaces for
// underscores.
func FileLabel(name string) string {
	_, rest, _ := fileOrderOf(name)
	return strings.Join(strings.Fields(strings.ReplaceAll(rest, "_", " ")), " ")
}

// FileNameLabel is FileLabel with the number left in: what a version that
// did not know the numbers of files showed, and gave a game as its title.
func FileNameLabel(name string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(BaseName(name), "_", " ")), " ")
}

// FileLess is the order of two files of one folder: those with a number in
// front by their numbers (2 before 10), then the others by name.
func FileLess(a, b string) bool {
	na, _, oka := fileOrderOf(a)
	nb, _, okb := fileOrderOf(b)
	switch {
	case oka != okb:
		return oka
	case oka && na != nb:
		return na < nb
	}
	return a < b
}

var tempSuffixes = []string{".part", ".tmp", ".temp", ".crdownload", ".download", ".partial", ".swp", ".filepart"}

// junkName is true for files no scanner should look at: macOS forks,
// temporary and in-flight files.
func junkName(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "~") {
		return true
	}
	lower := strings.ToLower(name)
	if lower == "thumbs.db" || lower == "desktop.ini" {
		return true
	}
	for _, s := range tempSuffixes {
		if strings.HasSuffix(lower, s) {
			return true
		}
	}
	return false
}

// IsImageName reports whether the name ends like a picture ReaderOS can show.
func IsImageName(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".png") || strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg")
}

// IsFolderPictureName reports whether a file is the picture of the folder it
// lies in: a picture named 封面, cover or folder ("封面.jpg"). The shelves
// show it on the folder, as a book shows its cover; it is not a book, a
// copybook or a picture of the gallery itself.
func IsFolderPictureName(name string) bool {
	if !IsImageName(name) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(name[:strings.LastIndex(name, ".")])) {
	case "封面", "cover", "folder":
		return true
	}
	return false
}

func isPDFName(name string) bool { return strings.HasSuffix(strings.ToLower(name), ".pdf") }

// IsSGFName reports whether the name ends like a game record (SGF).
func IsSGFName(name string) bool { return strings.HasSuffix(strings.ToLower(name), ".sgf") }

// ShouldIgnore is true for files the content scanner must skip wherever they
// lie: junk, and anything that is neither a PDF, a picture nor a game record.
func ShouldIgnore(name string) bool {
	return junkName(name) || !(isPDFName(name) || IsImageName(name) || IsSGFName(name))
}

// InFolder reports whether name is one of the names of a sorting folder.
func InFolder(list []string, name string) bool {
	label := FolderLabel(name)
	for _, f := range list {
		if strings.EqualFold(f, name) || strings.EqualFold(f, label) {
			return true
		}
	}
	return false
}

// Classify says what a file is, from its path inside the Books folder:
// TypeBook, TypeScore, TypeCopybook, TypeGo, TypeDrawing, KindCover, KindFolderPicture
// (a picture named 封面, cover or folder, in any folder but the gallery),
// KindVault and KindLockedPicture (the files of a locked folder of the
// gallery), or "" for a file that is not content (junk, or a kind of file
// its folder does not take).
//
//	Scores/…        PDF             piano score
//	Copybooks/…     PDF, PNG, JPG   copybook
//	Go/…            SGF, PDF        game record of Go, or a book about the game
//	Drawings/…      PNG, JPG, PDF   drawing, or a book of drawings
//	Gallery/…       PNG, JPG        picture of the gallery (covers are chosen from it)
//	Gallery/x/…     vault.json      makes x a locked folder; its pictures are *.rosp
//	anywhere else   PDF             book
//
// The folders are known by any of their names, with or without a number in
// front ("04_围棋/…" is "Go/…").
func Classify(relPath string) string {
	p := strings.ReplaceAll(relPath, `\`, "/")
	name := p[strings.LastIndex(p, "/")+1:]
	if junkName(name) {
		return ""
	}
	top := ""
	if i := strings.Index(p, "/"); i >= 0 {
		top = p[:i]
	}
	pdf, img := isPDFName(name), IsImageName(name)
	switch {
	case img && top != "" && !InFolder(CoverFolders, top) && IsFolderPictureName(name):
		return KindFolderPicture
	case InFolder(CoverFolders, top):
		if img {
			return KindCover
		}
		if strings.Count(p, "/") >= 2 { // a folder inside the gallery, not the gallery itself
			switch lower := strings.ToLower(name); {
			case lower == VaultFile:
				return KindVault
			case strings.HasSuffix(lower, LockedPictureExt):
				return KindLockedPicture
			}
		}
	case InFolder(CopybookFolders, top):
		if pdf || img {
			return TypeCopybook
		}
	case InFolder(DrawingFolders, top):
		if pdf || img {
			return TypeDrawing
		}
	case InFolder(ScoreFolders, top):
		if pdf {
			return TypeScore
		}
	case InFolder(GoFolders, top):
		if pdf || IsSGFName(name) {
			return TypeGo
		}
	default:
		if pdf {
			return TypeBook
		}
	}
	return ""
}

var (
	fileExt   = regexp.MustCompile(`(?i)\.(pdf|png|jpe?g|sgf)$`)
	bracketed = regexp.MustCompile(`^[\[【(（]([^\]】)）]{1,40})[\]】)）]\s*(.+)$`)
	dashSplit = regexp.MustCompile(`\s+[-–—]\s+`)
	typeTag   = regexp.MustCompile(`(?i)^(钢琴谱|琴谱|乐谱|曲谱|五线谱|字帖|piano score|piano scores|piano|score|scores|sheet music|copybook|pdf|扫描版|影印版)$`)
	spaces    = regexp.MustCompile(`\s+`)
)

// BaseName is a file name without its extension.
func BaseName(fileName string) string {
	return strings.TrimSpace(fileExt.ReplaceAllString(fileName, ""))
}

// ParseTitleAuthor derives a display title and author from a file name.
// Supported conventions: "Title - Author.pdf" and "[Author] Title.pdf";
// underscores are treated as spaces. A number that only puts the file in
// order ("03_Title - Author.pdf") is no part of the title.
func ParseTitleAuthor(fileName string) (title, author string) {
	_, base, _ := fileOrderOf(fileName)
	if m := bracketed.FindStringSubmatch(base); m != nil {
		author = strings.TrimSpace(m[1])
		base = strings.TrimSpace(m[2])
	} else {
		var parts, kept []string
		for _, p := range dashSplit.Split(base, -1) {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
				if !typeTag.MatchString(p) {
					kept = append(kept, p)
				}
			}
		}
		useful := kept
		if len(useful) == 0 {
			useful = parts
		}
		if len(useful) >= 2 {
			author = useful[len(useful)-1]
			base = strings.Join(useful[:len(useful)-1], " - ")
		} else if len(useful) == 1 {
			base = useful[0]
		}
	}
	title = strings.TrimSpace(spaces.ReplaceAllString(strings.ReplaceAll(base, "_", " "), " "))
	if title == "" {
		title = fileName
	}
	return title, author
}

// TypeLabel is the Chinese label of a content type.
func TypeLabel(t string) string {
	switch t {
	case TypeScore:
		return "琴谱"
	case TypeCopybook:
		return "字帖"
	case TypeGo:
		return "棋谱"
	case TypeDrawing:
		return "素描"
	}
	return "书籍"
}

// IsPictureType reports whether a type is looked at as pictures (copybooks
// and drawings): no text, no notes, shown by the view that enlarges and
// moves a page (the copybook view of the interface).
func IsPictureType(t string) bool { return t == TypeCopybook || t == TypeDrawing }

// IsPictureBook reports whether a file of type t is looked at as a picture
// (the copybook view) rather than read as a book: every copybook, and the
// pictures (PNG, JPG) of 素描. A PDF in 素描 is a book of drawings and is
// read page by page like any book.
func IsPictureBook(t, file string) bool {
	return t == TypeCopybook || (t == TypeDrawing && IsImageName(file))
}
