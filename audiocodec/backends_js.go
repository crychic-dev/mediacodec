//go:build js && wasm

package audiocodec

import (
	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/platform/webcodecs"
)

func init() {
	// WebCodecs AudioDecoder and AudioEncoder. Outside a browser (Node.js)
	// and on a page that is not a secure context the backend reports no
	// capability.
	codec.RegisterAudio(webcodecs.Backend{})
}
