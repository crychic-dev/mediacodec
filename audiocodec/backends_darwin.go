package audiocodec

import (
	"github.com/crychic-dev/mediacodec/audiocodec/internal/audiotoolbox"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/codec"
)

func init() {
	// macOS and iOS: the AudioToolbox converters.
	codec.RegisterAudio(audiotoolbox.Backend{})
}
