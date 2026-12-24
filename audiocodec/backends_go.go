package audiocodec

import (
	"github.com/crychic-dev/mediacodec/audiocodec/internal/codec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/goflac"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/gomp3"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/gopus"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/govorbis"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/pcm"
)

func init() {
	// The codecs written in Go run on every platform, after the platform's
	// own.
	codec.RegisterGoAudio(gopus.Backend{})
	codec.RegisterGoAudio(gomp3.Backend{})
	codec.RegisterGoAudio(goflac.Backend{})
	codec.RegisterGoAudio(govorbis.Backend{})
	codec.RegisterGoAudio(pcm.Backend{})
}
