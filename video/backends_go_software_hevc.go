//go:build (linux || darwin || windows) && (amd64 || arm64) && !mediacodec_nolibde265

package video

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/soft/libde265/cde265"
)

func init() { codec.RegisterGo(cde265.Backend) }
