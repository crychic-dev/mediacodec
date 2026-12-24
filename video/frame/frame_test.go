package frame

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/crychic-dev/mediacodec/internal/testkit/mediatest"
	"github.com/crychic-dev/mediacodec/video"
	"github.com/crychic-dev/mediacodec/video/frame/internal/backend/gocodec"
	"github.com/crychic-dev/mediacodec/video/frame/internal/core"
)

// sample is a test video: what ffmpeg makes of a moving test pattern of
// 320x240 at 30 fps for four seconds with a keyframe every ten frames, so
// that a tenth of the length (0.4 s) lies past the second keyframe.
type sample struct {
	name    string
	ext     string
	encoder string
	args    []string
	// width and height are the display size, upright.
	width, height int
}

var samples = []sample{
	{"mp4-h264", "mp4", "libx264", []string{"-bf", "2"}, 320, 240},
	{"mp4-hevc", "mp4", "libx265", []string{"-tag:v", "hvc1", "-x265-params", "log-level=error:bframes=2"}, 320, 240},
	{"mp4-av1", "mp4", "libsvtav1", []string{"-preset", "10"}, 320, 240},
	{"mov-h264", "mov", "libx264", nil, 320, 240},
	{"webm-vp8", "webm", "libvpx", []string{"-b:v", "1M"}, 320, 240},
	{"webm-vp9", "webm", "libvpx-vp9", []string{"-b:v", "1M"}, 320, 240},
	{"webm-av1", "webm", "libsvtav1", []string{"-preset", "10"}, 320, 240},
	{"mkv-h264", "mkv", "libx264", []string{"-bf", "2"}, 320, 240},
	{"mkv-hevc", "mkv", "libx265", []string{"-x265-params", "log-level=error"}, 320, 240},
	// Phones store portrait video as landscape pictures turned by the
	// track header; ffmpeg's -display_rotation turns counterclockwise.
	{"mp4-rotated-90", "mp4", "libx264", []string{"-display_rotation", "-90"}, 240, 320},
	{"mp4-rotated-180", "mp4", "libx264", []string{"-display_rotation", "180"}, 320, 240},
	{"mp4-rotated-270-mirrored", "mp4", "libx264", []string{"-display_rotation", "90", "-display_hflip"}, 240, 320},
}

// generate makes the sample's file, once per test binary.
func (s sample) generate(t *testing.T) string {
	t.Helper()
	mediatest.RequireFFmpeg(t)
	if !mediatest.HasEncoder(t, s.encoder) {
		t.Skipf("ffmpeg has no %s encoder", s.encoder)
	}
	path := filepath.Join(sampleDir, s.name+"."+s.ext)
	if _, err := os.Stat(path); err == nil {
		return path
	}
	plain := filepath.Join(sampleDir, s.name+".plain."+s.ext)
	args := []string{"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=30", "-t", "4",
		"-pix_fmt", "yuv420p", "-c:v", s.encoder, "-g", "10"}
	var display []string
	for i := 0; i < len(s.args); i++ {
		switch s.args[i] {
		case "-display_rotation":
			display = append(display, s.args[i], s.args[i+1])
			i++
		case "-display_hflip":
			display = append(display, s.args[i])
		default:
			args = append(args, s.args[i])
		}
	}
	args = append(args, plain)
	ffmpeg(t, args...)
	if display == nil {
		if err := os.Rename(plain, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	args = append([]string{"-hide_banner", "-loglevel", "error", "-y"}, display...)
	ffmpeg(t, append(args, "-i", plain, "-c", "copy", path)...)
	return path
}

var sampleDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "videoframe")
	if err != nil {
		panic(err)
	}
	sampleDir = dir
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func ffmpeg(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg %v: %v\n%s", args, err, out)
	}
}

// reference is ffmpeg's frame of path at the given time, turned upright
// as ffmpeg turns it, with the filters given after that.
func reference(t *testing.T, path string, at time.Duration, filters string) image.Image {
	t.Helper()
	out := filepath.Join(t.TempDir(), "ref.png")
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-ss", fmt.Sprintf("%.6f", at.Seconds()), "-i", path, "-frames:v", "1"}
	if filters != "" {
		args = append(args, "-vf", filters)
	}
	ffmpeg(t, append(args, out)...)
	return mediatest.LoadPNG(t, out)
}

// backendNames lists the backends of this platform and the Go one.
func backendNames() []string {
	var names []string
	for _, b := range platformBackends() {
		names = append(names, b.Name)
	}
	return append(names, gocodec.Name)
}

