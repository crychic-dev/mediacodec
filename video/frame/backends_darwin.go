//go:build darwin

package frame

import (
	"github.com/crychic-dev/mediacodec/video/frame/internal/backend/avfoundation"
	"github.com/crychic-dev/mediacodec/video/frame/internal/core"
)

func platformBackends() []core.Backend { return []core.Backend{avfoundation.Backend} }
