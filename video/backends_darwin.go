//go:build darwin

package video

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/platform/videotoolbox"
)

func init() {
	codec.Register(videotoolbox.Backend{})
}
