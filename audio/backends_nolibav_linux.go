//go:build linux && !android && mediacodec_nolibav

package audio

import "github.com/crychic-dev/mediacodec/audio/internal/core/codec"

// libavcodecBackend is nil: the build tag mediacodec_nolibav keeps the
// package from loading FFmpeg.
var libavcodecBackend codec.AudioBackend
