//go:build android

package frame

import (
	"github.com/crychic-dev/mediacodec/video/frame/internal/backend/mediaextractor"
	"github.com/crychic-dev/mediacodec/video/frame/internal/core"
)

func platformBackends() []core.Backend { return []core.Backend{mediaextractor.Backend} }
