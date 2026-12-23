//go:build linux && !android

package picture

import (
	"github.com/crychic-dev/mediacodec/picture/internal/core"
	"github.com/crychic-dev/mediacodec/picture/internal/glycin"
)

var platform = []core.Backend{glycin.Backend{}}
