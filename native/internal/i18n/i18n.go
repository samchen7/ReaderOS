// Package i18n holds the interface language of the process and the English
// translations. The interface is written in Chinese: the Chinese text is the
// key, and T returns it unchanged unless the language is English.
package i18n

import "sync/atomic"

// Languages.
const (
	Chinese = "zh"
	English = "en"
)

var english atomic.Bool

// Set selects the interface language; anything but English is Chinese.
func Set(lang string) { english.Store(lang == English) }

// Lang returns the interface language.
func Lang() string {
	if english.Load() {
		return English
	}
	return Chinese
}

// T translates a piece of interface text. Text without a translation is
// returned as it is.
func T(zh string) string {
	if !english.Load() {
		return zh
	}
	if s, ok := en[zh]; ok {
		return s
	}
	return zh
}

// TC is T for a word that needs another translation in one place: as a tab
// ("tab") or as one of a row of choices ("list"), where English wants the
// plural. Without an entry for the context it falls back to T.
func TC(context, zh string) string {
	if !english.Load() {
		return zh
	}
	if s, ok := en[context+"|"+zh]; ok {
		return s
	}
	return T(zh)
}

// Has reports whether there is an English text for the key ("context|text"
// for TC).
func Has(key string) bool { _, ok := en[key]; return ok }

// Keys returns every key of the English table (tests).
func Keys() []string {
	out := make([]string, 0, len(en))
	for k := range en {
		out = append(out, k)
	}
	return out
}

// English returns the English text of a key, "" without one (tests).
func EnglishOf(key string) string { return en[key] }
