package audiocodec

import (
	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/platform/amediacodec"
)

func init() {
	// The framework's own codecs, in software on every device.
	codec.RegisterAudio(amediacodec.Backend{})
}
