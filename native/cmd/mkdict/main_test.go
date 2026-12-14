package main

import (
	"strings"
	"testing"
)

func TestPinyin(t *testing.T) {
	for in, want := range map[string]string{
		"xue2 xi2": "xué xí", "lu:4": "lǜ", "nu:3 ren2": "nǚ rén", "hao3": "hǎo", "gou3": "gǒu", "gui4": "guì", "liu2": "liú",
		"de5": "de", "A1 Q": "Ā Q", "Zhong1 guo2": "Zhōng guó", "r5": "r", "xx5": "xx", "lu:e4": "lüè", "E2": "É",
	} {
		if got := Pinyin(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestReaders(t *testing.T) {
	src, err := readCEDICT(strings.NewReader("# comment\n學習 学习 [xue2 xi2] /to learn/to study/\n光 光 [guang1] /light/ray (CL:道[dao4])/\n"))
	if err != nil || len(src) != 2 {
		t.Fatalf("cedict: %v %v", src, err)
	}
	if src[0].Word != "学习" || src[0].Text != "xué xí\nto learn; to study" || len(src[0].Syn) != 1 || src[0].Syn[0] != "學習" {
		t.Errorf("cedict entry: %+v", src[0])
	}
	if src[1].Text != "guāng\nlight; ray (CL:道[dào])" || len(src[1].Syn) != 0 {
		t.Errorf("cedict entry: %+v", src[1])
	}
	csv := "word,phonetic,definition,translation,pos,collins,oxford,tag,bnc,frq,exchange,detail,audio\n" +
		"go,gәu,to move,\"vi. 去, 走\\nn. 围棋\",,5,1,zk gk,100,90,p:went/d:gone/i:going/3:goes/0:go,,\n" +
		"zzyzx,,,n. 地名,,,,,,,,,\n" +
		"empty,,,,,,,,,,,,\n"
	src, err = readECDICT(strings.NewReader(csv), false)
	if err != nil || len(src) != 2 {
		t.Fatalf("ecdict: %v %v", src, err)
	}
	if src[0].Text != "[gәu]\nvi. 去, 走\nn. 围棋" || strings.Join(src[0].Syn, ",") != "went,gone,going,goes" {
		t.Errorf("ecdict entry: %+v", src[0])
	}
	if src, _ = readECDICT(strings.NewReader(csv), true); len(src) != 1 {
		t.Errorf("ecdict common: %+v", src)
	}
	src, err = readTSV(strings.NewReader("# c\nlamp\tn. 灯\\n例：a lamp\tlamps|Lamp\nbad line\n"))
	if err != nil || len(src) != 1 || src[0].Text != "n. 灯\n例：a lamp" || len(src[0].Syn) != 2 {
		t.Errorf("tsv: %+v %v", src, err)
	}
}
