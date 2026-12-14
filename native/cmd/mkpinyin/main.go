// mkpinyin turns the pinyin table of third_party/src into the compact table
// the on-screen keyboard embeds (internal/pinyin/table.txt.gz).
//
//	cd native && go run ./cmd/mkpinyin
//
// One line per code: the code, then its candidates in the order of the
// source (most used first), separated by spaces. Candidates with a character
// the interface font cannot draw are left out.
package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"readeros/internal/gfx"
)

func main() {
	src, out := "../third_party/src/rime-pinyin-simp-koreader/zh_pinyin_data.lua", "internal/pinyin/table.txt.gz"
	if len(os.Args) > 2 {
		src, out = os.Args[1], os.Args[2]
	}
	data, err := os.ReadFile(src)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	entry := regexp.MustCompile(`([a-z]+)=\{([^}]*)\}`)
	quoted := regexp.MustCompile(`"([^"]*)"`)
	var lines []string
	kept, dropped := 0, 0
	for _, m := range entry.FindAllSubmatch(data, -1) {
		var cands []string
		seen := map[string]bool{}
		for _, q := range quoted.FindAllSubmatch(m[2], -1) {
			s := string(q[1])
			ok := s != "" && !seen[s] && !strings.ContainsAny(s, " \n")
			for _, r := range s {
				ok = ok && gfx.HasGlyph(r)
			}
			if !ok {
				dropped++
				continue
			}
			seen[s] = true
			cands = append(cands, s)
		}
		if len(cands) > 0 {
			kept += len(cands)
			lines = append(lines, string(m[1])+" "+strings.Join(cands, " "))
		}
	}
	sort.Strings(lines)
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	_, _ = zw.Write([]byte(strings.Join(lines, "\n") + "\n"))
	_ = zw.Close()
	if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("%s: %d codes, %d candidates (%d left out), %d bytes\n", out, len(lines), kept, dropped, buf.Len())
}
