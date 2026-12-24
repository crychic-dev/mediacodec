//go:build js && wasm

package picture

import (
	"github.com/crychic-dev/mediacodec/picture/internal/backend/webcodecs"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

var platform = []core.Backend{webcodecs.Backend{}}
