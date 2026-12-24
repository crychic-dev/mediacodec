//go:build android

package mediacodec

import (
	"github.com/crychic-dev/mediacodec/internal/amediacodec"
	"github.com/crychic-dev/mediacodec/internal/codec"
)

func init() {
	// MediaCodec is the one codec API an Android application has; the
	// vendor's hardware codecs sit behind it.
	codec.Register(amediacodec.Backend{})
}
