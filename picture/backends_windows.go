//go:build windows && (amd64 || arm64)

package picture

import (
	"github.com/crychic-dev/mediacodec/picture/internal/backend/wic"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

var platform = []core.Backend{wic.Backend{}}
