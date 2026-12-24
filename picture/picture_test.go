package picture

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/image/bmp"

	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
	"github.com/crychic-dev/mediacodec/picture/heif"
	"github.com/crychic-dev/mediacodec/picture/internal/backend/gocodec"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// The conformance tests run every case against each backend of this
// machine alone, and the chain of all of them. ffmpeg writes the WebP and
// AVIF fixtures and is the reference decoder; without it those formats
// and the reference comparisons are skipped.

// each runs fn for every backend that reads (or, with write set, writes)
// mime, each on its own.
func each(t *testing.T, mime string, write bool, fn func(t *testing.T, bs []core.Backend)) {
	t.Helper()
	for _, b := range append(platform[:len(platform):len(platform)], gocodec.Backend{}) {
		t.Run(b.Name(), func(t *testing.T) {
			var ok bool
			if write {
				_, ok = b.Writes(mime)
			} else {
				ok = len(readers([]core.Backend{b}, mime)) > 0
			}
			if !ok {
				t.Skipf("%s does not handle %s on this machine", b.Name(), mime)
			}
			fn(t, []core.Backend{b})
		})
	}
}

// smooth is an opaque picture of gradients, which lossy codecs keep well.
func smooth(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 255 / max(w-1, 1)), uint8(y * 255 / max(h-1, 1)), uint8(255 - (x+y)*255/max(w+h-2, 1)), 255})
		}
	}
	return img
}

var (
	red   = color.RGBA{255, 0, 0, 255}
	green = color.RGBA{0, 255, 0, 255}
	blue  = color.RGBA{0, 0, 255, 255}
	white = color.RGBA{255, 255, 255, 255}
)

// quadrants is a w x h picture whose quarters are red (top left), green
// (top right), blue (bottom left) and white.
func quadrants(w, h int) *image.Paletted {
	img := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{red, green, blue, white})
	for y := range h {
		for x := range w {
			img.SetColorIndex(x, y, uint8(2*(2*y/h)+2*x/w))
		}
	}
	return img
}

