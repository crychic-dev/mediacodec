//go:build windows && (amd64 || arm64)

package frame

import (
	"github.com/crychic-dev/mediacodec/video/frame/internal/backend/mediafoundation"
	"github.com/crychic-dev/mediacodec/video/frame/internal/core"
)

func platformBackends() []core.Backend { return []core.Backend{mediafoundation.Backend} }
