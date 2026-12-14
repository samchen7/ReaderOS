package core

import (
	"strings"
	"unicode"
)

// Fold lower-cases text rune by rune, so offsets stay aligned with the input.
func Fold(s string) []rune {
	r := []rune(s)
	for i, c := range r {
		r[i] = unicode.ToLower(c)
	}
	return r
}

// NormalizeQuery trims a query and collapses inner whitespace.
func NormalizeQuery(q string) string {
	return strings.Join(strings.Fields(q), " ")
}

// IndexRunes returns the first index of needle in hay at or after from, or -1.
func IndexRunes(hay, needle []rune, from int) int {
	if len(needle) == 0 {
		return -1
	}
	for i := from; i+len(needle) <= len(hay); i++ {
		if hay[i] != needle[0] {
			continue
		}
		j := 1
		for j < len(needle) && hay[i+j] == needle[j] {
			j++
		}
		if j == len(needle) {
			return i
		}
	}
	return -1
}

// FindAll returns up to limit match offsets (in runes) of needle in hay.
func FindAll(hay, needle []rune, limit int) []int {
	var hits []int
	from := 0
	for len(hits) < limit {
		i := IndexRunes(hay, needle, from)
		if i < 0 {
			break
		}
		hits = append(hits, i)
		from = i + len(needle)
	}
	return hits
}

// Snippet is a short excerpt around a match.
type Snippet struct{ Before, Match, After string }

// MakeSnippet builds an excerpt around text[index:index+length] (rune offsets).
func MakeSnippet(text []rune, index, length, radius int) Snippet {
	if radius <= 0 {
		radius = 36
	}
	if index < 0 {
		index = 0
	}
	if index > len(text) {
		index = len(text)
	}
	if index+length > len(text) {
		length = len(text) - index
	}
	start := index - radius
	if start < 0 {
		start = 0
	}
	end := index + length + radius
	if end > len(text) {
		end = len(text)
	}
	clean := func(r []rune) string { return spaces.ReplaceAllString(string(r), " ") }
	s := Snippet{Before: clean(text[start:index]), Match: clean(text[index : index+length]), After: clean(text[index+length : end])}
	if start > 0 {
		s.Before = "…" + s.Before
	}
	if end < len(text) {
		s.After += "…"
	}
	return s
}

// Contains reports whether text contains the already folded query.
func Contains(text string, folded []rune) bool {
	return len(folded) > 0 && IndexRunes(Fold(text), folded, 0) >= 0
}