func encodePNG(t testing.TB, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func encodeJPEG(t testing.TB, img image.Image, quality int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// withOrientation inserts an Exif segment declaring orientation o after
// the start of a JPEG file.
func withOrientation(jpg []byte, o int) []byte {
	tiff := []byte("MM\x00\x2a\x00\x00\x00\x08" + // big-endian, IFD0 at 8
		"\x00\x01" + // one entry
		"\x01\x12\x00\x03\x00\x00\x00\x01") // orientation, SHORT, count 1
	tiff = append(tiff, 0, byte(o), 0, 0, 0, 0, 0, 0) // value, next IFD 0
	seg := append([]byte("Exif\x00\x00"), tiff...)
	out := []byte{0xff, 0xd8, 0xff, 0xe1, byte((len(seg) + 2) >> 8), byte(len(seg) + 2)}
	out = append(out, seg...)
	return append(out, jpg[2:]...)
}

// fixture is an encoded picture and what it shows.
type fixture struct {
	name, mime string
	data       []byte
	want       image.Image
	minPSNR    float64 // against want
}

const fixtureW, fixtureH = 192, 128

// fixtures returns one picture of each format this machine can write.
func fixtures(t testing.TB) []fixture {
	t.Helper()
	src := smooth(fixtureW, fixtureH)
	pal := quadrants(fixtureW, fixtureH)
	var bmpData bytes.Buffer
	if err := bmp.Encode(&bmpData, src); err != nil {
		t.Fatal(err)
	}
	var gifData bytes.Buffer
	if err := gif.Encode(&gifData, pal, nil); err != nil {
		t.Fatal(err)
	}
	fs := []fixture{
		{"png", core.PNG, encodePNG(t, src), src, math.Inf(1)},
		{"apng", core.APNG, animated(encodePNG(t, src), fixtureW, fixtureH), src, math.Inf(1)},
		{"jpeg", core.JPEG, encodeJPEG(t, src, 95), src, 35},
		{"gif", core.GIF, gifData.Bytes(), pal, math.Inf(1)},
		{"bmp", core.BMP, bmpData.Bytes(), src, math.Inf(1)},
	}
	if _, err := testutil.LookPath("ffmpeg"); err == nil {
		dir := testutil.TempDir(t)
		in := filepath.Join(dir, "src.png")
		testutil.WriteFile(t, in, encodePNG(t, src))
		convert := func(name, mime, encoder string, minPSNR float64, args ...string) {
			if !testutil.HasEncoder(t, encoder) {
				return
			}
			out := filepath.Join(dir, "src."+name)
			all := append([]string{"-hide_banner", "-loglevel", "error", "-y", "-i", in, "-c:v", encoder}, args...)
			if o, err := testutil.Command("ffmpeg", append(all, out)...).CombinedOutput(); err != nil {
				t.Fatalf("ffmpeg %s: %v\n%s", name, err, o)
			}
			fs = append(fs, fixture{name, mime, testutil.ReadFile(t, out), src, minPSNR})
		}
		convert("webp", core.WebP, "libwebp", 30, "-quality", "90")
		convert("avif", core.AVIF, "libaom-av1", 30, "-still-picture", "1", "-crf", "20", "-pix_fmt", "yuv420p")
	}
	var heic bytes.Buffer
	if err := heif.Encode(&heic, src, &heif.Options{Quality: 0.9}); err == nil {
		fs = append(fs, fixture{"heic", core.HEIC, heic.Bytes(), src, 30})
	} else {
		t.Logf("no HEIC fixture: %v", err)
	}
	return fs
}

// psnr compares two pictures' premultiplied colour, in dB; -1 when their
// sizes differ.
func psnr(a, b image.Image) float64 {
	if a.Bounds().Size() != b.Bounds().Size() {
		return -1
	}
	var se, n float64
	ab, bb := a.Bounds(), b.Bounds()
	for y := range ab.Dy() {
		for x := range ab.Dx() {
			r1, g1, b1, a1 := a.At(ab.Min.X+x, ab.Min.Y+y).RGBA()
			r2, g2, b2, a2 := b.At(bb.Min.X+x, bb.Min.Y+y).RGBA()
			for _, d := range []float64{float64(r1>>8) - float64(r2>>8), float64(g1>>8) - float64(g2>>8), float64(b1>>8) - float64(b2>>8), float64(a1>>8) - float64(a2>>8)} {
				se += d * d
				n++
			}
		}
	}
	if se == 0 {
		return math.Inf(1)
	}
	return 10 * math.Log10(255*255/(se/n))
}

// ffmpegDecode decodes the picture in data with ffmpeg, or returns nil
// without ffmpeg.
func ffmpegDecode(t *testing.T, name string, data []byte) image.Image {
	t.Helper()
	if _, err := testutil.LookPath("ffmpeg"); err != nil {
		return nil
	}
	dir := testutil.TempDir(t)
	in, out := filepath.Join(dir, "in."+name), filepath.Join(dir, "out.png")
	testutil.WriteFile(t, in, data)
	if o, err := testutil.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-i", in, "-frames:v", "1", "-pix_fmt", "rgba", out).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, o)
	}
	img, err := png.Decode(bytes.NewReader(testutil.ReadFile(t, out)))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// fileOf writes data to a file DecodeFile can open, or returns "" where
// the test cannot (a browser has no file system).
func fileOf(t *testing.T, name string, data []byte) string {
	t.Helper()
	if runtime.GOOS == "js" {
		return ""
	}
	p := filepath.Join(t.TempDir(), name)
	testutil.WriteFile(t, p, data)
	return p
}

func TestDecodeFormats(t *testing.T) {
	ctx := context.Background()
	for _, f := range fixtures(t) {
		t.Run(f.name, func(t *testing.T) {
			if core.Sniff(f.data) != f.mime {
				t.Fatalf("sniffed %q, want %q", core.Sniff(f.data), f.mime)
			}
			ref := ffmpegDecode(t, f.name, f.data)
			path := fileOf(t, "in."+f.name, f.data)
			each(t, f.mime, false, func(t *testing.T, bs []core.Backend) {
				img, info, err := decode(ctx, bs, core.FromBytes(f.data), DecodeOptions{}.request())
				if err != nil {
					t.Fatal(err)
				}
				if info.Name != bs[0].Name() {
					t.Errorf("reported backend %q", info.Name)
				}
				if got := img.Rect; got != image.Rect(0, 0, fixtureW, fixtureH) {
					t.Fatalf("decoded %v, want %dx%d", got, fixtureW, fixtureH)
				}
				if p := psnr(img, f.want); p < f.minPSNR {
					t.Errorf("%.1f dB from the source, want %.0f", p, f.minPSNR)
				}
				if ref != nil {
					if p := psnr(img, ref); p < 30 {
						t.Errorf("%.1f dB from ffmpeg's decode, want 30", p)
					}
				}
				w, h, err := probe(ctx, bs, core.FromBytes(f.data))
				if err != nil || w != fixtureW || h != fixtureH {
					t.Errorf("Probe: %dx%d, %v", w, h, err)
				}
				if path == "" {
					return
				}
				src, err := core.FromFile(path)
				if err != nil {
					t.Fatal(err)
				}
				fromFile, _, err := decode(ctx, bs, src, DecodeOptions{}.request())
				if err != nil {
					t.Fatalf("from a file: %v", err)
				}
				if p := psnr(fromFile, img); p < 50 {
					t.Errorf("from a file: %.1f dB from the decode of the bytes", p)
				}
				if w, h, err := probe(ctx, bs, src); err != nil || w != fixtureW || h != fixtureH {
					t.Errorf("Probe from a file: %dx%d, %v", w, h, err)
				}
			})
		})
	}
}

// gentle is an opaque picture whose colour changes by one step a pixel,
// which a JPEG of a few pixels still keeps.
func gentle(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{uint8(60 + x%128), uint8(90 + y%128), 140, 255})
		}
	}
	return img
}

