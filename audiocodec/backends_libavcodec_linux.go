//go:build linux && !android && !mediacodec_nolibav

package audiocodec

import (
	"github.com/crychic-dev/mediacodec/audiocodec/internal/codec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/libavcodec"
)

// libavcodecBackend is FFmpeg's libavcodec, which the build tag
// mediacodec_nolibav leaves out of the binary.
var libavcodecBackend codec.AudioBackend = libavcodec.Backend{}
