//go:build js && wasm

package video_test

import "github.com/crychic-dev/mediacodec/video/internal/platform/webcodecs"

// exactNV12 reports whether decoded NV12 frames are the decoder's own
// samples. A browser that hands over frames in another form (WebKit:
// full range, chroma shifted) has them restored instead.
func exactNV12() bool { return !webcodecs.WidenedFrames() }
