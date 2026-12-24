//go:build windows && (amd64 || arm64)

package audiocodec

import (
	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/platform/mediafoundation"
)

func init() {
	// The audio codecs are the software transforms of Media Foundation.
	codec.RegisterAudio(mediafoundation.Backend{})
}
