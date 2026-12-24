//go:build linux && !android

package vaapi

import (
	"testing"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/parse/vpx"
)

func TestVP9PackedHeader(t *testing.T) {
	for _, width := range []int{322, 1920, 8192} {
		e := encoder{cfg: codec.EncoderConfig{Codec: codec.VP9, Width: width, Height: 182}, qp: 26}
		var st vp9Decoder
		for _, key := range []bool{true, false} {
			p := e.vp9Picture(key)
			data := vp9FrameHeader(&p, true)
			// Stand in for the driver's one-byte compressed header and one tile byte.
			last := int(p.PartitionOffset) + 15
			if last/8 != len(data)-1 {
				t.Fatalf("partition offset %d in %d bytes", p.PartitionOffset, len(data))
			}
			data[last/8] |= 1 << (7 - last%8)
			data = append(data, 0, 0)
			h, err := vpx.ParseVP9(data)
			if err != nil || h.Keyframe != key || !h.Show || key && h.ColorSpace != 2 {
				t.Fatalf("header %+v: %v", h, err)
			}
			pic, err := st.parse(data, h)
			if err != nil {
				t.Fatal(err)
			}
			if int(pic.param.Width) != width || pic.param.Height != 182 || pic.param.PartitionSize != 1 || pic.param.FilterLevel != p.FilterLevel || pic.param.TileColumns != p.TileColumns || pic.refresh != 255 || pic.slice.Segments[0].LumaAC != vp9AC[p.Quant] {
				t.Fatalf("width %d key %t: %+v", width, key, pic.param)
			}
			for i := range st.slots {
				st.slots[i] = &surface{width: width, height: 182}
			}
		}
	}
}
