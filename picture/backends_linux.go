//go:build linux && !android

package picture

import (
	"github.com/crychic-dev/mediacodec/picture/internal/backend/glycin"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

var platform = []core.Backend{glycin.Backend{}}
