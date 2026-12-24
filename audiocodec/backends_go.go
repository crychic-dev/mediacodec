package audiocodec

import (
	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/soft/goflac"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/soft/gomp3"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/soft/gopus"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/soft/govorbis"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/soft/pcm"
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
