package core

import (
	"image"
	"testing"
)

func TestFit(t *testing.T) {
	for _, c := range []struct{ w, h, edge, fw, fh int }{
		{640, 400, 0, 640, 400},
		{640, 400, 640, 640, 400},
		{640, 400, 100, 100, 63},
		{400, 640, 100, 63, 100},
		{1000, 1, 10, 10, 1},
		{1, 1000, 10, 1, 10},
		{300, 300, 7, 7, 7},
	} {
		if fw, fh := Fit(c.w, c.h, c.edge); fw != c.fw || fh != c.fh {
			t.Errorf("Fit(%d, %d, %d) = %dx%d, want %dx%d", c.w, c.h, c.edge, fw, fh, c.fw, c.fh)
		}
	}
}

func TestShrinkAverages(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 3, 1))
	copy(src.Pix, []byte{0, 30, 90, 255, 30, 60, 90, 255, 60, 90, 90, 0})
	// Each of two output pixels covers one and a half source pixels.
	got := Shrink(src, 2, 1).Pix
	want := []byte{10, 40, 90, 255, 50, 80, 90, 85}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestSniff(t *testing.T) {
	ftyp := func(brands string) []byte {
		b := []byte{0, 0, 0, byte(8 + len(brands))}
		return append(append(b, "ftyp"...), brands...)
	}
	for _, c := range []struct {
		data []byte
		want string
	}{
		{[]byte("\xff\xd8\xff\xe0"), JPEG},
		{[]byte("GIF87a"), GIF},
		{[]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), WebP},
		{ftyp("avif\x00\x00\x00\x00mif1"), AVIF},
		{ftyp("heic\x00\x00\x00\x00mif1heic"), HEIC},
		{ftyp("mif1\x00\x00\x00\x00mif1avif"), AVIF},
		{ftyp("mif1\x00\x00\x00\x00mif1heic"), HEIC},
		{ftyp("mif1\x00\x00\x00\x00mif1"), HEIF},
		{ftyp("isom\x00\x00\x00\x00mp41"), ""},
		{[]byte("BM"), ""},
		{nil, ""},
	} {
		if got := Sniff(c.data); got != c.want {
			t.Errorf("Sniff(%q) = %q, want %q", c.data, got, c.want)
		}
	}
}

func FuzzJPEGOrientation(f *testing.F) {
	exif := []byte("\xff\xd8\xff\xe1\x00\x22Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x06\x00\x00\x00\x00\x00\x00\xff\xd9")
	f.Add(exif)
	f.Add(exif[:20])
	f.Add([]byte("\xff\xd8\xff\xe1\x00\x02"))
	f.Add([]byte("\xff\xd8\xff\xe1\x00\x08Exif\x00\x00II"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if o := JPEGOrientation(b); o < 1 || o > 8 {
			t.Errorf("orientation %d", o)
		}
	})
	if o := JPEGOrientation(exif); o != 6 {
		f.Errorf("orientation %d, want 6", o)
	}
}
