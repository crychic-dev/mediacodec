//go:build linux && !android

package vaapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/parse/hevc"
	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
	"github.com/crychic-dev/mediacodec/mediaformat/annexb"
)

func TestWaitKeyframeSkipsNonKeyframesBeforeSliceParse(t *testing.T) {
	ctx := context.Background()

	t.Run("hevc", func(t *testing.T) {
		small := testutil.GenerateStreamBFrames(t, codec.HEVC, 160, 120, 10, 2)
		large := testutil.GenerateStreamBFrames(t, codec.HEVC, 320, 240, 10, 2)

		d := newDecoder(codec.DecoderConfig{Codec: codec.HEVC}, nil)
		// Load the 160x120 parameter sets as if a smaller sequence had just
		// finished and Flush reset waitKeyframe without clearing st.ps.
		var psPacket []byte
		for _, nal := range annexb.Split(testutil.ReadFile(t, small.Path)) {
			switch hevc.Type(nal) {
			case hevc.NALVPS, hevc.NALSPS, hevc.NALPPS:
				psPacket = append(psPacket, 0, 0, 0, 1)
				psPacket = append(psPacket, nal...)
			}
		}
		if err := d.Send(ctx, codec.Packet{Data: psPacket}); err != nil {
			t.Fatalf("load small parameter sets: %v", err)
		}

		// Find a non-IRAP access unit from the 320x240 stream (more CTB rows,
		// so its num_entry_point_offsets exceeds the 160x120 SPS limit).
		r := annexb.NewReader(bytes.NewReader(testutil.ReadFile(t, large.Path)), codec.HEVC)
		var nonIRAP []byte
		for {
			au, err := r.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, nal := range annexb.Split(au) {
				typ := hevc.Type(nal)
				if hevc.IsSlice(typ) && !hevc.IsIRAP(typ) {
					nonIRAP = au
					break
				}
			}
			if nonIRAP != nil {
				break
			}
		}
		if nonIRAP == nil {
			t.Fatal("no non-IRAP access unit in large stream")
		}
		if err := d.Send(ctx, codec.Packet{Data: nonIRAP}); err != nil {
			t.Fatalf("Send non-IRAP while waiting for keyframe: %v", err)
		}
		// A corrupt IRAP slice must still be rejected.
		corruptIRAP := []byte{0, 0, 0, 1, byte(hevc.NALIDRWRADL << 1), 1, 0}
		if err := d.Send(ctx, codec.Packet{Data: corruptIRAP}); !errors.Is(err, codec.ErrInvalidData) {
			t.Fatalf("corrupt IRAP while waiting for keyframe: got %v, want ErrInvalidData", err)
		}
	})

	t.Run("h264", func(t *testing.T) {
		small := testutil.GenerateStreamBFrames(t, codec.H264, 160, 120, 10, 0)
		d := newDecoder(codec.DecoderConfig{Codec: codec.H264}, nil)
		var psPacket []byte
		for _, nal := range annexb.Split(testutil.ReadFile(t, small.Path)) {
			switch annexb.NALUnitType(codec.H264, nal) {
			case 7, 8: // SPS, PPS
				psPacket = append(psPacket, 0, 0, 0, 1)
				psPacket = append(psPacket, nal...)
			}
		}
		if err := d.Send(ctx, codec.Packet{Data: psPacket}); err != nil {
			t.Fatalf("load small parameter sets: %v", err)
		}

		// Non-IDR slice whose body would fail parsing against the cached
		// parameter sets must be skipped while waiting for an IDR.
		nonIDR := []byte{0, 0, 0, 1, 0x41, 0x00}
		if err := d.Send(ctx, codec.Packet{Data: nonIDR}); err != nil {
			t.Fatalf("Send non-IDR while waiting for keyframe: %v", err)
		}
		// A corrupt IDR slice must still be rejected.
		corruptIDR := []byte{0, 0, 0, 1, 0x65, 0x00}
		if err := d.Send(ctx, codec.Packet{Data: corruptIDR}); !errors.Is(err, codec.ErrInvalidData) {
			t.Fatalf("corrupt IDR while waiting for keyframe: got %v, want ErrInvalidData", err)
		}
	})
}
