//go:build (linux || darwin || windows) && (amd64 || arm64)

package h26x

import (
	"errors"
	"testing"

	"github.com/crychic-dev/mediacodec/container/annexb"
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/parse/h264"
	"github.com/crychic-dev/mediacodec/internal/parse/hevc"
	"github.com/crychic-dev/mediacodec/video/internal/soft/goasm/host"
)

func TestTrapAbandonsDecoder(t *testing.T) {
	rt := host.New(host.Config{ShadowSizeLog2: 22})
	e := Engine{ID: "trap", Codec: codec.H264, Host: rt, Open: func(uintptr) uintptr { return 1 }, Close: func(uintptr, uintptr) { t.Fatal("closed a trapped handle") }, Decode: func(sp, d uintptr, data []byte, pts int64, emit Emit) error { rt.Trap(sp); return nil }}
	dec, err := e.NewDecoder(t.Context(), codec.DecoderConfig{Codec: codec.H264, OutputFormat: codec.NV12})
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	d := dec.(*decoder)
	err = d.decode(nil, 0)
	var be *codec.BackendError
	if !errors.As(err, &be) || be.Backend != e.ID || be.Op != "decode" {
		t.Fatalf("trap: %v", err)
	}
	if err := dec.Flush(t.Context()); !errors.Is(err, codec.ErrClosed) {
		t.Fatalf("flush after trap: %v", err)
	}
}

func TestCodedSizeLimit(t *testing.T) {
	avc := h264.WriteSPS(&h264.SPS{ProfileIDC: 66, Log2MaxFrameNum: 4, Log2MaxPicOrderCntLsb: 4, PicWidthInMbs: maxSize/16 + 1, PicHeightInMapUnits: 4, FrameMbsOnly: true})
	hvc := hevc.WriteSPS(&hevc.SPS{PTL: hevc.ProfileTierLevel{ProfileIDC: hevc.ProfileMain}, ChromaFormatIDC: 1, Width: 64, Height: maxSize + 16, BitDepthLuma: 8, BitDepthChroma: 8, Log2MaxPOCLsb: 8, MaxDecPicBufferingMinus1: []uint32{1}, MaxNumReorderPics: []uint32{0}, MaxLatencyIncreasePlus1: []uint32{0}, Log2DiffMaxMinLumaCodingBlockSize: 3})
	for c, nal := range map[string][]byte{codec.H264: avc, codec.HEVC: hvc} {
		d := decoder{engine: Engine{Codec: c}}
		if _, err := d.prepare(annexb.AppendUnit(nil, nal)); !errors.Is(err, codec.ErrUnsupported) {
			t.Errorf("%s oversized SPS: %v", c, err)
		}
	}
}
