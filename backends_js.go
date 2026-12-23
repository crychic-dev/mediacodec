//go:build js && wasm

package mediacodec

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/webcodecs"
)

func init() {
	// WebCodecs is the one codec API a page has; the browser puts the
	// platform's hardware codecs behind it. Outside a browser (Node.js)
	// and on a page that is not a secure context the backend reports no
	// capability.
	codec.Register(webcodecs.Backend{})
}
