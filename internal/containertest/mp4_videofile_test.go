package containertest_test

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/shibukawa/hwmediacodec"
	"github.com/shibukawa/hwmediacodec/internal/mediatest"
	"github.com/shibukawa/hwmediacodec/mediaformat"
	"github.com/shibukawa/hwmediacodec/mediaformat/mp4"
)

type fakeScreen struct {
	img *image.RGBA
	n   int
}

func newFakeScreen(w, h int) *fakeScreen {
	return &fakeScreen{img: image.NewRGBA(image.Rect(0, 0, w, h))}
}

func (f *fakeScreen) advance() {
	f.n++
	w, h := f.img.Rect.Dx(), f.img.Rect.Dy()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			f.img.SetRGBA(x, y, color.RGBA{R: uint8((x + 2*f.n) % 256), G: uint8(y % 256), B: uint8((x/2 + y/2) % 256), A: 255})
		}
	}
	// A moving block so that every frame differs clearly.
	bx := (f.n * 7) % (w - 32)
	for y := 20; y < 52 && y < h; y++ {
		for x := bx; x < bx+32; x++ {
			f.img.SetRGBA(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
}

func rgbPSNR(a *image.RGBA, b image.Image) float64 {
	var se, n float64
	for y := 0; y < a.Rect.Dy(); y++ {
		for x := 0; x < a.Rect.Dx(); x++ {
			r1, g1, b1, _ := a.At(x, y).RGBA()
			r2, g2, b2, _ := b.At(x, y).RGBA()
			for _, d := range []float64{float64(r1>>8) - float64(r2>>8), float64(g1>>8) - float64(g2>>8), float64(b1>>8) - float64(b2>>8)} {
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

const videoTimeScale = 90000

func encodeVideo(t *testing.T, sink mediaformat.PacketWriter, w, h, fps, frames int) *image.RGBA {
	t.Helper()
	enc, err := hwmediacodec.NewEncoder(t.Context(), mediaformat.H264, w, h,
		hwmediacodec.WithInputFormat(hwmediacodec.RGBA), hwmediacodec.WithTimeScale(videoTimeScale),
		hwmediacodec.WithFrameRate(float64(fps)), hwmediacodec.WithBitrate(2_000_000))
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	writer := hwmediacodec.NewEncodeWriter(enc, sink)
	screen := newFakeScreen(w, h)
	first := image.NewRGBA(screen.img.Rect)
	for i := range frames {
		screen.advance()
		if i == 0 {
			copy(first.Pix, screen.img.Pix)
		}
		frame := &hwmediacodec.Frame{Width: w, Height: h, Format: hwmediacodec.RGBA,
			Planes: [][]byte{screen.img.Pix}, Strides: []int{screen.img.Stride}, PTS: int64(i * videoTimeScale / fps)}
		if err := writer.WriteFrame(t.Context(), frame); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	return first
}

func TestVideoFileRecordsVideo(t *testing.T) {
	mediatest.RequireFFmpeg(t)
	mediatest.RequireHardware(t, mediaformat.H264, hwmediacodec.Encode)
	dir := t.TempDir()
	out := filepath.Join(dir, "rec.mp4")
	sink, err := mp4.CreateVideoFile(out, mediaformat.H264, videoTimeScale)
	if err != nil {
		t.Fatal(err)
	}
	const w, h, fps, frames = 320, 240, 30, 60
	first := encodeVideo(t, sink, w, h, fps, frames)
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}

	mediatest.CheckDecodes(t, out)
	vs := mediatest.VideoStream(t, out)
	if vs.CodecName != "h264" || vs.Width != w || vs.Height != h || vs.FrameCount() != frames {
		t.Errorf("stream %s %dx%d %d frames", vs.CodecName, vs.Width, vs.Height, vs.FrameCount())
	}
	if d := vs.Seconds(); d < 1.99 || d > 2.01 {
		t.Errorf("duration %.3f s, want 2", d)
	}
	fr := mediatest.Frames(t, out)
	for i := 1; i < len(fr); i++ {
		if fr[i].PTS-fr[i-1].PTS != 3000 { // 90000 / 30
			t.Errorf("frame %d pts step %d", i, fr[i].PTS-fr[i-1].PTS)
		}
	}
	// The first decoded frame is the first captured image (RGBA order and
	// colour conversion right).
	f, err := os.Open(mediatest.ExtractFrame(t, out, 0, dir))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ref, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if p := rgbPSNR(first, ref); p < 30 {
		t.Errorf("first frame PSNR %.1f dB, want at least 30", p)
	}
}
