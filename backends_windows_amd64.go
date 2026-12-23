package mediacodec

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/nvidia"
)

func registerNVIDIA() { codec.Register(nvidia.Backend{}) }
