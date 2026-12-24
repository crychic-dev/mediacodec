package audiocodec

import (
	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/platform/audiotoolbox"
)

func init() {
	// macOS and iOS: the AudioToolbox converters.
	codec.RegisterAudio(audiotoolbox.Backend{})
}
