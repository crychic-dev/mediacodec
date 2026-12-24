package audioutil

import (
	"testing"

	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/audiotest"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
)

// byteCoder codes every frame into a packet of one byte.
type byteCoder struct{ restarts int }

func (c *byteCoder) Encode([]byte) ([]byte, error) { return []byte{1}, nil }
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
