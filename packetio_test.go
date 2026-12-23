package mediacodec_test

import (
	"context"
	"errors"
	"testing"

	"github.com/crychic-dev/mediacodec"
)

func TestHasHardwareAgreesWithProbe(t *testing.T) {
	ctx := context.Background()
	caps, err := mediacodec.Probe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []mediacodec.Codec{mediacodec.H264, mediacodec.HEVC, mediacodec.AV1} {
		for _, dir := range []mediacodec.Direction{mediacodec.Decode, mediacodec.Encode} {
			want := false
			for _, cap := range caps {
				if cap.Codec == c && cap.Direction == dir && cap.Hardware {
					want = true
				}
			}
			if got := mediacodec.HasHardware(ctx, c, dir); got != want {
				t.Errorf("HasHardware(%s, %s) = %v, Probe says %v", c, dir, got, want)
			}
		}
	}
}

func TestPacketWriterFunc(t *testing.T) {
	boom := errors.New("boom")
	var got []int64
	var w mediacodec.PacketWriteCloser = mediacodec.PacketWriterFunc(func(p mediacodec.Packet) error {
		if p.PTS < 0 {
			return boom
		}
		got = append(got, p.PTS)
		return nil
	})
	if err := w.WritePacket(mediacodec.Packet{PTS: 7}); err != nil || len(got) != 1 || got[0] != 7 {
		t.Errorf("WritePacket: %v %v", got, err)
	}
	if err := w.WritePacket(mediacodec.Packet{PTS: -1}); !errors.Is(err, boom) {
		t.Errorf("the function's error is not returned: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}
