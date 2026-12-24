//go:build (linux && !android) || (windows && amd64)

package nvidia

import (
	"github.com/crychic-dev/mediacodec/internal/codec"
	"testing"
)

func TestVPXParser(t *testing.T) {
	for c, id := range map[codec.Codec]uint32{codec.VP8: 9, codec.VP9: 10} {
		ct, ok := cuvidCodec(c)
		if !ok || ct != id {
			t.Fatalf("%s codec %d", c, ct)
		}
		d := decoder{cfg: codec.DecoderConfig{Codec: c}, codecType: ct}
		registerDecoder(&d)
		defer unregisterDecoder(&d)
		p := d.parserParams()
		if p.CodecType != id || p.DisplayPicture == 0 || p.DecodePicture == 0 || p.MaxDisplayDelay != 0 || !d.OutputsDisplayOrder() {
			t.Errorf("%s parser %+v", c, p)
		}
	}
}
