//go:build js && wasm

package picture

import (
	"github.com/crychic-dev/mediacodec/picture/internal/core"
	"github.com/crychic-dev/mediacodec/picture/internal/webcodecs"
)

var platform = []core.Backend{webcodecs.Backend{}}
