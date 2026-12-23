//go:build linux && !android

package audiocodec

import (
	"github.com/crychic-dev/mediacodec/audiocodec/internal/codec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/fdkaac"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/libavcodec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/libopus"
)

func init() {
	// Linux has no audio codecs of its own; each of these stands for a
	// library of the distribution and is absent without it. AAC decodes
	// with libavcodec where both libraries are installed: libfdk-aac is
	// there for its encoder, and the builds of it that some distributions
	// ship decode AAC-LC only.
	codec.RegisterAudio(libopus.Backend{})
	codec.RegisterAudio(libavcodec.Backend{})
	codec.RegisterAudio(fdkaac.Backend{})
}
