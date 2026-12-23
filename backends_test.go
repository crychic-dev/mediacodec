package mediacodec

import (
	"context"
	"errors"
	"testing"

	"github.com/crychic-dev/mediacodec/internal/codec"
)

type namedBackend string

func (b namedBackend) Name() string { return string(b) }
func (namedBackend) Probe(context.Context) ([]codec.Capability, error) {
	return nil, nil
}
func (namedBackend) NewDecoder(context.Context, codec.DecoderConfig) (codec.Decoder, error) {
	return nil, nil
}
func (namedBackend) NewEncoder(context.Context, codec.EncoderConfig) (codec.Encoder, error) {
	return nil, nil
}

// TestSliceBackendsRejectVPX checks that the backends on slice-level APIs
// (VA-API, NVDEC, Intel VPL), which have no VP8 or VP9 header parsing yet,
// report ErrUnsupported for them.
func TestSliceBackendsRejectVPX(t *testing.T) {
	ctx := context.Background()
	for _, b := range codec.Backends() {
		if n := b.Name(); n != "vaapi" && n != "nvidia" && n != "vpl" {
			continue
		}
		for _, c := range []Codec{VP8, VP9} {
			d, err := b.NewDecoder(ctx, codec.DecoderConfig{Codec: c, AllowSoftware: true, OutputFormat: NV12, TimeScale: DefaultTimeScale})
			if !errors.Is(err, ErrUnsupported) {
				if d != nil {
					d.Close()
				}
				t.Errorf("%s %s decode: got %v, want ErrUnsupported", b.Name(), c, err)
			}
			e, err := b.NewEncoder(ctx, codec.EncoderConfig{Codec: c, AllowSoftware: true, Width: 64, Height: 64, InputFormat: NV12, TimeScale: DefaultTimeScale, RateControl: VBR})
			if !errors.Is(err, ErrUnsupported) {
				if e != nil {
					e.Close()
				}
				t.Errorf("%s %s encode: got %v, want ErrUnsupported", b.Name(), c, err)
			}
		}
	}
}

// TestBackendsEnvSelectsGo checks that MEDIACODEC_BACKENDS names the Go
// backend like any other: alone, it leaves the platform backends out.
func TestBackendsEnvSelectsGo(t *testing.T) {
	t.Setenv(backendsEnv, "govpx")
	ctx := context.Background()
	c := backends()
	if len(c.platform) != 0 || len(c.pureGo) != 1 || c.pureGo[0].Name() != "govpx" {
		t.Fatalf("backends: %d platform, Go %v", len(c.platform), c.pureGo)
	}
	caps, err := Probe(ctx)
	if err != nil || len(caps) != 4 {
		t.Fatalf("Probe = %+v, %v; want govpx's four capabilities", caps, err)
	}
	for _, cap := range caps {
		if cap.Backend != "govpx" || cap.Hardware {
			t.Errorf("capability %+v, want govpx without hardware", cap)
		}
	}
	dec, err := NewDecoder(ctx, VP8)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()
	if b := dec.Backend(); b.Name != "govpx" || b.Hardware {
		t.Errorf("decoder backend %+v, want govpx", b)
	}
	if _, err := NewEncoder(ctx, H264, 64, 48); !isRefusal(err, "govpx", "only vp8 and vp9 are implemented") {
		t.Errorf("h264 with govpx alone: %v, want govpx's refusal", err)
	}
}

// TestFailingPlatformBackendFallsThroughToGo opens VP8 with a platform
// backend that fails with a native error in front of the Go backend.
func TestFailingPlatformBackendFallsThroughToGo(t *testing.T) {
	ctx := context.Background()
	boom := &BackendError{Backend: "broken", Op: "open", Status: -1}
	broken := &fakeBackend{namedBackend: "broken", failure: boom}
	c := candidates{platform: []codec.Backend{broken}, pureGo: codec.GoBackends()}
	enc, err := newEncoder(ctx, c, codec.EncoderConfig{Codec: VP8, Width: 64, Height: 48, InputFormat: NV12, TimeScale: DefaultTimeScale, RateControl: VBR})
	if err != nil {
		t.Fatalf("newEncoder: %v", err)
	}
	defer enc.Close()
	if b := enc.Backend(); b.Name != "govpx" {
		t.Fatalf("encoder backend %+v, want govpx", b)
	}
	if len(broken.asked) != 2 {
		t.Errorf("the platform backend was asked %d times, want once per pass", len(broken.asked))
	}
	pix := make([]byte, NV12.FrameSize(64, 48))
	if err := enc.Send(ctx, &Frame{Width: 64, Height: 48, Format: NV12, Planes: [][]byte{pix[:64*48], pix[64*48:]}, Strides: []int{64, 64}}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	p, err := enc.Receive(ctx)
	if err != nil || !p.Keyframe {
		t.Fatalf("Receive = %+v, %v; want a key frame", p, err)
	}
	dec, err := newDecoder(ctx, c, codec.DecoderConfig{Codec: VP8, OutputFormat: NV12, TimeScale: DefaultTimeScale, DisplayOrder: true})
	if err != nil {
		t.Fatalf("newDecoder: %v", err)
	}
	defer dec.Close()
	if b := dec.Backend(); b.Name != "govpx" {
		t.Fatalf("decoder backend %+v, want govpx", b)
	}
	if err := dec.Send(ctx, p); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if f, err := dec.Receive(ctx); err != nil || f.Width != 64 || f.Height != 48 {
		t.Fatalf("Receive = %+v, %v", f, err)
	}
}

// TestSelectBackends checks the MEDIACODEC_BACKENDS list: it filters and
// reorders the registered backends and ignores unknown names.
func TestSelectBackends(t *testing.T) {
	all := []codec.Backend{namedBackend("nvidia"), namedBackend("vpl"), namedBackend("vaapi")}
	cases := []struct {
		list string
		want []string
	}{
		{"", []string{"nvidia", "vpl", "vaapi"}},
		{"  ", []string{"nvidia", "vpl", "vaapi"}},
		{"vaapi", []string{"vaapi"}},
		{"vaapi, vpl", []string{"vaapi", "vpl"}},
		{"VPL,vpl,unknown", []string{"vpl"}},
		{"videotoolbox", nil},
	}
	for _, c := range cases {
		got := selectBackends(all, c.list)
		if len(got) != len(c.want) {
			t.Errorf("%q: got %d backends, want %v", c.list, len(got), c.want)
			continue
		}
		for i, b := range got {
			if b.Name() != c.want[i] {
				t.Errorf("%q: backend %d is %s, want %s", c.list, i, b.Name(), c.want[i])
			}
		}
	}
}