func TestDecodeSizes(t *testing.T) {
	ctx := context.Background()
	for _, size := range []image.Point{{1, 1}, {3, 2}, {2, 3}, {101, 67}, {67, 101}} {
		src := gentle(size.X, size.Y)
		for _, f := range []fixture{
			{"png", core.PNG, encodePNG(t, src), src, math.Inf(1)},
			{"jpeg", core.JPEG, encodeJPEG(t, src, 95), src, 35},
		} {
			t.Run(fmt.Sprintf("%s/%dx%d", f.name, size.X, size.Y), func(t *testing.T) {
				each(t, f.mime, false, func(t *testing.T, bs []core.Backend) {
					img, _, err := decode(ctx, bs, core.FromBytes(f.data), DecodeOptions{}.request())
					if err != nil {
						t.Fatal(err)
					}
					if img.Rect.Size() != size {
						t.Fatalf("decoded %v", img.Rect)
					}
					if p := psnr(img, src); p < f.minPSNR {
						t.Errorf("%.1f dB from the source", p)
					}
				})
			})
		}
	}
}

// orientations lists, for each EXIF orientation, the colours a stored
// quadrants picture shows at the displayed corners (top left, top right,
// bottom left, bottom right) and whether its edges swap.
var orientations = []struct {
	corners [4]color.RGBA
	swap    bool
}{
	1: {[4]color.RGBA{red, green, blue, white}, false},
	2: {[4]color.RGBA{green, red, white, blue}, false},
	3: {[4]color.RGBA{white, blue, green, red}, false},
	4: {[4]color.RGBA{blue, white, red, green}, false},
	5: {[4]color.RGBA{red, blue, green, white}, true},
	6: {[4]color.RGBA{blue, red, white, green}, true},
	7: {[4]color.RGBA{white, green, blue, red}, true},
	8: {[4]color.RGBA{green, white, red, blue}, true},
}

func near(a, b color.RGBA) bool {
	return diff(a.R, b.R) < 48 && diff(a.G, b.G) < 48 && diff(a.B, b.B) < 48 && diff(a.A, b.A) < 48
}

