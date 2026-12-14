package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Rect is a rectangle in normalized page coordinates (0..1).
type Rect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// Annotation is one highlight, note, bookmark or (in aggregated lists) one
// handwritten page.
type Annotation struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"` // highlight | note | bookmark | ink
	Page      int    `json:"page"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	Text      string `json:"text,omitempty"`
	Note      string `json:"note,omitempty"`
	Start     int    `json:"start,omitempty"`
	End       int    `json:"end,omitempty"`
	Rects     []Rect `json:"rects,omitempty"`
	Segment   int    `json:"segment,omitempty"`
	Label     string `json:"label,omitempty"`

	// Filled in aggregated lists only.
	StrokeCount int    `json:"strokeCount,omitempty"`
	BookID      string `json:"bookId,omitempty"`
	BookTitle   string `json:"bookTitle,omitempty"`
	BookAuthor  string `json:"bookAuthor,omitempty"`
	BookType    string `json:"bookType,omitempty"`
}

// ExportFormats lists the supported notes export formats.
var ExportFormats = []string{"txt", "md", "json"}

// KindLabel is the Chinese label of an annotation kind.
func KindLabel(kind string) string {
	switch kind {
	case "highlight":
		return "高亮"
	case "note":
		return "笔记"
	case "bookmark":
		return "书签"
	case "ink":
		return "手写标注"
	}
	return kind
}

// FormatTime renders an ISO timestamp as local "YYYY-MM-DD HH:MM".
func FormatTime(iso string) string {
	if iso == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339Nano, iso)
	if err != nil {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

// BookGroup is the annotations of one book, in page order.
type BookGroup struct {
	BookID, Title, Author, Type string
	Items                       []Annotation
}

var kindOrder = map[string]int{"highlight": 0, "note": 1, "ink": 2, "bookmark": 3}

// GroupByBook groups a flat annotation list by book, keeping page order.
func GroupByBook(items []Annotation) []BookGroup {
	idx := map[string]int{}
	var groups []BookGroup
	for _, it := range items {
		i, ok := idx[it.BookID]
		if !ok {
			g := BookGroup{BookID: it.BookID, Title: it.BookTitle, Author: it.BookAuthor, Type: it.BookType}
			if g.Title == "" {
				g.Title = "未命名"
			}
			if g.Type == "" {
				g.Type = "book"
			}
			groups = append(groups, g)
			i = len(groups) - 1
			idx[it.BookID] = i
		}
		groups[i].Items = append(groups[i].Items, it)
	}
	for gi := range groups {
		it := groups[gi].Items
		sort.SliceStable(it, func(a, b int) bool {
			if it[a].Page != it[b].Page {
				return it[a].Page < it[b].Page
			}
			if kindOrder[it[a].Kind] != kindOrder[it[b].Kind] {
				return kindOrder[it[a].Kind] < kindOrder[it[b].Kind]
			}
			return it[a].CreatedAt < it[b].CreatedAt
		})
	}
	sort.SliceStable(groups, func(a, b int) bool { return groups[a].Title < groups[b].Title })
	return groups
}

type jsonCounts struct {
	Highlight int `json:"highlight"`
	Note      int `json:"note"`
	Bookmark  int `json:"bookmark"`
	Ink       int `json:"ink"`
}
type jsonHighlight struct {
	ID        string `json:"id"`
	Page      int    `json:"page"`
	Text      string `json:"text"`
	Note      string `json:"note"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}
type jsonNote struct {
	ID        string `json:"id"`
	Page      int    `json:"page"`
	Note      string `json:"note"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}
type jsonInk struct {
	Page        int    `json:"page"`
	StrokeCount int    `json:"strokeCount"`
	Text        string `json:"text,omitempty"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}
