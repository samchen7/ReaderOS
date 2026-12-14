package library

import (
	"sort"
	"strings"
	"unicode/utf8"

	"readeros/internal/core"
)

// Sections are the user's own groups inside a type: composers for the piano
// scores, say. A book is in at most one. Two things put it there:
//
//   - a sub-folder: Scores/Chopin/x.pdf is in "Chopin" (for books, the
//     folder directly inside the Books folder);
//   - a choice made on the device, which wins over the folder.
//
// Sections are created, renamed and deleted on the device; that never moves
// or deletes a file.

// SectionInfo is one section of a type and how many books it holds.
type SectionInfo struct {
	Name  string
	Count int
}

const maxSectionName = 30

// cleanSection tidies a typed name; "" means it cannot be used.
func cleanSection(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	if strings.ContainsAny(name, "/\\") || utf8.RuneCountInString(name) > maxSectionName {
		return ""
	}
	return name
}

// folderSection is the section a file's place in the Books folder gives it:
// the folder inside the folder of its type (for books, the folder directly
// inside the Books folder, or inside the shelf of the books when there is
// one). The number that puts a folder in order is not part of the name.
func folderSection(file, typ string) string {
	parts := strings.Split(file, "/")
	if typ != core.TypeBook || core.InFolder(core.BookFolders, parts[0]) {
		parts = parts[1:] // parts[0] was the folder of the type
	}
	if len(parts) >= 2 {
		return clipSection(core.FolderLabel(parts[0]))
	}
	return ""
}

// folderOrder is what the sections that come from folders are sorted by: the
// name of the folder as it is on the storage, number included.
func folderOrder(file, typ string) string {
	parts := strings.Split(file, "/")
	if typ != core.TypeBook || core.InFolder(core.BookFolders, parts[0]) {
		parts = parts[1:]
	}
	if len(parts) >= 2 {
		return parts[0]
	}
	return ""
}

func clipSection(name string) string {
	if r := []rune(name); len(r) > maxSectionName {
		return string(r[:maxSectionName])
	}
	return name
}

func (l *Library) sectionLocked(b *Book) string {
	if b.SectionSet {
		return b.Section
	}
	return folderSection(b.File, b.Type)
}

func findSection(list []string, name string) int {
	for i, s := range list {
		if strings.EqualFold(s, name) {
			return i
		}
	}
	return -1
}

// Sections lists the sections of a type: those made on the device in the
// order they were made, then the ones that only come from folders.
func (l *Library) Sections(typ string) []SectionInfo {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sectionsLocked(typ)
}

func (l *Library) sectionsLocked(typ string) []SectionInfo {
	var out []SectionInfo
	at := func(name string) int {
		for i := range out {
			if strings.EqualFold(out[i].Name, name) {
				return i
			}
		}
		return -1
	}
	for _, s := range l.data.Sections[typ] {
		out = append(out, SectionInfo{Name: s})
	}
	made := len(out)
	order := map[string]string{} // section -> the first of its folders
	for _, b := range l.data.Books {
		if b.Missing || b.Type != typ {
			continue
		}
		s := l.sectionLocked(b)
		if s == "" {
			continue
		}
		i := at(s)
		if i < 0 {
			out = append(out, SectionInfo{Name: s})
			i = len(out) - 1
		}
		out[i].Count++
		if !b.SectionSet {
			key := strings.ToLower(out[i].Name)
			if o := folderOrder(b.File, b.Type); order[key] == "" || core.FolderLess(o, order[key]) {
				order[key] = o
			}
		}
	}
	rest := out[made:]
	sort.Slice(rest, func(i, j int) bool {
		a, b := order[strings.ToLower(rest[i].Name)], order[strings.ToLower(rest[j].Name)]
		if a != b {
			return core.FolderLess(a, b)
		}
		return rest[i].Name < rest[j].Name
	})
	return out
}

