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

// TestPlatformBackendsRejectVPX checks that the platform backends, which
// implement no VP8 or VP9 path yet, report ErrUnsupported for them.
func TestPlatformBackendsRejectVPX(t *testing.T) {
	ctx := context.Background()
	for _, b := range codec.Backends() {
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