type jsonBookmark struct {
	ID        string `json:"id"`
	Page      int    `json:"page"`
	Segment   int    `json:"segment"`
	Label     string `json:"label"`
	CreatedAt string `json:"createdAt"`
}
type jsonBook struct {
	BookID      string          `json:"bookId"`
	Title       string          `json:"title"`
	Author      string          `json:"author"`
	Type        string          `json:"type"`
	Counts      jsonCounts      `json:"counts"`
	Highlights  []jsonHighlight `json:"highlights"`
	Notes       []jsonNote      `json:"notes"`
	Handwriting []jsonInk       `json:"handwriting"`
	Bookmarks   []jsonBookmark  `json:"bookmarks"`
}
type jsonDoc struct {
	Format      string     `json:"format"`
	Version     int        `json:"version"`
	GeneratedAt string     `json:"generatedAt"`
	Books       []jsonBook `json:"books"`
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func toJSON(groups []BookGroup, generatedAt string) string {
	doc := jsonDoc{Format: "readeros-notes", Version: 1, GeneratedAt: generatedAt, Books: []jsonBook{}}
	for _, g := range groups {
		b := jsonBook{BookID: g.BookID, Title: g.Title, Author: g.Author, Type: g.Type,
			Highlights: []jsonHighlight{}, Notes: []jsonNote{}, Handwriting: []jsonInk{}, Bookmarks: []jsonBookmark{}}
		for _, i := range g.Items {
			switch i.Kind {
			case "highlight":
				b.Counts.Highlight++
				b.Highlights = append(b.Highlights, jsonHighlight{i.ID, i.Page, i.Text, i.Note, i.CreatedAt, orStr(i.UpdatedAt, i.CreatedAt)})
			case "note":
				b.Counts.Note++
				b.Notes = append(b.Notes, jsonNote{i.ID, i.Page, i.Note, i.CreatedAt, orStr(i.UpdatedAt, i.CreatedAt)})
			case "ink":
				b.Counts.Ink++
				b.Handwriting = append(b.Handwriting, jsonInk{i.Page, i.StrokeCount, i.Note, i.CreatedAt, orStr(i.UpdatedAt, i.CreatedAt)})
			case "bookmark":
				b.Counts.Bookmark++
				b.Bookmarks = append(b.Bookmarks, jsonBookmark{i.ID, i.Page, i.Segment, i.Label, i.CreatedAt})
			}
		}
		doc.Books = append(doc.Books, b)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(doc)
	return buf.String()
}

func typeName(t string) string { return TypeLabel(t) }

func toTXT(groups []BookGroup, generatedAt string) string {
	out := []string{"ReaderOS 笔记导出", "导出时间：" + FormatTime(generatedAt), ""}
	if len(groups) == 0 {
		out = append(out, "（没有任何标注）")
	}
	for _, g := range groups {
		out = append(out, "========================================", "书名："+g.Title)
		if g.Author != "" {
			out = append(out, "作者："+g.Author)
		}
		out = append(out, "类型："+typeName(g.Type), "========================================")
		for _, it := range g.Items {
			out = append(out, "", fmt.Sprintf("[%s] 第 %d 页", KindLabel(it.Kind), it.Page))
			switch it.Kind {
			case "highlight":
				out = append(out, "高亮内容："+it.Text)
				if it.Note != "" {
					out = append(out, "用户笔记："+it.Note)
				}
			case "note":
				out = append(out, "用户笔记："+it.Note)
			case "ink":
				out = append(out, fmt.Sprintf("手写标注所在页：第 %d 页（%d 笔）", it.Page, it.StrokeCount))
				if it.Note != "" {
					out = append(out, "用户笔记："+it.Note)
				}
			case "bookmark":
				out = append(out, "书签信息："+orStr(it.Label, fmt.Sprintf("第 %d 页", it.Page)))
			}
			out = append(out, "创建时间："+FormatTime(it.CreatedAt))
		}
		out = append(out, "")
	}
	return strings.Join(out, "\n") + "\n"
}

var (
	newlines  = regexp.MustCompile(`\r?\n`)
	blankRuns = regexp.MustCompile(`\n{3,}`)
)

func mdEscape(s string) string { return newlines.ReplaceAllString(s, " ") }

func toMD(groups []BookGroup, generatedAt string) string {
	out := []string{"# ReaderOS 笔记导出", "", "导出时间：" + FormatTime(generatedAt), ""}
	if len(groups) == 0 {
		out = append(out, "（没有任何标注）")
	}
	for _, g := range groups {
		out = append(out, "## "+g.Title, "")
		var meta []string
		if g.Author != "" {
			meta = append(meta, "作者："+g.Author)
		}
		meta = append(meta, "类型："+typeName(g.Type))
		out = append(out, strings.Join(meta, " · "), "")
		for _, it := range g.Items {
			switch it.Kind {
			case "highlight":
				out = append(out, fmt.Sprintf("### 高亮 · 第 %d 页", it.Page), "", "> "+mdEscape(it.Text), "")
				if it.Note != "" {
					out = append(out, "**笔记：** "+mdEscape(it.Note), "")
				}
			case "note":
				out = append(out, fmt.Sprintf("### 笔记 · 第 %d 页", it.Page), "", mdEscape(it.Note), "")
			case "ink":
				out = append(out, fmt.Sprintf("### 手写标注 · 第 %d 页", it.Page), "", fmt.Sprintf("手写标注所在页：第 %d 页（%d 笔）", it.Page, it.StrokeCount), "")
				if it.Note != "" {
					out = append(out, "**笔记：** "+mdEscape(it.Note), "")
				}
			case "bookmark":
				out = append(out, fmt.Sprintf("### 书签 · 第 %d 页", it.Page), "", "书签信息："+mdEscape(orStr(it.Label, fmt.Sprintf("第 %d 页", it.Page))), "")
			}
			out = append(out, "*创建时间："+FormatTime(it.CreatedAt)+"*", "")
		}
	}
	return blankRuns.ReplaceAllString(strings.Join(out, "\n"), "\n\n") + "\n"
}

// ExportNotes renders a flat annotation list as TXT, Markdown or JSON.
func ExportNotes(items []Annotation, format, generatedAt string) (content, ext string, err error) {
	groups := GroupByBook(items)
	switch format {
	case "json":
		return toJSON(groups, generatedAt), "json", nil
	case "md":
		return toMD(groups, generatedAt), "md", nil
	case "txt":
		return toTXT(groups, generatedAt), "txt", nil
	}
	return "", "", fmt.Errorf("unsupported export format: %s", format)
}

// FirstNonEmpty returns a unless it is empty.
func FirstNonEmpty(a, b string) string { return orStr(a, b) }
