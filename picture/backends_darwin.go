//go:build darwin

package picture

import (
	"github.com/crychic-dev/mediacodec/picture/internal/backend/imageio"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

var platform = []core.Backend{imageio.Backend{}}