// AddSection makes an empty section.
func (l *Library) AddSection(typ, name string) error {
	name = cleanSection(name)
	if name == "" {
		return userErr("分组名称不能为空，也不能太长")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.sectionsLocked(typ) {
		if strings.EqualFold(s.Name, name) {
			return userErr("已经有这个分组")
		}
	}
	if l.data.Sections == nil {
		l.data.Sections = map[string][]string{}
	}
	l.data.Sections[typ] = append(l.data.Sections[typ], name)
	return l.saveLocked()
}

// RenameSection gives a section another name; its books stay in it.
func (l *Library) RenameSection(typ, old, name string) error {
	name = cleanSection(name)
	if name == "" {
		return userErr("分组名称不能为空，也不能太长")
	}
	l.mu.Lock()
	for _, s := range l.sectionsLocked(typ) {
		if strings.EqualFold(s.Name, name) && !strings.EqualFold(s.Name, old) {
			l.mu.Unlock()
			return userErr("已经有这个分组")
		}
	}
	l.moveBooksLocked(typ, old, name)
	if l.data.Sections == nil {
		l.data.Sections = map[string][]string{}
	}
	if i := findSection(l.data.Sections[typ], old); i >= 0 {
		l.data.Sections[typ][i] = name
	} else {
		l.data.Sections[typ] = append(l.data.Sections[typ], name)
	}
	err := l.saveLocked()
	l.mu.Unlock()
	l.changed("sections")
	return err
}

// DeleteSection removes a section. Its books are kept: they are in no
// section afterwards.
func (l *Library) DeleteSection(typ, name string) error {
	l.mu.Lock()
	l.moveBooksLocked(typ, name, "")
	if i := findSection(l.data.Sections[typ], name); i >= 0 {
		l.data.Sections[typ] = append(l.data.Sections[typ][:i], l.data.Sections[typ][i+1:]...)
	}
	err := l.saveLocked()
	l.mu.Unlock()
	l.changed("sections")
	return err
}

// moveBooksLocked puts every book of a section into another one ("" = none).
func (l *Library) moveBooksLocked(typ, from, to string) {
	for _, b := range l.data.Books {
		if b.Type == typ && strings.EqualFold(l.sectionLocked(b), from) {
			b.Section, b.SectionSet = to, true
		}
	}
}

// SetBookSection puts a book into a section of its type ("" = none). A name
// that is new becomes a section.
func (l *Library) SetBookSection(id, name string) error {
	if name != "" {
		if name = cleanSection(name); name == "" {
			return userErr("分组名称不能为空，也不能太长")
		}
	}
	l.mu.Lock()
	b, err := l.book(id)
	if err != nil {
		l.mu.Unlock()
		return err
	}
	if name != "" {
		known := false
		for _, s := range l.sectionsLocked(b.Type) {
			if strings.EqualFold(s.Name, name) {
				name, known = s.Name, true
			}
		}
		if !known {
			if l.data.Sections == nil {
				l.data.Sections = map[string][]string{}
			}
			l.data.Sections[b.Type] = append(l.data.Sections[b.Type], name)
		}
	}
	b.Section, b.SectionSet = name, true
	err = l.saveLocked()
	l.mu.Unlock()
	l.changed("sections")
	return err
}

// ClearBookSection takes back what the device was told about a book: it is
// shown where its file lies again.
func (l *Library) ClearBookSection(id string) error {
	l.mu.Lock()
	b, err := l.book(id)
	if err != nil {
		l.mu.Unlock()
		return err
	}
	b.Section, b.SectionSet = "", false
	err = l.saveLocked()
	l.mu.Unlock()
	l.changed("sections")
	return err
}

// DissolveSection ends a group that was made on the device: the books that
// were put into it are shown where their files lie again. Books that are in
// a folder of that name stay there.
func (l *Library) DissolveSection(typ, name string) error {
	l.mu.Lock()
	for _, b := range l.data.Books {
		if b.Type == typ && b.SectionSet && strings.EqualFold(b.Section, name) {
			b.Section, b.SectionSet = "", false
		}
	}
	if i := findSection(l.data.Sections[typ], name); i >= 0 {
		l.data.Sections[typ] = append(l.data.Sections[typ][:i], l.data.Sections[typ][i+1:]...)
	}
	err := l.saveLocked()
	l.mu.Unlock()
	l.changed("sections")
	return err
}
