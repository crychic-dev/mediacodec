//go:build linux && !android && !mediacodec_nolibav

package audiocodec

import (
	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/platform/libavcodec"
)

// libavcodecBackend is FFmpeg's libavcodec, which the build tag
// mediacodec_nolibav leaves out of the binary.
var libavcodecBackend codec.AudioBackend = libavcodec.Backend{}
