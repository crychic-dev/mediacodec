//go:build linux && !android

package vaapi

import (
	"testing"

	"github.com/crychic-dev/mediacodec/internal/bitstream"
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/parse/vpx"
)

func TestVP9IntraOnly(t *testing.T) {
	w := bitstream.NewWriter()
	w.WriteBits(0x84, 8)
	w.WriteFlag(true)
	w.WriteBits(0, 2)
	w.WriteBits(0x498342, 24)
	w.WriteBits(0x42, 8)
	w.WriteBits(319, 16)
	w.WriteBits(179, 16)
	w.WriteFlag(false)
	w.WriteBits(0, 4)  // frame context
	w.WriteBits(0, 10) // loop filter
	w.WriteBits(0, 11) // quantization
	w.WriteFlag(false)
	w.WriteFlag(false)
	w.WriteBits(1, 16)
	data := append(w.Bytes(), 0, 0)
	var st vp9Decoder
	for n := 1; n <= len(data); n++ {
		h, err := vpx.ParseVP9(data[:n])
		if err != nil {
			t.Fatal(err)
		}
		pic, err := st.parse(data[:n], h)
		if n < len(data) {
			if err != codec.ErrInvalidData {
				t.Fatalf("prefix %d: %v", n, err)
			}
			continue
		}
		if err != nil || pic.param.Width != 320 || pic.param.Height != 180 || pic.refresh != 0x42 || pic.param.Fields&(1<<5) == 0 {
			t.Fatalf("picture %+v: %v", pic.param, err)
		}
	}
}

func TestVP9SegmentDeltas(t *testing.T) {
	var state vp9State
	state.segments[2] = vp9Segment{hasFilter: true, filter: -35, hasQuant: true, quant: 250, flags: 7}
	w := bitstream.NewWriter()
	w.WriteBits(32, 6)
	w.WriteBits(0, 4)
	w.WriteBits(12, 8)
	w.WriteBits(0, 3)
	w.WriteBits(4, 3) // enabled, reuse map and features
	r := vp9Reader{Reader: bitstream.New(w.Bytes())}
	var p vp9Picture
	state.readSegments(&r, &p)
	s := p.slice.Segments[2]
	if r.failed || s.LumaAC != 1828 || s.Flags != 7 || s.FilterLevel[1][0] != 0 || p.slice.Segments[0].FilterLevel[1][0] != 32 {
		t.Fatalf("segment %+v", s)
	}
}
