package audiocodec

import (
	"github.com/crychic-dev/mediacodec/audiocodec/internal/amediacodec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/codec"
)

func init() {
	// The framework's own codecs, in software on every device.
	codec.RegisterAudio(amediacodec.Backend{})
}
