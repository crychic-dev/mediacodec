//go:build android

package mediacodec

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/amediacodec"
)

func init() {
	// MediaCodec is the one codec API an Android application has; the
	// vendor's hardware codecs sit behind it.
	codec.Register(amediacodec.Backend{})
}
