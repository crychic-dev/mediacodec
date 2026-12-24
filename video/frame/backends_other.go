//go:build !(linux && !android) && !(windows && (amd64 || arm64)) && !darwin && !android

package frame

import "github.com/crychic-dev/mediacodec/video/frame/internal/core"

func platformBackends() []core.Backend { return nil }
