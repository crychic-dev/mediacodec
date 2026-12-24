package video_test

import (
	"context"
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video"
)

func TestProbe(t *testing.T) {
	caps, err := video.Probe(context.Background())
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if caps == nil {
		t.Fatal("Probe returned a nil slice; want an empty slice when nothing is available")
	}
	for _, c := range caps {
		t.Logf("%s %s %s hardware=%v", c.Backend, c.Codec, c.Direction, c.Hardware)
	}
	// Go backends follow the platform backends even with an explicit selection.
	goBackend := map[string]bool{}
	for _, b := range codec.GoBackends() {
		goBackend[b.Name()] = true
	}
	platform := caps
	for i, c := range caps {
		if goBackend[c.Backend] {
			platform = caps[:i]
			break
		}
	}
	want := []video.Capability{
		{Backend: "govpx", Codec: video.VP8, Direction: video.Decode, MaxWidth: 8192, MaxHeight: 8192},
		{Backend: "govpx", Codec: video.VP8, Direction: video.Encode, MaxWidth: 8192, MaxHeight: 8192},
		{Backend: "govpx", Codec: video.VP9, Direction: video.Decode, MaxWidth: 8192, MaxHeight: 8192},
		{Backend: "govpx", Codec: video.VP9, Direction: video.Encode, MaxWidth: 8192, MaxHeight: 8192},
	}
	if (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") && runtime.GOOS != "js" {
		want = append(want, video.Capability{Backend: "dav1d", Codec: video.AV1, Direction: video.Decode, MaxWidth: 8192, MaxHeight: 8192})
	}
	for backend, c := range map[string]string{"openh264": video.H264, "libde265": video.HEVC} {
		if goBackend[backend] {
			want = append(want, video.Capability{Backend: backend, Codec: c, Direction: video.Decode, MaxWidth: 8192, MaxHeight: 8192})
		}
	}
	if list := os.Getenv("MEDIACODEC_BACKENDS"); strings.TrimSpace(list) != "" {
		selected := map[string]bool{}
		for _, name := range strings.Split(list, ",") {
			selected[strings.ToLower(strings.TrimSpace(name))] = true
		}
		want = slices.DeleteFunc(want, func(c video.Capability) bool { return !selected[c.Backend] })
	}
	byName := func(a, b video.Capability) int {
		return strings.Compare(a.Backend+a.Codec+a.Direction.String(), b.Backend+b.Codec+b.Direction.String())
	}
	goCaps := slices.Clone(caps[len(platform):])
	slices.SortFunc(goCaps, byName)
	slices.SortFunc(want, byName)
	if !slices.Equal(goCaps, want) {
		t.Errorf("the Go backends' capabilities after the platform's:\n%+v\nwant\n%+v", goCaps, want)
	}
	caps = platform
	switch {
	case runtime.GOOS == "darwin" && runtime.GOARCH == "arm64":
		type key struct {
			codec video.Codec
			dir   video.Direction
		}
		want := map[key]bool{}
		for _, c := range []video.Codec{video.H264, video.HEVC} {
			want[key{c, video.Decode}] = false
			want[key{c, video.Encode}] = false
		}
		for _, c := range caps {
			if c.Backend == "videotoolbox" && c.Hardware {
				want[key{c.Codec, c.Direction}] = true
			}
		}
		for k, found := range want {
			if !found {
				t.Errorf("expected videotoolbox hardware %s for %s on Apple Silicon", k.dir, k.codec)
			}
		}
	case runtime.GOOS == "android":
		// Every entry comes from MediaCodec and names a hardware codec (an
		// emulator, with software codecs only, lists none).
		for _, c := range caps {
			if c.Backend != "mediacodec" || !c.Hardware {
				t.Errorf("unexpected capability on android: %+v", c)
			}
		}
	case runtime.GOOS == "linux":
		// With no GPU, no libva, no libvpl and no NVIDIA driver the list
		// has no video; with one, every entry comes from a Linux backend.
		for _, c := range caps {
			if !(c.Backend == "vaapi" || c.Backend == "nvidia" || c.Backend == "vpl") || !c.Hardware {
				t.Errorf("unexpected capability on linux: %+v", c)
			}
		}
	case runtime.GOOS == "windows" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64"):
		// Hardware depends on the machine; only the backend identity is
		// fixed. The NVIDIA backend exists on amd64 only.
		for _, c := range caps {
			nvidia := c.Backend == "nvidia" && runtime.GOARCH == "amd64"
			if (c.Backend != "mediafoundation" && !nvidia) || !c.Hardware {
				t.Errorf("unexpected capability on windows: %+v", c)
			}
		}
	case runtime.GOOS == "js":
		// What the browser reports a hardware video codec for; nothing
		// under Node.js, which has no WebCodecs.
		for _, c := range caps {
			if c.Backend != "webcodecs" || !c.Hardware {
				t.Errorf("unexpected capability in the browser: %+v", c)
			}
		}
	case runtime.GOOS != "darwin":
		if len(caps) != 0 {
			t.Errorf("no backend exists for %s yet, but Probe returned %d capabilities", runtime.GOOS, len(caps))
		}
	}
}