func TestOrientation(t *testing.T) {
	ctx := context.Background()
	const w, h = 64, 32
	stored := encodeJPEG(t, quadrants(w, h), 95)
	for o := 1; o <= 8; o++ {
		data := withOrientation(stored, o)
		want := orientations[o]
		uw, uh := w, h
		if want.swap {
			uw, uh = h, w
		}
		t.Run(fmt.Sprint(o), func(t *testing.T) {
			each(t, core.JPEG, false, func(t *testing.T, bs []core.Backend) {
				if pw, ph, err := probe(ctx, bs, core.FromBytes(data)); err != nil || pw != uw || ph != uh {
					t.Errorf("Probe: %dx%d, %v; want %dx%d", pw, ph, err, uw, uh)
				}
				img, _, err := decode(ctx, bs, core.FromBytes(data), DecodeOptions{}.request())
				if err != nil {
					t.Fatal(err)
				}
				if img.Rect.Dx() != uw || img.Rect.Dy() != uh {
					t.Fatalf("decoded %v, want %dx%d", img.Rect, uw, uh)
				}
				for i, p := range []image.Point{{uw / 4, uh / 4}, {3 * uw / 4, uh / 4}, {uw / 4, 3 * uh / 4}, {3 * uw / 4, 3 * uh / 4}} {
					if got := img.RGBAAt(p.X, p.Y); !near(got, want.corners[i]) {
						t.Errorf("corner %d is %v, want %v", i, got, want.corners[i])
					}
				}
				// Scaling applies to the upright picture.
				small, _, err := decode(ctx, bs, core.FromBytes(data), DecodeOptions{MaxEdge: 16}.request())
				if err != nil {
					t.Fatal(err)
				}
				if sw, sh := core.Fit(uw, uh, 16); small.Rect.Dx() != sw || small.Rect.Dy() != sh {
					t.Errorf("at MaxEdge 16: %v, want %dx%d", small.Rect, sw, sh)
				}
			})
		})
	}
}

func TestScaling(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		w, h, maxEdge int
	}{
		{640, 400, 100},
		{400, 640, 100},
		{640, 400, 639},
		{640, 400, 640},
		{640, 400, 4000},
		{300, 300, 7},
	} {
		src := smooth(c.w, c.h)
		data := encodePNG(t, src)
		t.Run(fmt.Sprintf("%dx%d/%d", c.w, c.h, c.maxEdge), func(t *testing.T) {
			each(t, core.PNG, false, func(t *testing.T, bs []core.Backend) {
				img, _, err := decode(ctx, bs, core.FromBytes(data), DecodeOptions{MaxEdge: c.maxEdge}.request())
				if err != nil {
					t.Fatal(err)
				}
				fw, fh := core.Fit(c.w, c.h, c.maxEdge)
				if img.Rect.Dx() != fw || img.Rect.Dy() != fh {
					t.Fatalf("decoded %v, want %dx%d", img.Rect, fw, fh)
				}
				if p := psnr(img, core.Shrink(src, fw, fh)); p < 30 {
					t.Errorf("%.1f dB from an area-averaged reference", p)
				}
			})
		})
	}
}

func pngChunk(typ string, data []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	out = append(out, typ...)
	out = append(out, data...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(append([]byte(typ), data...)))
}

// animated makes the PNG file data, a w x h picture, an APNG whose one
// frame is its default image.
func animated(data []byte, w, h int) []byte {
	const ihdrEnd = 8 + 25
	actl := pngChunk("acTL", []byte{0, 0, 0, 1, 0, 0, 0, 0})
	fctl := binary.BigEndian.AppendUint32(nil, 0) // sequence number
	fctl = binary.BigEndian.AppendUint32(fctl, uint32(w))
	fctl = binary.BigEndian.AppendUint32(fctl, uint32(h))
	fctl = append(fctl, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 10, 0, 0) // at 0,0 for 1/10 s
	out := append(bytes.Clone(data[:ihdrEnd]), actl...)
	out = append(out, pngChunk("fcTL", fctl)...)
	return append(out, data[ihdrEnd:]...)
}

// pngHeader is a PNG file that declares w x h and holds no pixels.
func pngHeader(w, h uint32) []byte {
	chunk := pngChunk
	ihdr := []byte{byte(w >> 24), byte(w >> 16), byte(w >> 8), byte(w), byte(h >> 24), byte(h >> 16), byte(h >> 8), byte(h), 8, 6, 0, 0, 0}
	out := []byte("\x89PNG\r\n\x1a\n")
	out = append(out, chunk("IHDR", ihdr)...)
	out = append(out, chunk("IDAT", []byte{0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01})...)
	return append(out, chunk("IEND", nil)...)
}

