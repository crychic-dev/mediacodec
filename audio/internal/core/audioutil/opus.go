package audioutil

import (
	"fmt"

	"github.com/crychic-dev/mediacodec/audio/internal/core/codec"
	"github.com/crychic-dev/mediacodec/container/opus"
)

// OpusChannels returns the channel count of an Opus stream for a decoder
// of backend that takes mono and stereo: the OpusHead's when the format
// carries one, else Format.Channels, else 2.
func OpusChannels(f codec.AudioFormat, backend string) (int, error) {
	unsupported := func(reason string) error {
		return &codec.UnsupportedError{Backend: backend, Codec: codec.Opus, Direction: codec.Decode, Reason: reason}
	}
	channels := f.Channels
	if len(f.Config) > 0 {
		h, err := opus.ParseHead(f.Config)
		if err != nil {
			return 0, fmt.Errorf("audiocodec: Format.Config: %w: %w", err, codec.ErrInvalidData)
		}
		if h.MappingFamily != 0 {
			return 0, unsupported("only mono and stereo Opus streams (channel mapping family 0) are supported")
		}
		channels = h.Channels
	}
	if channels == 0 {
		channels = 2
	}
	if channels > 2 {
		return 0, unsupported("only mono and stereo Opus streams are supported")
	}
	return channels, nil
}

// OpusDecodeSamples returns the room, in samples per channel, a decoder
// needs for packet: what its TOC says it codes, or the longest packet when
// the TOC cannot be read, for the decoder to reject. Sizing the frame to
// the packet keeps a 20 ms frame from taking a 120 ms buffer.
func OpusDecodeSamples(packet []byte) int {
	if n, err := opus.PacketSamples(packet); err == nil && n > 0 && n <= opus.MaxPacketSamples {
		return n
	}
	return opus.MaxPacketSamples
}
