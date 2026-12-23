//go:build android

package mediacodec

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/mediacodec"
)

func init() {
	// MediaCodec is the one codec API an Android application has; the
	// vendor's hardware codecs sit behind it.
	codec.Register(mediacodec.Backend{})
}
