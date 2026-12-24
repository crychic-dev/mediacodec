//go:build (linux || darwin || windows) && (amd64 || arm64) && !mediacodec_noopenh264

package video

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/soft/openh264/copenh264"
)

func init() { codec.RegisterGo(copenh264.Backend) }
