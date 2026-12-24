package audio

import (
	"github.com/crychic-dev/mediacodec/audio/internal/core/codec"
	"github.com/crychic-dev/mediacodec/audio/internal/soft/goflac"
	"github.com/crychic-dev/mediacodec/audio/internal/soft/gomp3"
	"github.com/crychic-dev/mediacodec/audio/internal/soft/gopus"
	"github.com/crychic-dev/mediacodec/audio/internal/soft/govorbis"
	"github.com/crychic-dev/mediacodec/audio/internal/soft/pcm"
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
