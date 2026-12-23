//go:build windows && (amd64 || arm64)

package picture

import (
	"github.com/crychic-dev/mediacodec/picture/internal/core"
	"github.com/crychic-dev/mediacodec/picture/internal/wic"
)

var platform = []core.Backend{wic.Backend{}}
