package audio

import (
	"github.com/crychic-dev/mediacodec/audio/internal/core/codec"
	"github.com/crychic-dev/mediacodec/audio/internal/platform/audiotoolbox"
)

func init() {
	// macOS and iOS: the AudioToolbox converters.
	codec.RegisterAudio(audiotoolbox.Backend{})
}
