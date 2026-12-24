//go:build (linux || darwin || windows) && (amd64 || arm64) && !mediacodec_noopenh264

package mediacodec

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/openh264/copenh264"
)

func init() { codec.RegisterGo(copenh264.Backend) }
