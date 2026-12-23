package audioutil

import (
	"fmt"

	"github.com/crychic-dev/mediacodec/audiocodec/internal/codec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/opus"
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
