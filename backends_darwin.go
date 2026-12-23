//go:build darwin

package mediacodec

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/videotoolbox"
)

func init() {
	codec.Register(videotoolbox.Backend{})
}
