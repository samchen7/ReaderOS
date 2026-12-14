package vault

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const testIter = 2000 // quick: the tests are not about how long a guess takes

func TestALockedFolderOpensWithItsPasswordOnly(t *testing.T) {
	if _, _, err := Create("short", testIter); err == nil {
		t.Fatal("a password of five characters was taken")
	}
	h, key, err := Create("correct horse", testIter)
	if err != nil || !h.Valid() {
		t.Fatalf("create: %+v %v", h, err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, HeaderName), h.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	read, err := ReadHeader(filepath.Join(dir, HeaderName))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := read.Open("correct horse"); err != nil || got != key {
		t.Fatalf("the right password: %v", err)
	}
	if _, err := read.Open("correct horsf"); !errors.Is(err, ErrPassword) {
		t.Fatalf("a wrong password: %v", err)
	}
	// another password opens the same folder, the old one no longer does
	again, err := read.WithPassword(key, "battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := again.Open("battery staple"); err != nil || got != key {
		t.Fatalf("the new password: %v", err)
	}
	if _, err := again.Open("correct horse"); !errors.Is(err, ErrPassword) {
		t.Fatalf("the old password after a change: %v", err)
	}
	// a header that asks for more work than anyone would wait for is refused
	bad := read
	bad.Iter = 1 << 30
	if _, err := bad.Open("correct horse"); !errors.Is(err, ErrDamaged) {
		t.Fatalf("a header with absurd rounds: %v", err)
	}
	if bytes.Contains(h.Bytes(), []byte("correct")) {
		t.Fatal("the header holds the password")
	}
}

func TestPicturesAreSealedPartByPart(t *testing.T) {
	_, key, _ := Create("correct horse", testIter)
	_, other, _ := Create("correct horse", testIter)
	original := bytes.Repeat([]byte("the picture as it came "), 4000)
	data, err := Seal(key, Info{Name: "海边.jpg", Size: int64(len(original))}, []byte("thumb"), []byte("screen"), original)
	if err != nil {
		t.Fatal(err)
	}
	for _, plain := range [][]byte{[]byte("海边"), []byte("thumb"), []byte("screen"), original[:64]} {
		if bytes.Contains(data, plain) {
			t.Fatalf("%q can be read in the file", plain)
		}
	}
	file := filepath.Join(t.TempDir(), NewName())
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if info, err := InfoOf(file, key); err != nil || info.Name != "海边.jpg" || info.Size != int64(len(original)) {
		t.Fatalf("info: %+v %v", info, err)
	}
	for part, want := range map[int][]byte{Thumb: []byte("thumb"), Screen: []byte("screen"), Original: original} {
		if got, err := PartOf(file, key, part); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("part %d: %v", part, err)
		}
	}
	if _, err := PartOf(file, other, Thumb); !errors.Is(err, ErrDamaged) {
		t.Fatalf("the key of another folder: %v", err)
	}

	// a changed byte, a part in the place of another, a cut file: all refused
	_, off, size, err := head(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	flipped := append([]byte{}, data...)
	flipped[off[Screen]+size[Screen]-1] ^= 1
	if _, err := Part(bytes.NewReader(flipped), key, Screen); !errors.Is(err, ErrDamaged) {
		t.Fatalf("a changed byte: %v", err)
	}
	if _, err := Part(bytes.NewReader(flipped), key, Thumb); err != nil {
		t.Fatalf("the other parts of a file with one bad part: %v", err)
	}
	swapped := append([]byte{}, data[:off[Thumb]]...)
	swapped = append(swapped, data[off[Thumb]:off[Thumb]+size[Thumb]]...)
	swapped = append(swapped, data[off[Thumb]:]...) // the thumb where the screen picture would be; lengths no longer fit
	if _, err := Part(bytes.NewReader(swapped), key, Screen); !errors.Is(err, ErrDamaged) {
		t.Fatalf("a part in the place of another: %v", err)
	}
	if _, err := Part(bytes.NewReader(data[:len(data)-10]), key, Original); !errors.Is(err, ErrDamaged) {
		t.Fatalf("a cut file: %v", err)
	}
	if _, err := Part(bytes.NewReader([]byte("not a picture file at all")), key, Meta); !errors.Is(err, ErrDamaged) {
		t.Fatalf("another kind of file: %v", err)
	}

	// another name: the pictures are the same sealed bytes
	renamed, err := Rename(file, key, "沙滩.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := func() (Info, error) {
		p := filepath.Join(t.TempDir(), "x"+Ext)
		_ = os.WriteFile(p, renamed, 0o600)
		return InfoOf(p, key)
	}(); info.Name != "沙滩.jpg" || info.Size != int64(len(original)) {
		t.Fatalf("after renaming: %+v", info)
	}
	if got, err := Part(bytes.NewReader(renamed), key, Original); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("the picture after renaming: %v", err)
	}
	if !bytes.Equal(renamed[len(renamed)-int(size[Original]):], data[len(data)-int(size[Original]):]) {
		t.Fatal("renaming sealed the picture anew")
	}
}
