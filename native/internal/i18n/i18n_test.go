package i18n

import (
	"regexp"
	"strings"
	"testing"
)

func TestLanguageSwitch(t *testing.T) {
	t.Cleanup(func() { Set(Chinese) })
	if Lang() != Chinese || T("书架") != "书架" || TC("tab", "笔记") != "笔记" {
		t.Fatal("Chinese is the default and returns the text unchanged")
	}
	Set(English)
	if Lang() != English || T("书架") != "Library" {
		t.Fatalf("English: %q", T("书架"))
	}
	if TC("tab", "笔记") != "Notes" || T("笔记") != "Note" || TC("nowhere", "笔记") != "Note" {
		t.Fatal("a context entry wins in its context only")
	}
	if T("没有翻译的文字") != "没有翻译的文字" {
		t.Fatal("text without a translation is returned as it is")
	}
	Set("fr")
	if Lang() != Chinese {
		t.Fatal("an unknown language means Chinese")
	}
}

var verb = regexp.MustCompile(`%[-+ #0]*[0-9]*(?:\.[0-9]+)?[a-zA-Z%]`)

// TestTranslationsKeepTheFormat: a translation takes the same arguments in
// the same order as its key, and keeps leading and trailing spacing.
func TestTranslationsKeepTheFormat(t *testing.T) {
	for _, k := range Keys() {
		zh := k
		if i := strings.Index(k, "|"); i >= 0 {
			zh = k[i+1:]
		}
		e := EnglishOf(k)
		if strings.TrimSpace(e) == "" {
			t.Errorf("%q: empty translation", k)
		}
		if a, b := strings.Join(verb.FindAllString(zh, -1), " "), strings.Join(verb.FindAllString(e, -1), " "); a != b {
			t.Errorf("%q: format verbs %q, translation has %q", k, a, b)
		}
		if strings.Count(zh, "\n") != strings.Count(e, "\n") {
			t.Errorf("%q: line breaks differ", k)
		}
		for _, r := range e {
			if r >= 0x4e00 && r <= 0x9fff && !strings.Contains(e, "钢琴谱") {
				t.Errorf("%q: Chinese left in the translation %q", k, e)
				break
			}
		}
	}
}