func TestUnsupportedCodec(t *testing.T) {
	ctx := context.Background()
	// An unknown codec value is unsupported everywhere; AV1 decoding is
	// unsupported where no backend decodes it (dav1d is absent outside
	// amd64 and arm64 and in the browser), and AV1 encoding wherever
	// Probe lists no hardware for it.
	unknown := video.Codec("mpeg2")
	_, err := video.NewDecoder(ctx, unknown)
	if err == nil {
		t.Fatal("expected an error for decoding an unknown codec")
	}
	if !errors.Is(err, video.ErrUnsupported) {
		t.Fatalf("error does not match ErrUnsupported: %v", err)
	}
	var ue *video.UnsupportedError
	if !errors.As(err, &ue) {
		t.Fatalf("error is not *UnsupportedError: %T %v", err, err)
	}
	if ue.Codec != unknown || ue.Direction != video.Decode || ue.Reason == "" {
		t.Fatalf("unexpected UnsupportedError contents: %+v", ue)
	}
	t.Log(err)

	if dec, err := video.NewDecoder(ctx, video.AV1); err == nil {
		dec.Close()
	} else {
		if !errors.As(err, &ue) || !errors.Is(err, video.ErrUnsupported) || ue.Codec != video.AV1 || ue.Direction != video.Decode {
			t.Fatalf("AV1 decode: unexpected error %v", err)
		}
		t.Log(err)
	}

	if hasHardware(t, video.AV1, video.Encode) {
		return
	}
	_, err = video.NewEncoder(ctx, video.AV1, 640, 480)
	if !errors.As(err, &ue) {
		t.Fatalf("AV1 encode: error is not *UnsupportedError: %T %v", err, err)
	}
	if !errors.Is(err, video.ErrUnsupported) || ue.Codec != video.AV1 || ue.Direction != video.Encode {
		t.Fatalf("AV1 encode: unexpected error %v", err)
	}
	t.Log(err)
}

func TestUnsupportedOutputFormat(t *testing.T) {
	_, err := video.NewDecoder(context.Background(), video.H264, video.WithOutputFormat(video.PixelFormat(200)))
	if !errors.Is(err, video.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for an unknown output format, got %v", err)
	}
}

func TestUnsupportedInputFormat(t *testing.T) {
	_, err := video.NewEncoder(context.Background(), video.H264, 640, 480, video.WithInputFormat(video.PixelFormat(200)))
	if !errors.Is(err, video.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for an unknown input format, got %v", err)
	}
}

// TestEncoderOptionValidation checks the option checks that run before any
// backend is consulted, so they behave the same on every platform.
func TestEncoderOptionValidation(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name          string
		width, height int
		opts          []video.EncoderOption
	}{
		{"zero size", 0, 480, nil},
		{"negative bitrate", 640, 480, []video.EncoderOption{video.WithBitrate(-1)}},
		{"quality out of range", 640, 480, []video.EncoderOption{video.WithQuality(1.5)}},
		{"quality and bitrate", 640, 480, []video.EncoderOption{video.WithQuality(0.5), video.WithBitrate(1000)}},
		{"negative keyframe interval", 640, 480, []video.EncoderOption{video.WithKeyframeInterval(-1)}},
		{"bad time scale", 640, 480, []video.EncoderOption{video.WithTimeScale(0)}},
		{"bad rate control", 640, 480, []video.EncoderOption{video.WithRateControl(video.RateControl(9))}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := video.NewEncoder(ctx, video.H264, tc.width, tc.height, tc.opts...)
			if err == nil {
				t.Fatal("expected an error")
			}
			if errors.Is(err, video.ErrUnsupported) {
				t.Fatalf("option validation should not report ErrUnsupported: %v", err)
			}
			t.Log(err)
		})
	}
}

// TestSharedOptions checks that the options accepted by both constructors
// satisfy both option interfaces.
func TestSharedOptions(t *testing.T) {
	var _ video.DecoderOption = video.WithHardwareOnly()
	var _ video.EncoderOption = video.WithHardwareOnly()
	var _ video.DecoderOption = video.WithTimeScale(1000)
	var _ video.EncoderOption = video.WithTimeScale(1000)
}

func TestPixelFormatLayout(t *testing.T) {
	cases := []struct {
		f      video.PixelFormat
		planes int
		size   int
	}{
		{video.NV12, 2, 321*241 + 322*121},
		{video.RGBA, 1, 321 * 241 * 4},
		{video.BGRA, 1, 321 * 241 * 4},
	}
	for _, c := range cases {
		if got := c.f.PlaneCount(); got != c.planes {
			t.Errorf("%s: PlaneCount = %d, want %d", c.f, got, c.planes)
		}
		if got := c.f.FrameSize(321, 241); got != c.size {
			t.Errorf("%s: FrameSize = %d, want %d", c.f, got, c.size)
		}
		if rows, rowBytes := c.f.PlaneLayout(c.planes, 321, 241); rows != 0 || rowBytes != 0 {
			t.Errorf("%s: plane %d should not exist", c.f, c.planes)
		}
	}
	if rows, rowBytes := video.NV12.PlaneLayout(1, 321, 241); rows != 121 || rowBytes != 322 {
		t.Errorf("NV12 chroma plane = %dx%d", rowBytes, rows)
	}
	if s := video.PixelFormat(200).String(); s != "pixelformat(200)" {
		t.Errorf("unknown format string %q", s)
	}
}
