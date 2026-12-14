package library

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"readeros/internal/core"
)

// InkNote is one handwritten note of a page: the strokes of one writing
// session and, when the user typed some, the text that belongs to them.
//
// In ink.json a page keeps all its strokes in one list, as the versions
// before notes did, and each note says how many of them are its own (N), in
// order. An older version therefore still shows the handwriting, and what it
// changes is read back sensibly (see split).
type InkNote struct {
	ID        string   `json:"id"`
	N         int      `json:"n"`
	Text      string   `json:"text,omitempty"`
	CreatedAt string   `json:"createdAt"`
	UpdatedAt string   `json:"updatedAt"`
	Strokes   []Stroke `json:"-"`
}

// NewInkNoteID returns an id for a note the interface is about to create.
func NewInkNoteID() string { return newID("k") }

// InkAnnotationID is the id an ink note has in the lists of annotations;
// "ink-<page>" alone names all handwriting of a page.
func InkAnnotationID(page int, noteID string) string {
	return "ink-" + strconv.Itoa(page) + "-" + noteID
}

// parseInkID splits "ink-<page>" or "ink-<page>-<note>".
func parseInkID(annID string) (page int, noteID string, ok bool) {
	rest, found := strings.CutPrefix(annID, "ink-")
	if !found {
		return 0, "", false
	}
	p, note, _ := strings.Cut(rest, "-")
	page, err := strconv.Atoi(p)
	return page, note, err == nil && page > 0
}

// split returns the notes of a page with their strokes. Strokes that no note
// owns (a page written by a version without notes, or strokes such a version
// added) form one more note; a note that lost strokes keeps what is left.
func (pg *InkPage) split() []InkNote {
	out := make([]InkNote, 0, len(pg.Notes)+1)
	used := map[string]bool{}
	at := 0
	for _, n := range pg.Notes {
		k := min(max(0, n.N), len(pg.Strokes)-at)
		n.Strokes, n.N = pg.Strokes[at:at+k:at+k], k
		at += k
		if (k == 0 && n.Text == "") || n.ID == "" || used[n.ID] {
			continue
		}
		used[n.ID] = true
		out = append(out, n)
	}
	if at < len(pg.Strokes) {
		id := "old"
		for i := 2; used[id]; i++ {
			id = fmt.Sprintf("old%d", i)
		}
		rest := pg.Strokes[at:len(pg.Strokes):len(pg.Strokes)]
		out = append(out, InkNote{ID: id, N: len(rest), Strokes: rest, CreatedAt: pg.CreatedAt, UpdatedAt: pg.UpdatedAt})
	}
	return out
}

func cleanStrokes(strokes []Stroke, room int) []Stroke {
	var clean []Stroke
	for _, s := range strokes {
		if len(clean) >= room {
			break
		}
		if len(s.Pts) == 0 {
			continue
		}
		if len(s.Pts) > 4000 {
			s.Pts = s.Pts[:4000]
		}
		c := Stroke{W: s.W, Pts: make([][2]float64, len(s.Pts))}
		if !(c.W >= 0.0005) {
			c.W = 0.003
		}
		c.W = min(0.02, c.W)
		for j, p := range s.Pts {
			c.Pts[j] = [2]float64{round5(p[0]), round5(p[1])}
		}
		clean = append(clean, c)
	}
	return clean
}

// maxPageStrokes bounds the handwriting of one page.
const maxPageStrokes = 2000

// SetInkNotes replaces the handwritten notes of a page. A note without
// strokes and without text is dropped; a page without notes is removed. The
// PDF is never modified.
func (l *Library) SetInkNotes(id string, page int, notes []InkNote) error {
	l.mu.Lock()
	b, err := l.book(id)
	if err != nil {
		l.mu.Unlock()
		return err
	}
	if page < 1 || page > b.PageCount {
		l.mu.Unlock()
		return userErr("页码超出范围")
	}
	doc := l.inkLocked(id)
	key := strconv.Itoa(page)
	now := nowISO()
	before := map[string]InkNote{}
	created := now
	if old := doc.Pages[key]; old != nil {
		for _, n := range old.split() {
			before[n.ID] = n
		}
		if old.CreatedAt != "" {
			created = old.CreatedAt
		}
	}
	pg := &InkPage{CreatedAt: created, UpdatedAt: now}
	seen := map[string]bool{}
	for _, n := range notes {
		n.Strokes = cleanStrokes(n.Strokes, maxPageStrokes-len(pg.Strokes))
		n.Text = clip(strings.TrimSpace(n.Text), 4000)
		if len(n.Strokes) == 0 && n.Text == "" {
			continue
		}
		if n.ID == "" || seen[n.ID] || strings.ContainsAny(n.ID, "-/ ") {
			n.ID = NewInkNoteID()
		}
		seen[n.ID] = true
		n.N = len(n.Strokes)
		if old, ok := before[n.ID]; ok {
			n.CreatedAt, n.UpdatedAt = old.CreatedAt, old.UpdatedAt
			if old.Text != n.Text || !reflect.DeepEqual(old.Strokes, n.Strokes) {
				n.UpdatedAt = now
			}
		} else {
			n.CreatedAt, n.UpdatedAt = now, now
		}
		pg.Strokes = append(pg.Strokes, n.Strokes...)
		n.Strokes = nil
		pg.Notes = append(pg.Notes, n)
	}
	if len(pg.Notes) == 0 {
		delete(doc.Pages, key)
	} else {
		doc.Pages[key] = pg
	}
	err = l.opt.Data.WriteJSON("books/"+id+"/ink.json", &doc)
	l.mu.Unlock()
	l.changed("annotations")
	return err
}

// SetInk replaces all handwriting of a page with one note (none: the page is
// cleared).
func (l *Library) SetInk(id string, page int, strokes []Stroke) error {
	if len(strokes) == 0 {
		return l.SetInkNotes(id, page, nil)
	}
	return l.SetInkNotes(id, page, []InkNote{{ID: "old", Strokes: strokes}})
}

// BookInk returns the handwritten notes of a book, by page, oldest first.
func (l *Library) BookInk(id string) map[int][]InkNote {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[int][]InkNote{}
	for k, pg := range l.inkLocked(id).Pages {
		if p, err := strconv.Atoi(k); err == nil {
			if notes := pg.split(); len(notes) > 0 {
				out[p] = notes
			}
		}
	}
	return out
}

// editInkNote changes or removes one note of a page (remove: text == nil).
func (l *Library) editInkNote(id string, page int, noteID string, text *string) error {
	notes := l.BookInk(id)[page]
	kept := notes[:0:0]
	found := false
	for _, n := range notes {
		if n.ID != noteID {
			kept = append(kept, n)
			continue
		}
		found = true
		if text != nil {
			n.Text = *text
			kept = append(kept, n)
		}
	}
	if !found {
		return userErr("找不到这条标注")
	}
	return l.SetInkNotes(id, page, kept)
}

// inkAnnotations lists the ink notes of a book the way the lists of
// annotations show them.
func inkAnnotations(doc inkDoc) []core.Annotation {
	var out []core.Annotation
	for k, pg := range doc.Pages {
		p, err := strconv.Atoi(k)
		if err != nil {
			continue
		}
		for _, n := range pg.split() {
			out = append(out, core.Annotation{ID: InkAnnotationID(p, n.ID), Kind: "ink", Page: p, StrokeCount: len(n.Strokes), Note: n.Text, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt})
		}
	}
	return out
}
