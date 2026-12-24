package video

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/platform/nvidia"
)

func registerNVIDIA() { codec.Register(nvidia.Backend{}) }
