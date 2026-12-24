package video

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/soft/govpx"
)

func init() {
	// The codecs written in Go run on every platform, after the platform's
	// own.
	codec.RegisterGo(govpx.Backend{})
}
