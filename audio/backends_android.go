package audio

import (
	"github.com/crychic-dev/mediacodec/audio/internal/core/codec"
	"github.com/crychic-dev/mediacodec/audio/internal/platform/amediacodec"
)

func init() {
	// The framework's own codecs, in software on every device.
	codec.RegisterAudio(amediacodec.Backend{})
}
