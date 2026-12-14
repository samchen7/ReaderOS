package pinyin

import "testing"

func TestCandidates(t *testing.T) {
	first := func(code string) Candidate {
		c := Candidates(code, 50)
		if len(c) == 0 {
			t.Fatalf("%s: no candidates", code)
		}
		return c[0]
	}
	if c := first("ni"); c.Text != "你" || c.Used != 2 {
		t.Fatalf("ni: %+v", c)
	}
	if c := first("shijie"); c.Text != "世界" || c.Used != 6 {
		t.Fatalf("shijie: %+v", c)
	}
	// no word for the whole run: its beginning is offered, the rest stays
	if c := first("nihao"); c.Text != "你" || c.Used != 2 {
		t.Fatalf("nihao: %+v", c)
	}
	if c := first("hao"); c.Text != "好" {
		t.Fatalf("hao: %+v", c)
	}
	// a word and the single characters of its beginning are both there
	seen := map[string]int{}
	for _, c := range Candidates("weiqi", 200) {
		seen[c.Text] = c.Used
	}
	if seen["围棋"] != 5 || seen["为"] != 3 {
		t.Fatalf("weiqi: %v", seen)
	}
	if c := Candidates("zzzz", 10); len(c) != 0 {
		t.Fatalf("zzzz: %+v", c)
	}
	if c := Candidates("shi", 5); len(c) != 5 {
		t.Fatalf("limit: %d", len(c))
	}
	if c := Candidates("", 5); len(c) != 0 {
		t.Fatalf("empty: %+v", c)
	}
}

func BenchmarkCandidates(b *testing.B) {
	for i := 0; i < b.N; i++ {
		Candidates("zhongguoren", 120)
	}
}
