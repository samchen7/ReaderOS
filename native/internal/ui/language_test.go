package ui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"readeros/internal/core"
	"readeros/internal/i18n"
	"readeros/internal/library"
)

func hasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// TestEveryInterfaceTextHasAnEnglishVersion reads the sources that put text
// on the screen. A Chinese string literal has to go through T or TC and have
// an entry in the English table; the few that are translated where they are
// used (tab names, rows of choices, cover styles) need their entry too. A
// new text without a translation fails here, not on the device.
func TestEveryInterfaceTextHasAnEnglishVersion(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	files = append(files, "../library/library.go", "../svc/run.go")
	// Text that is not interface text of the running application.
	skip := map[string]bool{
		"中文": true, // the name of the language, shown in that language
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		var stack []ast.Node
		ast.Inspect(f, func(n ast.Node) bool {
			if n == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			stack = append(stack, n)
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil || !hasHan(text) || skip[text] {
				return true
			}
			where := fset.Position(lit.Pos()).String()
			fn, context := "", ""
			if call, ok := stack[len(stack)-2].(*ast.CallExpr); ok {
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					fn = fun.Name
				case *ast.SelectorExpr:
					fn = fun.Sel.Name
				}
				if fn == "TC" && len(call.Args) == 2 && call.Args[1] == n {
					if c, ok := call.Args[0].(*ast.BasicLit); ok {
						context, _ = strconv.Unquote(c.Value)
					}
				}
			}
			switch {
			case fn == "T" || fn == "userErr":
				if !i18n.Has(text) {
					t.Errorf("%s: no English text for %q", where, text)
				}
			case fn == "TC" && context != "":
				if !i18n.Has(context+"|"+text) && !i18n.Has(text) {
					t.Errorf("%s: no English text for %q (%s)", where, text, context)
				}
			default: // translated where it is used: as a tab, in a row of choices, or as a plain word
				if !i18n.Has("tab|"+text) && !i18n.Has("list|"+text) && !i18n.Has(text) {
					t.Errorf("%s: %q does not go through T and has no English text", where, text)
				} else if !i18n.Has("tab|"+text) && !i18n.Has("list|"+text) && !strings.Contains(path, "library.go") {
					t.Errorf("%s: %q must go through T(...)", where, text)
				}
			}
			return true
		})
	}
	// words that come from other packages and are translated by the interface
	for _, w := range append([]string{core.TypeLabel("book"), core.TypeLabel("score"), core.KindLabel("highlight"), core.KindLabel("note"),
		core.KindLabel("bookmark"), core.KindLabel("ink")}, library.CoverStyles...) {
		if !i18n.Has(w) {
			t.Errorf("no English text for %q", w)
		}
	}
}

// TestLanguageSwitch: the button in the settings switches every screen to
// English and back, the choice is saved, and no label outgrows its button.
func TestLanguageSwitch(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.Chinese) })
	h := newHarness(t, hopts{})
	h.tap("tab:settings")
	h.want(i18n.Lang() == i18n.Chinese && h.app.settings.Language == i18n.Chinese, "Chinese is the default: %+v", h.app.settings)
	from := len(h.disp.Updates())
	h.tap("display:language")
	h.want(i18n.Lang() == i18n.English && h.app.settings.Language == i18n.English, "switch to English: %+v", h.app.settings)
	ups := h.disp.Updates()[from:]
	h.want(len(ups) >= 1 && ups[len(ups)-1].Mode == 0, "a new language repaints the whole panel with a full refresh: %v", h.modes(from))
	h.shot("settings-en")

	// every tab draws in English; the hit ids do not depend on the language
	for _, tab := range []string{"tab:library", "tab:search", "tab:notes", "tab:settings"} {
		h.tap(tab)
		h.shot("en-" + strings.TrimPrefix(tab, "tab:"))
	}
	h.tap("tab:library")
	h.tap("category:score")
	h.tap("category:book")
	h.openBook("Lighthouse")
	h.key(1) // next page
	h.leaveReader()
	h.want(h.state().Toast == "" && h.app.Metrics.Recovered == 0, "reading in English: %+v", h.state())

	// the language survives a restart
	h.stop()
	h2 := newHarness(t, hopts{dir: h.dir})
	h2.want(i18n.Lang() == i18n.English && h2.app.settings.Language == i18n.English, "language not restored: %+v", h2.app.settings)
	h2.tap("tab:settings")
	h2.tap("display:language")
	h2.want(i18n.Lang() == i18n.Chinese && h2.app.settings.Language == i18n.Chinese, "back to Chinese: %+v", h2.app.settings)
}
