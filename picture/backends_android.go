//go:build android

package picture

import (
	"github.com/crychic-dev/mediacodec/picture/internal/backend/aimagedecoder"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

var platform = []core.Backend{aimagedecoder.Backend{}}