// gifHeader is a GIF file whose logical screen is w x h, with a 1x1 frame.
func gifHeader(w, h uint16) []byte {
	out := []byte("GIF89a")
	out = append(out, byte(w), byte(w>>8), byte(h), byte(h>>8), 0x80, 0, 0, 0, 0, 0, 0xff, 0xff, 0xff)
	out = append(out, 0x2c, 0, 0, 0, 0, 1, 0, 1, 0, 0, 2, 2, 0x44, 0x01, 0)
	return append(out, 0x3b)
}

// jpegHeader is a baseline JPEG file that declares w x h and whose scan
// is empty.
func jpegHeader(w, h uint16) []byte {
	out := []byte{0xff, 0xd8, 0xff, 0xc0, 0, 17, 8, byte(h >> 8), byte(h), byte(w >> 8), byte(w), 3, 1, 0x22, 0, 2, 0x11, 0, 3, 0x11, 0}
	out = append(out, 0xff, 0xda, 0, 12, 3, 1, 0, 2, 0x11, 3, 0x11, 0, 63, 0)
	return append(out, 0xff, 0xd9)
}

func TestLimits(t *testing.T) {
	ctx := context.Background()
	t.Run("declared", func(t *testing.T) {
		for _, f := range []struct {
			name, mime string
			data       []byte
		}{
			{"png", core.PNG, pngHeader(1<<20, 1<<20)},
			{"gif", core.GIF, gifHeader(65535, 65535)},
			{"jpeg", core.JPEG, jpegHeader(65500, 65500)},
		} {
			t.Run(f.name, func(t *testing.T) {
				// The chain stops at the first refusal for size.
				if _, _, err := Decode(ctx, f.data, DecodeOptions{}); !errors.Is(err, ErrTooLarge) {
					t.Errorf("Decode: %v, want ErrTooLarge", err)
				}
				each(t, f.mime, false, func(t *testing.T, bs []core.Backend) {
					// A backend may find such a file malformed before it reads
					// the size; it must not decode it.
					if img, _, err := decode(ctx, bs, core.FromBytes(f.data), DecodeOptions{}.request()); err == nil {
						t.Errorf("decoded %v", img.Rect)
					}
				})
			})
		}
	})
	t.Run("real", func(t *testing.T) {
		data := encodePNG(t, smooth(fixtureW, fixtureH))
		each(t, core.PNG, false, func(t *testing.T, bs []core.Backend) {
			_, _, err := decode(ctx, bs, core.FromBytes(data), DecodeOptions{MaxPixels: fixtureW*fixtureH - 1}.request())
			if !errors.Is(err, ErrTooLarge) {
				t.Errorf("one pixel over: %v, want ErrTooLarge", err)
			}
			if _, _, err := decode(ctx, bs, core.FromBytes(data), DecodeOptions{MaxPixels: fixtureW * fixtureH, MaxEdge: 16}.request()); err != nil {
				t.Errorf("at the limit: %v", err)
			}
		})
	})
}

func TestAlpha(t *testing.T) {
	ctx := context.Background()
	src := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	cs := []color.NRGBA{{255, 0, 0, 128}, {0, 255, 0, 0}, {0, 0, 255, 255}, {255, 255, 255, 64}, {40, 200, 100, 200}}
	for y := range 16 {
		for x := range 16 {
			src.SetNRGBA(x, y, cs[(x/4+y/4)%len(cs)])
		}
	}
	data := encodePNG(t, src)
	each(t, core.PNG, false, func(t *testing.T, bs []core.Backend) {
		img, _, err := decode(ctx, bs, core.FromBytes(data), DecodeOptions{}.request())
		if err != nil {
			t.Fatal(err)
		}
		for y := range 16 {
			for x := range 16 {
				want := color.RGBAModel.Convert(src.NRGBAAt(x, y)).(color.RGBA)
				got := img.RGBAAt(x, y)
				if diff(got.R, want.R) > 1 || diff(got.G, want.G) > 1 || diff(got.B, want.B) > 1 || got.A != want.A {
					t.Fatalf("(%d,%d) is %v, want premultiplied %v", x, y, got, want)
				}
			}
		}
	})
}

