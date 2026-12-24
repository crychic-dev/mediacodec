//go:build (linux || darwin || windows) && (amd64 || arm64) && !mediacodec_nolibde265

package mediacodec

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/libde265/cde265"
)

func init() { codec.RegisterGo(cde265.Backend) }
