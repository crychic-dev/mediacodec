package gopus

import (
	"context"
	"errors"
	"math/rand"
	"testing"

	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
)

// TestDecoderRejectsGarbage feeds random, truncated and oversized packets
// and lost-packet requests: every failure is ErrInvalidData, and nothing
// panics.
func TestDecoderRejectsGarbage(t *testing.T) {
	ctx := context.Background()
	d, err := Backend{}.NewAudioDecoder(ctx, codec.AudioDecoderConfig{Format: codec.AudioFormat{Codec: codec.Opus, Channels: 2}, SampleFormat: codec.S16, LossRecovery: true})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 2000; i++ {
		p := make([]byte, 1+rng.Intn(400))
		rng.Read(p)
		var err error
		if i%4 == 0 {
			err = d.SendLost(ctx, 0, 120*(1+rng.Intn(48)), p)
		} else {
			err = d.Send(ctx, codec.Packet{Data: p})
		}
		if err != nil && !errors.Is(err, codec.ErrInvalidData) {
			t.Fatalf("packet %d: %v, want ErrInvalidData", i, err)
		}
		for {
			if _, err := d.Receive(ctx); err != nil {
				break
			}
		}
	}
	if err := d.Send(ctx, codec.Packet{Data: make([]byte, maxPacketBytes+1)}); !errors.Is(err, codec.ErrInvalidData) {
		t.Errorf("oversized packet: %v, want ErrInvalidData", err)
	}
	if err := d.SendLost(ctx, 0, 6000, nil); !errors.Is(err, codec.ErrInvalidData) {
		t.Errorf("6000 lost samples: %v, want ErrInvalidData", err)
	}
}
