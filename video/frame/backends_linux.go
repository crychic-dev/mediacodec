//go:build linux && !android

package frame

import (
	"github.com/crychic-dev/mediacodec/video/frame/internal/backend/gstreamer"
	"github.com/crychic-dev/mediacodec/video/frame/internal/core"
)

func platformBackends() []core.Backend { return []core.Backend{gstreamer.Backend} }
