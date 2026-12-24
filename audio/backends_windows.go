//go:build windows && (amd64 || arm64)

package audio

import (
	"github.com/crychic-dev/mediacodec/audio/internal/core/codec"
	"github.com/crychic-dev/mediacodec/audio/internal/platform/mediafoundation"
)

func init() {
	// The audio codecs are the software transforms of Media Foundation.
	codec.RegisterAudio(mediafoundation.Backend{})
}
