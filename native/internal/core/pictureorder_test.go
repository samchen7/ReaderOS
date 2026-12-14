package core

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestPictureOrder(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 40, 10))
	var pb, jb bytes.Buffer
	if err := png.Encode(&pb, img); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&jb, img, nil); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"png": pb.Bytes(), "jpeg": jb.Bytes()} {
		if o := PictureOrderOf(b); o != "" {
			t.Fatalf("%s: no order yet, got %q", name, o)
		}
		cur := b
		for _, o := range []string{OrderRTL, OrderBTT, OrderLTR, OrderTTB, ""} {
			next, ok := WithPictureOrder(cur, o)
			if !ok {
				t.Fatalf("%s: setting %q failed", name, o)
			}
			if got := PictureOrderOf(next); got != o {
				t.Fatalf("%s: set %q, read %q", name, o, got)
			}
			var err error
			if name == "png" {
				_, err = png.Decode(bytes.NewReader(next))
			} else {
				_, err = jpeg.Decode(bytes.NewReader(next))
			}
			if err != nil {
				t.Fatalf("%s with %q no longer decodes: %v", name, o, err)
			}
			cur = next
		}
		if !bytes.Equal(cur, b) {
			t.Fatalf("%s: removing the order should give the original file back (%d vs %d bytes)", name, len(cur), len(b))
		}
	}
	if _, ok := WithPictureOrder([]byte("%PDF-1.4"), OrderRTL); ok {
		t.Fatal("a PDF is not a picture")
	}
	if _, ok := WithPictureOrder(pb.Bytes(), "up"); ok {
		t.Fatal("not an order")
	}
}