// extractWith runs ExtractFrame with one backend, skipping the test when
// the backend has no decoder for the file on this machine.
func extractWith(t *testing.T, backend, path string, opts Options) (Frame, core.Picture) {
	t.Helper()
	t.Setenv(backendsEnv, backend)
	f, p, err := extract(context.Background(), path, opts)
	if errors.Is(err, video.ErrUnsupported) {
		t.Skipf("no decoder: %v", err)
	}
	if backend != gocodec.Name && err != nil {
		t.Skipf("%s cannot decode the file here: %v", backend, err)
	}
	if err != nil {
		t.Fatal(err)
	}
	return f, p
}

// TestExtractMatchesFFmpeg decodes every sample with every backend and
// compares the frame with ffmpeg's frame at the same time, turned upright
// by ffmpeg.
func TestExtractMatchesFFmpeg(t *testing.T) {
	for _, s := range samples {
		t.Run(s.name, func(t *testing.T) {
			path := s.generate(t)
			for _, backend := range backendNames() {
				t.Run(backend, func(t *testing.T) {
					f, p := extractWith(t, backend, path, Options{})
					t.Logf("frame at %v from %+v", p.At, p.Info)
					if f.Width != s.width || f.Height != s.height {
						t.Errorf("display size %dx%d, want %dx%d", f.Width, f.Height, s.width, s.height)
					}
					if got := f.Image.Rect.Size(); got != image.Pt(s.width, s.height) {
						t.Fatalf("image of %v, want %dx%d", got, s.width, s.height)
					}
					if f.Duration < 3900*time.Millisecond || f.Duration > 4100*time.Millisecond {
						t.Errorf("duration %v, want 4s", f.Duration)
					}
					// The keyframes are 1/3 s apart, so a tenth of the
					// length picks the second one.
					if p.At < 300*time.Millisecond || p.At > 400*time.Millisecond {
						t.Errorf("frame at %v, want the keyframe at 333 ms", p.At)
					}
					ref := reference(t, path, p.At, "")
					if psnr := mediatest.BlockPSNR(f.Image, ref, 1); psnr < 30 {
						t.Errorf("PSNR %.1f dB against ffmpeg's frame at %v, want 30", psnr, p.At)
					} else {
						t.Logf("PSNR %.1f dB", psnr)
					}
				})
			}
		})
	}
}

// TestMaxEdge scales a rotated frame within MaxEdge and compares it with
// ffmpeg's area scaling.
func TestMaxEdge(t *testing.T) {
	s := samples[slices.IndexFunc(samples, func(s sample) bool { return s.name == "mp4-rotated-90" })]
	path := s.generate(t)
	for _, backend := range backendNames() {
		t.Run(backend, func(t *testing.T) {
			f, p := extractWith(t, backend, path, Options{MaxEdge: 160})
			if f.Width != 240 || f.Height != 320 {
				t.Errorf("display size %dx%d, want 240x320", f.Width, f.Height)
			}
			if got := f.Image.Rect.Size(); got != image.Pt(120, 160) {
				t.Fatalf("image of %v, want 120x160", got)
			}
			// Scaled in RGB, as fit scales.
			ref := reference(t, path, p.At, "format=rgb24,scale=120:160:flags=area")
			if psnr := mediatest.BlockPSNR(f.Image, ref, 1); psnr < 28 {
				t.Errorf("PSNR %.1f dB against ffmpeg's scaled frame, want 28", psnr)
			}
		})
	}
}

// TestMaxPixels refuses a picture beyond MaxPixels.
func TestMaxPixels(t *testing.T) {
	path := samples[0].generate(t)
	defer func(n int) { MaxPixels = n }(MaxPixels)
	MaxPixels = 320*240 - 1
	for _, backend := range backendNames() {
		t.Run(backend, func(t *testing.T) {
			t.Setenv(backendsEnv, backend)
			_, _, err := ExtractFrame(context.Background(), path, Options{})
			if !errors.Is(err, ErrTooLarge) {
				t.Fatalf("ExtractFrame = %v, want ErrTooLarge", err)
			}
		})
	}
}

// TestCodedSize reads the picture size from the keyframe of every sample,
// as the Go backend does before it opens a decoder.
func TestCodedSize(t *testing.T) {
	for _, s := range samples[:9] {
		t.Run(s.name, func(t *testing.T) {
			f, err := os.Open(s.generate(t))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			v, err := gocodec.OpenVideo(f)
			if err != nil {
				t.Fatal(err)
			}
			pkt, err := v.Src.ReadPacket()
			if err != nil {
				t.Fatal(err)
			}
			w, h, ok := core.CodedSize(v.Src.Codec(), pkt.Data)
			if !ok || w != 320 || h != 240 {
				t.Fatalf("codedSize = %dx%d %v, want 320x240", w, h, ok)
			}
		})
	}
}

