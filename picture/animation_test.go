package picture

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"io"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
	"github.com/crychic-dev/mediacodec/picture/internal/backend/gocodec"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// The animation tests build GIF, APNG and WebP files frame by frame,
// with known placement, blending and disposal, and compare what each
// backend composites against a reference compositor here and against
// ffmpeg's decode of the same file. ffmpeg also writes animations of
// its own, whose frames are compared with its decode.

// eachAnimator runs fn for every backend that animates mime, each alone.
func eachAnimator(t *testing.T, mime string, fn func(t *testing.T, bs []core.Backend)) {
	t.Helper()
	for _, b := range append(platform[:len(platform):len(platform)], gocodec.Backend{}) {
		t.Run(b.Name(), func(t *testing.T) {
			if len(animators([]core.Backend{b}, mime)) == 0 {
				t.Skipf("%s does not animate %s on this machine", b.Name(), mime)
			}
			fn(t, []core.Backend{b})
		})
	}
}

// stored is a frame as a file stores it: a picture placed on the canvas,
// how it blends, what becomes of it, and its delay.
type stored struct {
	img     *image.NRGBA
	at      image.Point
	over    bool
	dispose core.Disposal
	delay   time.Duration
}

// block is a w x h frame of colour c with a transparent hole in its
// middle quarter, when hole is set.
func block(w, h int, c color.NRGBA, hole bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			if hole && x >= w/4 && x < 3*w/4 && y >= h/4 && y < 3*h/4 {
				continue
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

var (
	opaqueRed   = color.NRGBA{255, 0, 0, 255}
	opaqueGreen = color.NRGBA{0, 255, 0, 255}
	opaqueBlue  = color.NRGBA{0, 0, 255, 255}
	opaqueWhite = color.NRGBA{255, 255, 255, 255}
	opaqueBlack = color.NRGBA{0, 0, 0, 255}
)

// compose is the reference compositor: the canvases a viewer shows for
// frames on a w x h canvas, premultiplied. Frames hold alpha 0 or 255
// only, so blending over keeps the opaque pixels of the frame.
func compose(w, h int, frames []stored) []*image.RGBA {
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	var out []*image.RGBA
	var prev *image.RGBA
	var last stored
	for i, f := range frames {
		if i > 0 {
			r := image.Rectangle{Min: last.at, Max: last.at.Add(last.img.Rect.Size())}.Intersect(canvas.Rect)
			for y := r.Min.Y; y < r.Max.Y; y++ {
				for x := r.Min.X; x < r.Max.X; x++ {
					switch last.dispose {
					case core.DisposeBackground:
						canvas.SetRGBA(x, y, color.RGBA{})
					case core.DisposePrevious:
						canvas.SetRGBA(x, y, prev.RGBAAt(x, y))
					}
				}
			}
		}
		prev = image.NewRGBA(canvas.Rect)
		copy(prev.Pix, canvas.Pix)
		for y := range f.img.Rect.Dy() {
			for x := range f.img.Rect.Dx() {
				cx, cy := f.at.X+x, f.at.Y+y
				if !image.Pt(cx, cy).In(canvas.Rect) {
					continue
				}
				c := f.img.NRGBAAt(x, y)
				if c.A == 0 && f.over {
					continue
				}
				canvas.SetRGBA(cx, cy, color.RGBAModel.Convert(c).(color.RGBA))
			}
		}
		snap := image.NewRGBA(canvas.Rect)
		copy(snap.Pix, canvas.Pix)
		out = append(out, snap)
		last = f
	}
	return out
}

// animationCases are the frame sequences every format is built with:
// frames over part of the canvas, holes, each disposal, and the delays
// browsers raise.
func animationCases() []struct {
	name   string
	w, h   int
	frames []stored
} {
	return []struct {
		name   string
		w, h   int
		frames []stored
	}{
		{"dispose", 64, 48, []stored{
			{img: block(64, 48, opaqueRed, false), over: true, delay: 0},
			{img: block(16, 16, opaqueGreen, true), at: image.Pt(8, 8), over: true, dispose: core.DisposeBackground, delay: 10 * time.Millisecond},
			{img: block(20, 10, opaqueBlue, false), at: image.Pt(30, 20), over: true, dispose: core.DisposePrevious, delay: 20 * time.Millisecond},
			{img: block(12, 12, opaqueWhite, true), at: image.Pt(36, 18), over: true, delay: 50 * time.Millisecond},
			{img: block(10, 10, opaqueBlack, false), at: image.Pt(2, 30), over: true, dispose: core.DisposePrevious, delay: 70 * time.Millisecond},
			{img: block(64, 4, opaqueGreen, false), at: image.Pt(0, 44), over: true, delay: 1 * time.Second},
		}},
		{"transparent start", 33, 21, []stored{
			{img: block(10, 8, opaqueBlue, true), at: image.Pt(4, 2), over: true, dispose: core.DisposePrevious, delay: 30 * time.Millisecond},
			{img: block(33, 21, opaqueWhite, true), over: true, dispose: core.DisposeBackground, delay: 30 * time.Millisecond},
			{img: block(6, 6, opaqueRed, false), at: image.Pt(26, 14), over: true, delay: 40 * time.Millisecond},
		}},
	}
}

// browserDelay is the delay browsers show a frame for.
func browserDelay(d time.Duration) time.Duration {
	if d <= 10*time.Millisecond {
		return 100 * time.Millisecond
	}
	return d
}

// makeGIF writes frames as a GIF that plays loops times (0 forever, 1
// without a NETSCAPE extension).
func makeGIF(t testing.TB, w, h, loops int, frames []stored) []byte {
	t.Helper()
	pal := color.Palette{color.RGBA{}, color.RGBA(opaqueRed), color.RGBA(opaqueGreen), color.RGBA(opaqueBlue), color.RGBA(opaqueWhite), color.RGBA(opaqueBlack)}
	g := &gif.GIF{Config: image.Config{ColorModel: pal, Width: w, Height: h}, BackgroundIndex: 0}
	switch loops {
	case 0:
		g.LoopCount = 0
	case 1:
		g.LoopCount = -1
	default:
		g.LoopCount = loops - 1
	}
	for _, f := range frames {
		if !f.over {
			t.Fatal("GIF frames always blend over the canvas")
		}
		p := image.NewPaletted(f.img.Rect.Add(f.at), pal)
		for y := range f.img.Rect.Dy() {
			for x := range f.img.Rect.Dx() {
				c := f.img.NRGBAAt(x, y)
				if c.A == 0 {
					continue
				}
				p.SetColorIndex(f.at.X+x, f.at.Y+y, uint8(pal.Index(color.RGBA(c))))
			}
		}
		g.Image = append(g.Image, p)
		g.Delay = append(g.Delay, int(f.delay/(10*time.Millisecond)))
		g.Disposal = append(g.Disposal, map[core.Disposal]byte{core.DisposeNone: gif.DisposalNone, core.DisposeBackground: gif.DisposalBackground, core.DisposePrevious: gif.DisposalPrevious}[f.dispose])
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// rgbaIDAT is the zlib stream of an 8-bit RGBA PNG holding img.
func rgbaIDAT(t testing.TB, img *image.NRGBA) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zlib.NewWriter(&b)
	for y := range img.Rect.Dy() {
		z.Write([]byte{0})
		z.Write(img.Pix[y*img.Stride : y*img.Stride+4*img.Rect.Dx()])
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// makeAPNG writes frames as an 8-bit RGBA APNG that plays loops times.
// With hidden set, the default image is a black picture that is not a
// frame of the animation.
func makeAPNG(t testing.TB, w, h, loops int, frames []stored, hidden bool) []byte {
	t.Helper()
	ihdr := binary.BigEndian.AppendUint32(nil, uint32(w))
	ihdr = binary.BigEndian.AppendUint32(ihdr, uint32(h))
	ihdr = append(ihdr, 8, 6, 0, 0, 0)
	out := []byte("\x89PNG\r\n\x1a\n")
	out = append(out, pngChunk("IHDR", ihdr)...)
	actl := binary.BigEndian.AppendUint32(nil, uint32(len(frames)))
	out = append(out, pngChunk("acTL", binary.BigEndian.AppendUint32(actl, uint32(loops)))...)
	if hidden {
		out = append(out, pngChunk("IDAT", rgbaIDAT(t, block(w, h, opaqueBlack, false)))...)
	}
	seq := uint32(0)
	for i, f := range frames {
		fctl := binary.BigEndian.AppendUint32(nil, seq)
		seq++
		for _, v := range []int{f.img.Rect.Dx(), f.img.Rect.Dy(), f.at.X, f.at.Y} {
			fctl = binary.BigEndian.AppendUint32(fctl, uint32(v))
		}
		fctl = binary.BigEndian.AppendUint16(fctl, uint16(f.delay/time.Millisecond))
		fctl = binary.BigEndian.AppendUint16(fctl, 1000)
		blend := byte(0)
		if f.over {
			blend = 1
		}
		fctl = append(fctl, map[core.Disposal]byte{core.DisposeNone: 0, core.DisposeBackground: 1, core.DisposePrevious: 2}[f.dispose], blend)
		out = append(out, pngChunk("fcTL", fctl)...)
		data := rgbaIDAT(t, f.img)
		if i == 0 && !hidden {
			if f.at != (image.Point{}) || f.img.Rect.Size() != image.Pt(w, h) {
				t.Fatal("an APNG's default image covers the canvas")
			}
			out = append(out, pngChunk("IDAT", data)...)
			continue
		}
		// Split the data over two chunks, as encoders may.
		for _, part := range [][]byte{data[:len(data)/2], data[len(data)/2:]} {
			out = append(out, pngChunk("fdAT", append(binary.BigEndian.AppendUint32(nil, seq), part...))...)
			seq++
		}
	}
	return append(out, pngChunk("IEND", nil)...)
}

// webpChunk is a RIFF chunk.
func webpChunk(typ string, data []byte) []byte {
	out := append([]byte(typ), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(data)))
	out = append(out, data...)
	if len(data)%2 == 1 {
		out = append(out, 0)
	}
	return out
}

func put24(b []byte, v int) []byte { return append(b, byte(v), byte(v>>8), byte(v>>16)) }

// makeWebP writes frames as an animated WebP that plays loops times;
// ffmpeg's libwebp encodes each frame losslessly (or lossily with alpha,
// with lossy set), and the frames are wrapped in ANMF chunks here.
func makeWebP(t testing.TB, w, h, loops int, frames []stored, lossy bool) []byte {
	t.Helper()
	dir := testutil.TempDir(t)
	vp8x := []byte{1<<4 | 1<<1, 0, 0, 0}
	vp8x = put24(put24(vp8x, w-1), h-1)
	body := append([]byte("WEBP"), webpChunk("VP8X", vp8x)...)
	anim := binary.LittleEndian.AppendUint32(nil, 0xffffffff) // white background, which viewers ignore
	body = append(body, webpChunk("ANIM", binary.LittleEndian.AppendUint16(anim, uint16(loops)))...)
	for i, f := range frames {
		if f.dispose == core.DisposePrevious {
			t.Fatal("WebP has no disposal to the previous frame")
		}
		if f.at.X%2 != 0 || f.at.Y%2 != 0 {
			t.Fatal("WebP frames start at even offsets")
		}
		in, out := filepath.Join(dir, fmt.Sprintf("f%d.png", i)), filepath.Join(dir, fmt.Sprintf("f%d.webp", i))
		testutil.WriteFile(t, in, encodePNG(t, f.img))
		args := []string{"-hide_banner", "-loglevel", "error", "-y", "-i", in, "-c:v", "libwebp"}
		if lossy {
			args = append(args, "-quality", "90")
		} else {
			args = append(args, "-lossless", "1")
		}
		if o, err := testutil.Command("ffmpeg", append(args, out)...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v\n%s", err, o)
		}
		still := testutil.ReadFile(t, out)
		// The still file's chunks after its VP8X, if any, are the frame's.
		data := still[12:]
		if string(data[:4]) == "VP8X" {
			data = data[18:]
		}
		anmf := put24(put24(nil, f.at.X/2), f.at.Y/2)
		anmf = put24(put24(anmf, f.img.Rect.Dx()-1), f.img.Rect.Dy()-1)
		anmf = put24(anmf, int(f.delay/time.Millisecond))
		flags := byte(0)
		if !f.over {
			flags |= 2
		}
		if f.dispose == core.DisposeBackground {
			flags |= 1
		}
		anmf = append(anmf, flags)
		body = append(body, webpChunk("ANMF", append(anmf, data...))...)
	}
	return webpChunk("RIFF", body)
}

// ffmpegFrames decodes every frame of the animation in data with ffmpeg,
// premultiplied, and their durations; nil without ffmpeg.
func ffmpegFrames(t *testing.T, name string, data []byte, w, h int) ([]*image.RGBA, []time.Duration) {
	t.Helper()
	if _, err := testutil.LookPath("ffmpeg"); err != nil {
		return nil, nil
	}
	dir := testutil.TempDir(t)
	in, out := filepath.Join(dir, "in."+name), filepath.Join(dir, "out.rgba")
	testutil.WriteFile(t, in, data)
	args := []string{"-hide_banner", "-loglevel", "error", "-y"}
	if name == "gif" || name == "apng" {
		args = append(args, "-ignore_loop", "1")
	}
	args = append(args, "-i", in, "-fps_mode", "passthrough", "-f", "rawvideo", "-pix_fmt", "rgba", out)
	if o, err := testutil.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		// ffmpeg's APNG demuxer refuses a first frame smaller than the
		// canvas, which the APNG specification allows.
		if bytes.Contains(o, []byte("patches welcome")) {
			t.Logf("ffmpeg cannot decode this file: %s", bytes.TrimSpace(o))
			return nil, nil
		}
		t.Fatalf("ffmpeg: %v\n%s", err, o)
	}
	raw := testutil.ReadFile(t, out)
	var frames []*image.RGBA
	for len(raw) >= 4*w*h {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		copy(img.Pix, raw[:4*w*h])
		core.Premultiply(img.Pix)
		frames = append(frames, img)
		raw = raw[4*w*h:]
	}
	if len(raw) != 0 {
		t.Fatalf("ffmpeg wrote %d bytes after the last whole frame", len(raw))
	}
	o, err := testutil.Command("ffprobe", "-v", "error", "-show_entries", "frame=duration_time", "-of", "csv=p=0", in).Output()
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	var ds []time.Duration
	for line := range strings.Lines(string(o)) {
		s, err := strconv.ParseFloat(strings.TrimSpace(line), 64)
		if err != nil {
			ds = append(ds, -1)
			continue
		}
		ds = append(ds, time.Duration(s*float64(time.Second)).Round(time.Millisecond))
	}
	return frames, ds
}

// play returns every frame of the animation, each in a buffer of its
// own, and their delays.
func play(t *testing.T, a *Animation) ([]*image.RGBA, []time.Duration) {
	t.Helper()
	var frames []*image.RGBA
	var ds []time.Duration
	for {
		img, d, err := a.Next(context.Background(), nil)
		if err == io.EOF {
			return frames, ds
		}
		if err != nil {
			t.Fatalf("frame %d: %v", len(frames), err)
		}
		frames = append(frames, img)
		ds = append(ds, d)
	}
}

// maxDiff is the largest difference of one channel between a and b.
func maxDiff(a, b *image.RGBA) int {
	if a.Rect != b.Rect {
		return 256
	}
	m := 0
	for i := range a.Pix {
		m = max(m, diff(a.Pix[i], b.Pix[i]))
	}
	return m
}

// minLossyPSNR bounds lossy WebP frames. Their saturated blocks have
// sharp colour edges, which 4:2:0 chroma blurs, and golang.org/x/image/webp
// upsamples chroma without libwebp's smoothing, a few dB from ffmpeg's
// decode of the same frames. Their alpha is lossless and compared exactly.
const minLossyPSNR = 22

// alphaDiff is the largest difference of alpha between a and b.
func alphaDiff(a, b *image.RGBA) int {
	m := 0
	for i := 3; i < len(a.Pix); i += 4 {
		m = max(m, diff(a.Pix[i], b.Pix[i]))
	}
	return m
}

type animFixture struct {
	name, mime, ext string
	data            []byte
	w, h, loops     int
	want            []stored // nil for ffmpeg's own encodes
	lossy           bool
}

func animFixtures(t *testing.T) []animFixture {
	t.Helper()
	var fs []animFixture
	_, ffmpegErr := testutil.LookPath("ffmpeg")
	for _, c := range animationCases() {
		fs = append(fs,
			animFixture{name: "gif/" + c.name, mime: core.GIF, ext: "gif", data: makeGIF(t, c.w, c.h, 3, c.frames), w: c.w, h: c.h, loops: 3, want: c.frames},
			animFixture{name: "apng/" + c.name, mime: core.APNG, ext: "apng", data: makeAPNG(t, c.w, c.h, 0, c.frames, true), w: c.w, h: c.h, loops: 0, want: c.frames},
		)
		if c.frames[0].at == (image.Point{}) && c.frames[0].img.Rect.Size() == image.Pt(c.w, c.h) {
			fs = append(fs, animFixture{name: "apng/" + c.name + "/default image first", mime: core.APNG, ext: "apng", data: makeAPNG(t, c.w, c.h, 2, c.frames, false), w: c.w, h: c.h, loops: 2, want: c.frames})
		}
		var webpFrames []stored
		for _, f := range c.frames {
			if f.dispose == core.DisposePrevious || f.at.X%2 != 0 || f.at.Y%2 != 0 {
				f.dispose = core.DisposeNone
				f.at = image.Pt(f.at.X&^1, f.at.Y&^1)
			}
			webpFrames = append(webpFrames, f)
		}
		if ffmpegErr == nil && testutil.HasEncoder(t, "libwebp") {
			fs = append(fs,
				animFixture{name: "webp/" + c.name, mime: core.WebP, ext: "webp", data: makeWebP(t, c.w, c.h, 0, webpFrames, false), w: c.w, h: c.h, loops: 0, want: webpFrames},
				animFixture{name: "webp/" + c.name + "/lossy", mime: core.WebP, ext: "webp", data: makeWebP(t, c.w, c.h, 5, webpFrames, true), w: c.w, h: c.h, loops: 5, want: webpFrames, lossy: true},
			)
		}
	}
	// A source-blended frame replaces what is under it, holes included.
	src := []stored{
		{img: block(40, 30, opaqueRed, false), delay: 40 * time.Millisecond},
		{img: block(20, 20, opaqueBlue, true), at: image.Pt(10, 4), delay: 40 * time.Millisecond},
		{img: block(10, 10, opaqueGreen, true), at: image.Pt(2, 2), over: true, dispose: core.DisposeBackground, delay: 40 * time.Millisecond},
	}
	fs = append(fs, animFixture{name: "apng/source blend", mime: core.APNG, ext: "apng", data: makeAPNG(t, 40, 30, 1, src, false), w: 40, h: 30, loops: 1, want: src})
	if ffmpegErr == nil && testutil.HasEncoder(t, "libwebp") {
		fs = append(fs, animFixture{name: "webp/source blend", mime: core.WebP, ext: "webp", data: makeWebP(t, 40, 30, 1, src, false), w: 40, h: 30, loops: 1, want: src})
	}
	if ffmpegErr != nil {
		return fs
	}
	// ffmpeg's own encoders, which store changed rectangles with
	// transparency and choose blending and disposal themselves.
	dir := testutil.TempDir(t)
	encode := func(name, mime, ext string, loops int, lossy bool, args ...string) {
		out := filepath.Join(dir, strings.ReplaceAll(name, "/", "-")+"."+ext)
		all := append([]string{"-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size=96x64:rate=10:duration=1.2"}, args...)
		if o, err := testutil.Command("ffmpeg", append(all, out)...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg %s: %v\n%s", name, err, o)
		}
		fs = append(fs, animFixture{name: name, mime: mime, ext: ext, data: testutil.ReadFile(t, out), w: 96, h: 64, loops: loops, lossy: lossy})
	}
	encode("gif/ffmpeg", core.GIF, "gif", 0, false, "-vf", "split[a][b];[a]palettegen=reserve_transparent=1[p];[b][p]paletteuse", "-loop", "0")
	encode("apng/ffmpeg", core.APNG, "apng", 0, false, "-c:v", "apng", "-pred", "mixed", "-plays", "0", "-f", "apng")
	if testutil.HasEncoder(t, "libwebp_anim") {
		encode("webp/ffmpeg", core.WebP, "webp", 0, true, "-c:v", "libwebp_anim", "-quality", "90", "-loop", "0")
	}
	return fs
}

func TestAnimationFrames(t *testing.T) {
	ctx := context.Background()
	for _, f := range animFixtures(t) {
		t.Run(f.name, func(t *testing.T) {
			if got := core.Sniff(f.data); got != f.mime {
				t.Fatalf("sniffed %q, want %q", got, f.mime)
			}
			var want []*image.RGBA
			if f.want != nil {
				want = compose(f.w, f.h, f.want)
			}
			ref, refDelays := ffmpegFrames(t, f.ext, f.data, f.w, f.h)
			if want != nil && ref != nil {
				// The reference compositor and ffmpeg agree before either
				// judges a backend.
				if len(ref) != len(want) {
					t.Fatalf("ffmpeg decoded %d frames, the reference %d", len(ref), len(want))
				}
				for i := range want {
					if f.lossy {
						if p := psnr(ref[i], want[i]); p < minLossyPSNR {
							t.Fatalf("frame %d: ffmpeg's decode is %.1f dB from the reference", i, p)
						}
					} else if d := maxDiff(ref[i], want[i]); d > 0 {
						t.Fatalf("frame %d: ffmpeg differs from the reference by %d", i, d)
					}
				}
			}
			if want == nil {
				want = ref
			}
			if want == nil {
				t.Skip("no reference without ffmpeg")
			}
			eachAnimator(t, f.mime, func(t *testing.T, bs []core.Backend) {
				if bs[0].Name() == "glycin" && f.mime == core.WebP && f.lossy && f.want != nil {
					// These files dispose of a frame to the background
					// before an opaque lossy frame; image-webp before
					// image-rs/image-webp@28bed22 (#178) clears the wrong
					// part of the canvas then.
					t.Skip("glycin's image-webp loader corrupts the canvas here (image-rs/image-webp#178)")
				}
				a, err := animate(ctx, bs, core.FromBytes(f.data), DecodeOptions{}.request())
				if err != nil {
					t.Fatal(err)
				}
				defer a.Close()
				if a.Backend().Name != bs[0].Name() {
					t.Errorf("reported backend %q", a.Backend().Name)
				}
				if w, h := a.Size(); w != f.w || h != f.h {
					t.Fatalf("size %dx%d, want %dx%d", w, h, f.w, f.h)
				}
				if n := a.FrameCount(); n != 0 && n != len(want) {
					t.Errorf("FrameCount %d, want %d", n, len(want))
				}
				if a.LoopCount() != f.loops {
					t.Errorf("LoopCount %d, want %d", a.LoopCount(), f.loops)
				}
				frames, delays := play(t, a)
				if len(frames) != len(want) {
					t.Fatalf("played %d frames, want %d", len(frames), len(want))
				}
				for i := range want {
					if f.lossy {
						if p := psnr(frames[i], want[i]); p < minLossyPSNR {
							t.Errorf("frame %d: %.1f dB from the reference", i, p)
						}
						if d := alphaDiff(frames[i], want[i]); d != 0 {
							t.Errorf("frame %d: alpha differs from the reference by %d", i, d)
						}
					} else if d := maxDiff(frames[i], want[i]); d > 1 {
						t.Errorf("frame %d: differs from the reference by %d", i, d)
					}
					switch {
					case f.want != nil:
						if wd := browserDelay(f.want[i].delay); delays[i] != wd {
							t.Errorf("frame %d: delay %v, want %v", i, delays[i], wd)
						}
					case i < len(refDelays) && refDelays[i] > 10*time.Millisecond:
						// ffmpeg raises short delays its own way.
						if delays[i] != refDelays[i] {
							t.Errorf("frame %d: delay %v, ffprobe says %v", i, delays[i], refDelays[i])
						}
					}
				}
				// Rewinding plays the same frames again, into one buffer.
				if err := a.Rewind(); err != nil {
					t.Fatal(err)
				}
				buf := image.NewRGBA(image.Rect(0, 0, f.w, f.h))
				for i := range frames {
					got, _, err := a.Next(ctx, buf)
					if err != nil {
						t.Fatalf("after Rewind, frame %d: %v", i, err)
					}
					if got != buf {
						t.Fatal("Next did not write into the buffer it was given")
					}
					if d := maxDiff(got, frames[i]); d != 0 {
						t.Errorf("after Rewind, frame %d differs by %d", i, d)
					}
				}
				if _, _, err := a.Next(ctx, buf); err != io.EOF {
					t.Errorf("after the last frame: %v, want io.EOF", err)
				}
			})
		})
	}
}

func TestAnimationScaling(t *testing.T) {
	ctx := context.Background()
	c := animationCases()[0]
	data := makeGIF(t, c.w, c.h, 0, c.frames)
	want := compose(c.w, c.h, c.frames)
	eachAnimator(t, core.GIF, func(t *testing.T, bs []core.Backend) {
		a, err := animate(ctx, bs, core.FromBytes(data), DecodeOptions{MaxEdge: 16}.request())
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		fw, fh := core.Fit(c.w, c.h, 16)
		if w, h := a.Size(); w != fw || h != fh {
			t.Fatalf("size %dx%d, want %dx%d", w, h, fw, fh)
		}
		frames, _ := play(t, a)
		if len(frames) != len(want) {
			t.Fatalf("played %d frames, want %d", len(frames), len(want))
		}
		for i, img := range frames {
			if p := psnr(img, core.Shrink(want[i], fw, fh)); p < 30 {
				t.Errorf("frame %d: %.1f dB from the scaled reference", i, p)
			}
		}
	})
}

func TestAnimationLimits(t *testing.T) {
	ctx := context.Background()
	c := animationCases()[0]
	for _, f := range []struct {
		name, mime string
		data       []byte
	}{
		{"gif", core.GIF, makeGIF(t, c.w, c.h, 0, c.frames)},
		{"apng", core.APNG, makeAPNG(t, c.w, c.h, 0, c.frames, false)},
	} {
		t.Run(f.name, func(t *testing.T) {
			eachAnimator(t, f.mime, func(t *testing.T, bs []core.Backend) {
				if _, err := animate(ctx, bs, core.FromBytes(f.data), DecodeOptions{MaxPixels: int64(c.w*c.h - 1)}.request()); !errors.Is(err, ErrTooLarge) {
					t.Errorf("one pixel over: %v, want ErrTooLarge", err)
				}
				a, err := animate(ctx, bs, core.FromBytes(f.data), DecodeOptions{MaxPixels: int64(c.w * c.h)}.request())
				if err != nil {
					t.Fatalf("at the limit: %v", err)
				}
				a.Close()
			})
		})
	}
	// The chain stops at the first refusal for size.
	if _, err := OpenAnimation(ctx, gifHeader(65535, 65535), DecodeOptions{}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a GIF declaring 65535x65535: %v, want ErrTooLarge", err)
	}
	// A frame larger than the canvas is refused by its own size.
	big := gifHeader(4, 4)
	binary.LittleEndian.PutUint16(big[13+6+5:], 60000)
	binary.LittleEndian.PutUint16(big[13+6+7:], 60000)
	eachAnimator(t, core.GIF, func(t *testing.T, bs []core.Backend) {
		if a, err := animate(ctx, bs, core.FromBytes(big), DecodeOptions{MaxPixels: 1 << 20}.request()); err == nil {
			_, _, err = a.Next(ctx, nil)
			a.Close()
			if err == nil {
				t.Error("decoded a 60000x60000 frame under a limit of 1<<20 pixels")
			}
		}
	})
}

// TestAnimationStill plays still pictures of the animated formats as one
// frame.
func TestAnimationStill(t *testing.T) {
	ctx := context.Background()
	src := smooth(fixtureW, fixtureH)
	for _, f := range fixtures(t) {
		if f.mime == core.JPEG || f.mime == core.BMP || f.mime == core.AVIF || f.mime == core.HEIC {
			continue
		}
		t.Run(f.name, func(t *testing.T) {
			eachAnimator(t, f.mime, func(t *testing.T, bs []core.Backend) {
				a, err := animate(ctx, bs, core.FromBytes(f.data), DecodeOptions{}.request())
				if err != nil {
					t.Fatal(err)
				}
				defer a.Close()
				if n := a.FrameCount(); n != 0 && n != 1 {
					t.Errorf("FrameCount %d, want 1", n)
				}
				if a.LoopCount() != 1 && a.LoopCount() != 0 {
					t.Errorf("LoopCount %d", a.LoopCount())
				}
				frames, _ := play(t, a)
				if len(frames) != 1 {
					t.Fatalf("played %d frames", len(frames))
				}
				if p := psnr(frames[0], f.want); p < f.minPSNR {
					t.Errorf("%.1f dB from the source", p)
				}
			})
		})
	}
	if _, err := OpenAnimation(ctx, encodeJPEG(t, src, 90), DecodeOptions{}); !errors.Is(err, image.ErrFormat) {
		t.Errorf("JPEG: %v, want image.ErrFormat", err)
	}
}

func TestAnimationFile(t *testing.T) {
	ctx := context.Background()
	c := animationCases()[0]
	for _, f := range []struct {
		ext  string
		data []byte
	}{
		{"gif", makeGIF(t, c.w, c.h, 0, c.frames)},
		{"png", makeAPNG(t, c.w, c.h, 0, c.frames, false)},
	} {
		path := fileOf(t, "in."+f.ext, f.data)
		if path == "" {
			t.Skip("no file system")
		}
		fromBytes, err := OpenAnimation(ctx, f.data, DecodeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		want, _ := play(t, fromBytes)
		fromBytes.Close()
		a, err := OpenAnimationFile(ctx, path, DecodeOptions{})
		if err != nil {
			t.Fatalf("%s: %v", f.ext, err)
		}
		got, _ := play(t, a)
		a.Close()
		if len(got) != len(want) {
			t.Fatalf("%s: %d frames from the file, %d from the bytes", f.ext, len(got), len(want))
		}
		for i := range want {
			if d := maxDiff(got[i], want[i]); d > 0 {
				t.Errorf("%s: frame %d differs by %d", f.ext, i, d)
			}
		}
	}
}

func TestAnimationClosed(t *testing.T) {
	c := animationCases()[0]
	a, err := OpenAnimation(context.Background(), makeGIF(t, c.w, c.h, 0, c.frames), DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
	if _, _, err := a.Next(context.Background(), nil); err == nil {
		t.Error("Next after Close succeeded")
	}
	if err := a.Rewind(); err == nil {
		t.Error("Rewind after Close succeeded")
	}
	if _, err := OpenAnimation(context.Background(), nil, DecodeOptions{}); !errors.Is(err, image.ErrFormat) {
		t.Errorf("no data: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := OpenAnimation(ctx, makeGIF(t, c.w, c.h, 0, c.frames), DecodeOptions{}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestAnimationLoops(t *testing.T) {
	c := animationCases()[1]
	for _, loops := range []int{0, 1, 2, 7} {
		data := makeGIF(t, c.w, c.h, loops, c.frames)
		for _, src := range []*core.Source{core.FromBytes(data), {MIME: core.GIF, Header: data[:64], Path: "header only"}} {
			if got, _ := gocodec.Describe(src); got != loops {
				t.Errorf("GIF playing %d times: Describe says %d", loops, got)
			}
		}
		apng := makeAPNG(t, c.w, c.h, loops, c.frames, true)
		if got, frames := gocodec.Describe(core.FromBytes(apng)); got != loops || frames != len(c.frames) {
			t.Errorf("APNG playing %d times: Describe says %d times, %d frames", loops, got, frames)
		}
	}
}

// TestAnimationMalformed plays broken animations: no call may panic or
// hand out a frame of the wrong size.
func TestAnimationMalformed(t *testing.T) {
	ctx := context.Background()
	var inputs [][]byte
	for _, f := range animFixtures(t) {
		for _, n := range []int{8, 13, 30, 40, len(f.data) / 3, len(f.data) / 2, len(f.data) - 1} {
			if n > 0 && n < len(f.data) {
				inputs = append(inputs, f.data[:n])
			}
		}
		flipped := bytes.Clone(f.data)
		for i := 20; i < len(flipped); i += 61 {
			flipped[i] ^= 0x5a
		}
		inputs = append(inputs, flipped)
	}
	for _, b := range append(platform[:len(platform):len(platform)], gocodec.Backend{}) {
		t.Run(b.Name(), func(t *testing.T) {
			bs := []core.Backend{b}
			for _, data := range inputs {
				src := core.FromBytes(data)
				if len(animators(bs, src.MIME)) == 0 {
					continue
				}
				a, err := animate(ctx, bs, src, DecodeOptions{MaxEdge: 64, MaxPixels: 1 << 20}.request())
				if err != nil {
					continue
				}
				w, h := a.Size()
				for range 100 {
					img, _, err := a.Next(ctx, nil)
					if err != nil {
						break
					}
					if img.Rect != image.Rect(0, 0, w, h) {
						t.Errorf("a frame of %v from an animation of %dx%d", img.Rect, w, h)
					}
				}
				a.Close()
			}
		})
	}
}

func FuzzAnimation(f *testing.F) {
	if runtime.GOOS == "js" {
		f.Skip("a browser has no file system for the seed corpus; TestAnimationMalformed covers the seeds")
	}
	c := animationCases()[0]
	f.Add(makeGIF(f, c.w, c.h, 0, c.frames))
	f.Add(makeAPNG(f, c.w, c.h, 0, c.frames, true))
	f.Fuzz(func(t *testing.T, data []byte) {
		a, err := OpenAnimation(context.Background(), data, DecodeOptions{MaxEdge: 64, MaxPixels: 1 << 20})
		if err != nil {
			return
		}
		defer a.Close()
		for range 50 {
			img, _, err := a.Next(context.Background(), nil)
			if err != nil {
				return
			}
			if img.Rect.Dx() > 64 || img.Rect.Dy() > 64 {
				t.Fatalf("a frame of %v", img.Rect)
			}
		}
	})
}

func TestAnimators(t *testing.T) {
	for _, mime := range []string{"image/gif", "image/png", "image/apng", "image/vnd.mozilla.apng", "image/webp"} {
		as := Animators(mime)
		if len(as) == 0 || as[len(as)-1].Name != gocodec.Name {
			t.Errorf("Animators(%q) = %v, want the Go backend last", mime, as)
		}
	}
	if as := Animators("image/jpeg"); len(as) != 0 {
		t.Errorf("Animators(image/jpeg) = %v", as)
	}
	t.Logf("animators: gif %v, apng %v, webp %v", Animators("image/gif"), Animators("image/apng"), Animators("image/webp"))
}

func TestGlycinScaledAnimationUsesNoScratchBuffer(t *testing.T) {
	var glycinBackend core.Backend
	for _, b := range platform {
		if b.Name() == "glycin" {
			glycinBackend = b
			break
		}
	}
	if glycinBackend == nil || len(animators([]core.Backend{glycinBackend}, core.GIF)) == 0 {
		t.Skip("glycin does not animate GIF on this machine")
	}
	c := animationCases()[0] // 64x48
	data := makeGIF(t, c.w, c.h, 0, c.frames)
	a, err := animate(context.Background(), []core.Backend{glycinBackend}, core.FromBytes(data), DecodeOptions{MaxEdge: 32}.request())
	if err != nil {
		t.Fatalf("animate: %v", err)
	}
	defer a.Close()

	if a.scratch != nil {
		t.Fatalf("glycin scaled animation allocated a full-size Go scratch buffer (%v)", a.scratch.Rect)
	}
	if w, h := a.Size(); w != 32 || h != 24 {
		t.Fatalf("Size() = %dx%d, want 32x24", w, h)
	}
	px, _, err := a.Next(context.Background(), nil)
	if err != nil || px == nil || px.Rect != image.Rect(0, 0, 32, 24) {
		t.Fatalf("first Next = %v, %v; want 32x24", px, err)
	}
	if err := a.Rewind(); err != nil {
		t.Fatalf("Rewind: %v", err)
	}
	px2, _, err := a.Next(context.Background(), nil)
	if err != nil || px2 == nil || px2.Rect != image.Rect(0, 0, 32, 24) {
		t.Fatalf("Next after Rewind = %v, %v; want 32x24", px2, err)
	}
}
