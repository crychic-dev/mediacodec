package audioutil

import (
	"context"
	"testing"

	"github.com/crychic-dev/mediacodec/audio/internal/core/audiotest"
	"github.com/crychic-dev/mediacodec/audio/internal/core/codec"
)

// byteCoder codes every frame into a packet of one byte, sharing its
// memory with the next call's as a real coder does.
type byteCoder struct {
	restarts int
	out      [1]byte
}

func (c *byteCoder) Encode([]byte) ([]byte, error) { c.out[0] = 1; return c.out[:], nil }
func (c *byteCoder) Restart() error                { c.restarts++; return nil }
func (c *byteCoder) Close() error                  { return nil }

// A frame of a minute of PCM is encoded in parts and the queue stays
// bounded until Flush.
func TestFrameEncoderEncodesLongFrameInParts(t *testing.T) {
	const rate, channels = 48000, 2
	cfg := codec.AudioEncoderConfig{Codec: codec.Opus, SampleRate: rate, Channels: channels, SampleFormat: codec.S16, TimeScale: rate, RateControl: codec.VBR}
	format := codec.AudioFormat{Codec: codec.Opus, SampleRate: rate, Channels: channels, FrameSamples: 960, Delay: 312}
	coder := &byteCoder{}
	e := NewFrameEncoder(cfg, format, coder, codec.BackendInfo{Name: "bytes"})
	defer e.Close()
	audiotest.CheckLongFrame(t, audiotest.LongFrame{
		Encoder: e, SampleRate: rate, Channels: channels,
		Pending: func() int { return len(e.pending) }, Bound: maxPending, Slack: 0,
		HasInput: e.hasInput,
	})
	if coder.restarts != 1 {
		t.Errorf("the coder restarted %d times after one Flush", coder.restarts)
	}
}

// A steady stream of one-packet frames reuses the fifo: each Send and
// Receive allocates only the packet it hands out.
func TestFrameEncoderReusesFifo(t *testing.T) {
	const rate, channels = 48000, 1
	cfg := codec.AudioEncoderConfig{Codec: codec.Opus, SampleRate: rate, Channels: channels, SampleFormat: codec.F32, TimeScale: rate, RateControl: codec.VBR}
	format := codec.AudioFormat{Codec: codec.Opus, SampleRate: rate, Channels: channels, FrameSamples: 960, Delay: 312}
	e := NewFrameEncoder(cfg, format, &byteCoder{}, codec.BackendInfo{Name: "bytes"})
	defer e.Close()
	ctx := context.Background()
	frame := codec.F32Frame(make([]float32, 960), rate, channels, 0)
	allocs := testing.AllocsPerRun(100, func() {
		if err := e.Send(ctx, frame); err != nil {
			t.Fatal(err)
		}
		for {
			if _, err := e.Receive(ctx); err != nil {
				break
			}
		}
	})
	// Only the packet handed out.
	if allocs > 1 {
		t.Fatalf("%.1f allocations per frame, want the fifo reused", allocs)
	}
}

func TestOpusDecodeSamples(t *testing.T) {
	for _, c := range []struct {
		packet []byte
		want   int
	}{
		{[]byte{1 << 3}, 960},          // SILK 20 ms, one frame
		{[]byte{31<<3 | 1}, 1920},      // CELT 20 ms, two frames
		{[]byte{16<<3 | 3, 4}, 480},    // CELT 2.5 ms, four frames
		{nil, 5760},                    // no TOC: the longest packet
		{[]byte{3<<3 | 3, 0x3f}, 5760}, // 63 frames of 60 ms are over the limit
	} {
		if got := OpusDecodeSamples(c.packet); got != c.want {
			t.Errorf("OpusDecodeSamples(%x) = %d, want %d", c.packet, got, c.want)
		}
	}
}