func diff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func TestEncode(t *testing.T) {
	ctx := context.Background()
	src := smooth(fixtureW, fixtureH)
	t.Run("jpeg", func(t *testing.T) {
		each(t, core.JPEG, true, func(t *testing.T, bs []core.Backend) {
			fine, info, err := encode(ctx, bs, src, EncodeOptions{Format: JPEG, Quality: 90})
			if err != nil {
				t.Fatal(err)
			}
			if info.Name != bs[0].Name() || core.Sniff(fine) != core.JPEG {
				t.Fatalf("%s wrote %q", info.Name, core.Sniff(fine))
			}
			img, err := jpeg.Decode(bytes.NewReader(fine))
			if err != nil {
				t.Fatal(err)
			}
			if p := psnr(img, src); p < 30 {
				t.Errorf("%.1f dB at quality 90", p)
			}
			if ref := ffmpegDecode(t, "jpg", fine); ref != nil && psnr(ref, src) < 30 {
				t.Errorf("ffmpeg's decode is %.1f dB from the source", psnr(ref, src))
			}
			coarse, _, err := encode(ctx, bs, src, EncodeOptions{Format: JPEG, Quality: 20})
			if err != nil {
				t.Fatal(err)
			}
			if len(coarse) >= len(fine) {
				t.Errorf("quality 20 wrote %d bytes, quality 90 %d", len(coarse), len(fine))
			}
		})
	})
	t.Run("png", func(t *testing.T) {
		alpha := image.NewRGBA(src.Rect)
		copy(alpha.Pix, src.Pix)
		for i := 3; i < len(alpha.Pix); i += 4 {
			a := uint8(i / 4 % 256)
			for c := i - 3; c < i; c++ {
				alpha.Pix[c] = uint8(uint32(alpha.Pix[c]) * uint32(a) / 255)
			}
			alpha.Pix[i] = a
		}
		each(t, core.PNG, true, func(t *testing.T, bs []core.Backend) {
			for _, img := range []*image.RGBA{src, alpha} {
				data, _, err := encode(ctx, bs, img, EncodeOptions{Format: PNG})
				if err != nil {
					t.Fatal(err)
				}
				back, err := png.Decode(bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				// Straight alpha cannot hold every premultiplied value of
				// a faint pixel exactly.
				if p := psnr(back, img); p < 45 {
					t.Errorf("%.1f dB after a round trip", p)
				}
			}
		})
	})
}

// malformed returns broken versions of the fixtures: truncated, with
// flipped bytes, and garbage.
func malformed(t testing.TB) [][]byte {
	var out [][]byte
	for _, f := range fixtures(t) {
		for _, n := range []int{1, 8, 16, 40, len(f.data) / 2, len(f.data) - 1} {
			if n > 0 && n < len(f.data) {
				out = append(out, f.data[:n])
			}
		}
		flipped := bytes.Clone(f.data)
		for i := 24; i < len(flipped); i += 97 {
			flipped[i] ^= 0x5a
		}
		out = append(out, flipped)
	}
	return append(out, []byte("not a picture"), make([]byte, 64), []byte{0xff, 0xd8, 0xff}, pngHeader(0, 0), gifHeader(0, 0))
}

func TestMalformed(t *testing.T) {
	ctx := context.Background()
	inputs := malformed(t)
	for _, b := range append(platform[:len(platform):len(platform)], gocodec.Backend{}) {
		t.Run(b.Name(), func(t *testing.T) {
			bs := []core.Backend{b}
			for _, data := range inputs {
				src := core.FromBytes(data)
				if len(readers(bs, src.MIME)) == 0 {
					continue
				}
				if img, _, err := decode(ctx, bs, src, DecodeOptions{MaxEdge: 64}.request()); err == nil && img.Rect.Empty() {
					t.Errorf("%d bytes decoded to an empty picture", len(data))
				}
				probe(ctx, bs, core.FromBytes(data))
			}
		})
	}
}

func FuzzDecode(f *testing.F) {
	if runtime.GOOS == "js" {
		f.Skip("a browser has no file system for the seed corpus; TestMalformed covers the seeds")
	}
	for _, data := range malformed(f) {
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		img, _, err := Decode(context.Background(), data, DecodeOptions{MaxEdge: 64, MaxPixels: 1 << 20})
		if err == nil && (img.Rect.Dx() > 64 || img.Rect.Dy() > 64) {
			t.Errorf("decoded %v", img.Rect)
		}
		Probe(context.Background(), data)
	})
}

func TestCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	data := encodePNG(t, smooth(32, 32))
	if _, _, err := Decode(ctx, data, DecodeOptions{}); !errors.Is(err, context.Canceled) {
		t.Errorf("Decode: %v", err)
	}
}

func TestEmpty(t *testing.T) {
	if _, _, err := Decode(context.Background(), nil, DecodeOptions{}); !errors.Is(err, image.ErrFormat) {
		t.Errorf("Decode: %v", err)
	}
	if _, _, err := Probe(context.Background(), nil); !errors.Is(err, image.ErrFormat) {
		t.Errorf("Probe: %v", err)
	}
	if _, _, err := Encode(context.Background(), image.NewRGBA(image.Rectangle{}), EncodeOptions{}); err == nil {
		t.Error("Encode of an empty picture succeeded")
	}
}

type named string

func (n named) Name() string                    { return string(n) }
func (n named) Reads(string) (core.Info, bool)  { return core.Info{Name: string(n)}, true }
func (n named) Writes(string) (core.Info, bool) { return core.Info{Name: string(n)}, true }
func (named) Probe(context.Context, *core.Source) (int, int, error) {
	return 0, 0, nil
}
func (named) Decode(context.Context, *core.Source, core.Request) (*image.RGBA, error) {
	return nil, nil
}
func (named) Encode(context.Context, *image.RGBA, string, int) ([]byte, error) { return nil, nil }

func TestSelectBackends(t *testing.T) {
	all := []core.Backend{named("glycin"), named("go")}
	for _, c := range []struct {
		list string
		want []string
	}{
		{"", []string{"glycin", "go"}},
		{"go", []string{"go"}},
		{" GO , glycin,go,wic", []string{"go", "glycin"}},
		{"wic", nil},
	} {
		got := selectBackends(all, c.list)
		var names []string
		for _, b := range got {
			names = append(names, b.Name())
		}
		if fmt.Sprint(names) != fmt.Sprint(c.want) {
			t.Errorf("%q: %v, want %v", c.list, names, c.want)
		}
	}
}

func TestBackendLists(t *testing.T) {
	for _, mime := range []string{"image/jpeg", "IMAGE/JPG", "image/png; charset=binary", "image/gif", "image/webp", "image/bmp", "image/apng"} {
		ds := Decoders(mime)
		if len(ds) == 0 || ds[len(ds)-1].Name != gocodec.Name {
			t.Errorf("Decoders(%q) = %v, want the Go backend last", mime, ds)
		}
	}
	for _, mime := range []string{"image/jpeg", "image/png"} {
		es := Encoders(mime)
		if len(es) == 0 || es[len(es)-1].Name != gocodec.Name {
			t.Errorf("Encoders(%q) = %v, want the Go backend last", mime, es)
		}
	}
	if es := Encoders("image/webp"); len(es) != 0 {
		t.Errorf("Encoders(image/webp) = %v", es)
	}
	t.Logf("decoders: jpeg %v, heic %v, avif %v", Decoders("image/jpeg"), Decoders("image/heic"), Decoders("image/avif"))
	// dav1d decodes AV1 wherever it builds, so the Go backend reads AVIF
	// there unless MEDIACODEC_BACKENDS leaves it out.
	if (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") && runtime.GOOS != "js" && os.Getenv("MEDIACODEC_BACKENDS") == "" {
		if ds := Decoders("image/avif"); len(ds) == 0 || ds[len(ds)-1].Name != gocodec.Name {
			t.Errorf("Decoders(image/avif) = %v, want the Go backend last", ds)
		}
	}
	t.Setenv(backendsEnv, "go")
	if ds := Decoders("image/jpeg"); len(ds) != 1 || ds[0].Name != gocodec.Name {
		t.Errorf("with %s=go: %v", backendsEnv, ds)
	}
}
