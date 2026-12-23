//go:build linux && !android

package mediacodec

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/nvidia"
	"github.com/crychic-dev/mediacodec/internal/vaapi"
	"github.com/crychic-dev/mediacodec/internal/vpl"
)

func init() {
	// NVIDIA first: on a machine with a discrete NVIDIA GPU next to an
	// integrated one, NVDEC/NVENC is the engine the user installed the
	// driver for.
	codec.Register(nvidia.Backend{})
	// Intel VPL before VA-API: both drive the same Intel GPU, but VPL is a
	// full codec API (B-frames, the runtime's own rate control).
	// VA-API remains the path for AMD and for Intel GPUs without a VPL
	// runtime.
	codec.Register(vpl.Backend{})
	codec.Register(vaapi.Backend{})
}
