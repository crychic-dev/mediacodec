//go:build (linux || darwin || windows) && (amd64 || arm64)

package mediacodec

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/dav1d"
)

// dav1d runs where the goasm host does. The go command runs the init
// functions of a package in file name order, so it comes after govpx.
func init() { codec.RegisterGo(dav1d.Backend{}) }
