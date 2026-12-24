//go:build linux && !android

package audio

import (
	"github.com/crychic-dev/mediacodec/audio/internal/core/codec"
	"github.com/crychic-dev/mediacodec/audio/internal/platform/fdkaac"
	"github.com/crychic-dev/mediacodec/audio/internal/platform/libopus"
)

func init() {
	// Linux has no audio codecs of its own; each of these stands for a
	// library of the distribution and is absent without it. AAC decodes
	// with libavcodec where both libraries are installed: libfdk-aac is
	// there for its encoder, and the builds of it that some distributions
	// ship decode AAC-LC only.
	codec.RegisterAudio(libopus.Backend{})
	if libavcodecBackend != nil {
		codec.RegisterAudio(libavcodecBackend)
	}
	codec.RegisterAudio(fdkaac.Backend{})
}
