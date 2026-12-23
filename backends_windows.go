//go:build windows && (amd64 || arm64)

package mediacodec

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/mediafoundation"
)

func init() {
	// NVIDIA first: where the NVIDIA driver is installed, NVDEC/NVENC is
	// driven directly instead of through the Microsoft decoder MFTs and
	// the vendor encoder MFT, which gives the same controls as on Linux.
	// Media Foundation serves every other GPU, and NVIDIA GPUs whose
	// driver the nvidia backend cannot use.
	registerNVIDIA()
	codec.Register(mediafoundation.Backend{})
}
