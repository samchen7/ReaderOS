package library

import (
	"path"
	"sort"
	"strings"

	"readeros/internal/core"
)

// A shelf can be looked at as the folders the user made on the computer:
// that is how a large collection is found on a small screen (a thousand game
// records are in folders by player, match and year, not in one row of
// covers). The list is made from the files, not from the books: a file that
// lies in two folders is in both lists, though it is one book with one
// reading position.
//
// A book can also be put into a group on the device (see sections.go). That
// moves no file: the book is then shown in that group, at the top of its
// shelf, and nowhere else. A group with the name of a folder of the shelf is
// that folder; any other group is shown like a folder for as long as it
// holds a book. The game records are shown by their folders only.

// FolderDir is a folder inside a folder of a shelf.
type FolderDir struct {
	Name  string // as on the storage: a part of the path
	Label string // as shown
	Count int    // files in it, at any depth
	// Picture names the picture of the folder (see FolderImage), "" when it
	// has none.
	Picture string
	// Made: a group made on the device, not a folder of the storage.
	Made bool
}

// FolderFile is a file in a folder of a shelf.
type FolderFile struct {
	ID    string // the book
	Name  string // the name of the file
	Label string // as shown
}

// Folder is what one folder of a shelf holds: folders first, each list in
// the order of the names on the storage. A number in front of a name
// ("2_中国古典", "03_红楼梦.pdf") gives the place and is not shown.
type Folder struct {
	Dirs  []FolderDir
	Files []FolderFile
	// Made: what is listed is a group made on the device.
	Made bool
}

// Folder lists the folder dir of the shelf of a type. dir is the path below
// the folder of the type, "" for the shelf itself ("吴清源/1_十番棋"). When
// the storage has more than one folder of the type, the shelf is all of
// them together.
func (l *Library) Folder(typ, dir string) Folder {
	l.mu.Lock()
	defer l.mu.Unlock()
	var want []string
	if dir = strings.Trim(dir, "/"); dir != "" {
		want = strings.Split(dir, "/")
	}
	var out Folder
	// below splits a path into the folders up to the shelf and what lies
	// below it
	below := func(rel string) (all, parts []string) {
		all = strings.Split(rel, "/")
		parts = all
		if typ != core.TypeBook || core.InFolder(core.BookFolders, parts[0]) {
			parts = parts[1:]
		}
		return all, parts
	}
	// the folders of the storage directly inside the shelf: by the name a
	// group would have, and by their own
	type top struct{ name, path string }
	groups, tops := map[string]top{}, map[string]top{}
	grouped := typ != core.TypeGo
	for rel, fe := range l.data.Files {
		if fe.ID == "" || l.data.Books[fe.ID] == nil || l.classOf(rel) != typ {
			continue
		}
		if all, parts := below(rel); len(parts) > 1 {
			t := top{parts[0], strings.Join(all[:len(all)-len(parts)+1], "/")}
			tops[parts[0]] = t
			groups[strings.ToLower(clipSection(core.FolderLabel(parts[0])))] = t
		}
	}
	dirs := map[string]int{}
	placed := map[string]bool{}
	for rel, fe := range l.data.Files {
		b := l.data.Books[fe.ID]
		if fe.ID == "" || b == nil || l.classOf(rel) != typ {
			continue
		}
		all, parts := below(rel)
		picture := ""
		if grouped && b.SectionSet {
			// put somewhere on the device: one place, whatever its files are
			if placed[fe.ID] {
				continue
			}
			placed[fe.ID] = true
			parts = []string{path.Base(b.File)}
			if b.Section != "" {
				name := b.Section
				t, ok := groups[strings.ToLower(name)]
				if !ok {
					t, ok = groups[strings.ToLower(clipSection(core.FolderLabel(name)))]
				}
				if ok {
					name, picture = t.name, l.folderPics[t.path]
				}
				parts = []string{name, parts[0]}
			}
		} else if len(parts) > len(want)+1 {
			// where the folder is inside the Books folder: its picture lies in it
			picture = l.folderPics[strings.Join(all[:len(all)-len(parts)+len(want)+1], "/")]
		}
		if len(parts) <= len(want) || !sameParts(parts[:len(want)], want) {
			continue
		}
		parts = parts[len(want):]
		if len(parts) > 1 {
			i, ok := dirs[parts[0]]
			if !ok {
				i = len(out.Dirs)
				dirs[parts[0]] = i
				d := FolderDir{Name: parts[0], Label: core.FolderLabel(parts[0])}
				if _, real := tops[parts[0]]; len(want) == 0 && !real {
					d.Made = true
				}
				out.Dirs = append(out.Dirs, d)
			}
			if out.Dirs[i].Picture == "" {
				out.Dirs[i].Picture = picture
			}
			out.Dirs[i].Count++
			continue
		}
		out.Files = append(out.Files, FolderFile{ID: fe.ID, Name: parts[0], Label: core.FileLabel(parts[0])})
	}
	if len(want) == 1 && len(out.Dirs)+len(out.Files) > 0 {
		_, real := tops[want[0]]
		out.Made = !real
	}
	sort.Slice(out.Dirs, func(i, j int) bool { return core.FolderLess(out.Dirs[i].Name, out.Dirs[j].Name) })
	sort.Slice(out.Files, func(i, j int) bool {
		if out.Files[i].Name != out.Files[j].Name {
			return core.FileLess(out.Files[i].Name, out.Files[j].Name)
		}
		return out.Files[i].ID < out.Files[j].ID
	})
	return out
}

func sameParts(a, b []string) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// classOf is core.Classify(rel), remembered: listing a folder looks at every
// file of the library, and on the device classifying thousands of paths
// again with every tap is what made browsing slow. l.mu is held.
func (l *Library) classOf(rel string) string {
	if t, ok := l.classes[rel]; ok {
		return t
	}
	if l.classes == nil || len(l.classes) > 4*len(l.data.Files)+1024 {
		l.classes = map[string]string{} // paths that are gone are dropped now and then
	}
	t := core.Classify(rel)
	l.classes[rel] = t
	return t
}
