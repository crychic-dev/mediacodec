package audiocodec

import (
	"context"
	"errors"
	"testing"

	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
)

// fakeDecoder and fakeEncoder stand in for a backend's coders.
type fakeDecoder struct{ codec.AudioDecoder }
type fakeEncoder struct{ codec.AudioEncoder }

// fakeBackend opens fake coders, or fails with failure.
type fakeBackend struct {
	name    string
	failure error
	asked   int
	opened  *fakeDecoder
}

func (b *fakeBackend) Name() string { return b.name }
func (b *fakeBackend) ProbeAudio(context.Context) ([]codec.Capability, error) {
	return []codec.Capability{{Backend: b.name, Codec: Opus, Direction: Decode}}, nil
}
func (b *fakeBackend) NewAudioDecoder(context.Context, codec.AudioDecoderConfig) (codec.AudioDecoder, error) {
	b.asked++
	if b.failure != nil {
		return nil, b.failure
	}
	b.opened = &fakeDecoder{}
	return b.opened, nil
}
func (b *fakeBackend) NewAudioEncoder(context.Context, codec.AudioEncoderConfig) (codec.AudioEncoder, error) {
	b.asked++
	if b.failure != nil {
		return nil, b.failure
	}
	return &fakeEncoder{}, nil
}

// TestOpenFirst checks the selection: a failure of any kind passes the
// request on, the Go backends come after the platform's, every failure is
// kept, and a cancelled context stops the search.
func TestOpenFirst(t *testing.T) {
	ctx := context.Background()
	boom := &BackendError{Backend: "broken", Op: "open", Status: -1}
	broken := &fakeBackend{name: "broken", failure: boom}
	absent := &fakeBackend{name: "absent", failure: &UnsupportedError{Backend: "absent", Codec: Opus, Direction: Decode, Reason: "no library"}}
	pure := &fakeBackend{name: "go"}
	c := candidates{platform: []codec.AudioBackend{broken, absent}, pureGo: []codec.AudioBackend{pure}}
	open := func(ctx context.Context, list []codec.AudioBackend) (Decoder, error) {
		return openFirst(ctx, list, Opus, Decode, func(b codec.AudioBackend) (Decoder, error) {
			return b.NewAudioDecoder(ctx, codec.AudioDecoderConfig{})
		})
	}
	if d, err := open(ctx, c.chain()); err != nil || d != Decoder(pure.opened) {
		t.Fatalf("got %v, %v; want the Go backend's decoder", d, err)
	}

	_, err := open(ctx, c.platform)
	var u *UnsupportedError
	var be *BackendError
	if !errors.As(err, &u) || len(u.Causes) != 2 || !errors.As(err, &be) || be != boom {
		t.Fatalf("err = %v, want ErrUnsupported with both failures", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	broken.asked, absent.asked = 0, 0
	if _, err := open(cancelled, c.platform); err != error(boom) || absent.asked != 0 {
		t.Errorf("cancelled: err = %v and the next backend asked %d times, want the first failure only", err, absent.asked)
	}
}

// TestPlatformBackendsGuardOpusControls checks that the platform backends
// that cannot honour the Opus encoder controls decline them.
func TestPlatformBackendsGuardOpusControls(t *testing.T) {
	cfg := codec.AudioEncoderConfig{Codec: Opus, SampleRate: 48000, Channels: 1, SampleFormat: S16, TimeScale: 48000, RateControl: VBR,
		Opus: codec.OpusControls{DTX: true}}
	for _, b := range codec.AudioBackends() {
		if b.Name() == "libopus" {
			continue
		}
		if e, err := b.NewAudioEncoder(t.Context(), cfg); !errors.Is(err, ErrUnsupported) {
			if e != nil {
				e.Close()
			}
			t.Errorf("%s: %v, want ErrUnsupported", b.Name(), err)
		}
	}
}

// TestPlatformBackendsGuardLossRecovery checks that the platform backends
// without loss recovery decline WithLossRecovery.
func TestPlatformBackendsGuardLossRecovery(t *testing.T) {
	for _, c := range []Codec{AAC, Opus} {
		cfg := codec.AudioDecoderConfig{Format: Format{Codec: c, SampleRate: 48000, Channels: 2}, SampleFormat: S16, LossRecovery: true}
		for _, b := range codec.AudioBackends() {
			if b.Name() == "libopus" && c == Opus {
				continue
			}
			if d, err := b.NewAudioDecoder(t.Context(), cfg); !errors.Is(err, ErrUnsupported) {
				if d != nil {
					d.Close()
				}
				t.Errorf("%s %s: %v, want ErrUnsupported", b.Name(), c, err)
			}
		}
	}
}