// TestBrokenFiles hands every backend truncated and corrupted files: they
// may fail, but must neither panic nor hang.
func TestBrokenFiles(t *testing.T) {
	dir := t.TempDir()
	var files []string
	for _, s := range []sample{samples[0], samples[5], samples[8]} {
		data, err := os.ReadFile(s.generate(t))
		if err != nil {
			t.Fatal(err)
		}
		variants := map[string][]byte{
			"head":     data[:min(len(data), 64)],
			"half":     data[:len(data)/2],
			"zeroed":   append(slices.Clone(data[:len(data)/3]), make([]byte, len(data)-len(data)/3)...),
			"scramble": scramble(data),
			"empty":    nil,
		}
		for name, b := range variants {
			path := filepath.Join(dir, s.name+"-"+name+"."+s.ext)
			if err := os.WriteFile(path, b, 0o644); err != nil {
				t.Fatal(err)
			}
			files = append(files, path)
		}
	}
	for _, backend := range backendNames() {
		t.Run(backend, func(t *testing.T) {
			t.Setenv(backendsEnv, backend)
			for _, path := range files {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				f, _, err := ExtractFrame(ctx, path, Options{MaxEdge: 64})
				cancel()
				if errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("%s: no answer within 20 s", filepath.Base(path))
				}
				if err == nil && (f.Image == nil || f.Image.Rect.Empty()) {
					t.Errorf("%s: no error and no image", filepath.Base(path))
				}
			}
		})
	}
}

// scramble overwrites every 97th byte after the first kilobyte.
func scramble(data []byte) []byte {
	out := slices.Clone(data)
	for i := 1024; i < len(out); i += 97 {
		out[i] ^= 0x5a
	}
	return out
}

func TestNotAFile(t *testing.T) {
	if _, _, err := ExtractFrame(context.Background(), t.TempDir(), Options{}); err == nil {
		t.Error("a directory was accepted")
	}
	if _, _, err := ExtractFrame(context.Background(), filepath.Join(t.TempDir(), "missing.mp4"), Options{}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
	t.Setenv(backendsEnv, gocodec.Name)
	path := filepath.Join(t.TempDir(), "text.mp4")
	os.WriteFile(path, []byte("not a video at all"), 0o644)
	if _, _, err := ExtractFrame(context.Background(), path, Options{}); err == nil {
		t.Error("a text file was accepted")
	}
}

func TestBackendsEnv(t *testing.T) {
	t.Setenv(backendsEnv, " Mediacodec , unknown,mediacodec")
	if b := backends(); len(b) != 1 || b[0].Name != gocodec.Name {
		t.Errorf("backends() = %v", b)
	}
	t.Setenv(backendsEnv, "")
	if b := backends(); len(b) != len(platformBackends())+1 || b[len(b)-1].Name != gocodec.Name {
		t.Errorf("backends() = %v, want the platform's then the Go one", b)
	}
	t.Setenv(backendsEnv, "unknown")
	if _, _, err := ExtractFrame(context.Background(), samples[0].generate(t), Options{}); err == nil {
		t.Error("no backend, yet a frame")
	}
}

func TestOrient(t *testing.T) {
	// 3x2: a b c / d e f, one pixel value each.
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	for i := range 6 {
		src.Pix[i*4] = byte('a' + i)
	}
	for _, c := range []struct {
		rotation int
		mirror   bool
		w        int
		want     string
	}{
		{0, false, 3, "abcdef"},
		{90, false, 2, "daebfc"},
		{180, false, 3, "fedcba"},
		{270, false, 2, "cfbead"},
		{0, true, 3, "cbafed"},
		{90, true, 2, "fcebda"},
		{-90, false, 2, "cfbead"},
	} {
		dst := core.Orient(src, c.rotation, c.mirror)
		var got []byte
		for i := 0; i < len(dst.Pix); i += 4 {
			got = append(got, dst.Pix[i])
		}
		if dst.Rect.Dx() != c.w || string(got) != c.want {
			t.Errorf("core.Orient(%d, %v) = %d wide %q, want %d wide %q", c.rotation, c.mirror, dst.Rect.Dx(), got, c.w, c.want)
		}
	}
}

func TestFit(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for i := range src.Pix {
		src.Pix[i] = byte(i / 4 * 10) // pixel x+4y has the value 10*(x+4y)
	}
	dst := core.Fit(src, 2)
	// Each output pixel averages a 2x2 block: (0+10+40+50)/4 = 25 and
	// (20+30+60+70)/4 = 45.
	if dst.Rect.Size() != image.Pt(2, 1) || dst.Pix[0] != 25 || dst.Pix[4] != 45 {
		t.Errorf("fit = %v %v", dst.Rect, dst.Pix)
	}
	if core.Fit(src, 4) != src || core.Fit(src, 0) != src {
		t.Error("an image that fits was copied")
	}
}
