//go:build darwin

package picture

import (
	"github.com/crychic-dev/mediacodec/picture/internal/core"
	"github.com/crychic-dev/mediacodec/picture/internal/imageio"
)

var platform = []core.Backend{imageio.Backend{}}
