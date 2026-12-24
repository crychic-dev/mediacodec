//go:build !android

package mediacodec_test

import (
	"testing"

	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
)

func TestFakeVAAPIVPX(t *testing.T) {
	for _, c := range []mediacodec.Codec{mediacodec.VP8, mediacodec.VP9} {
		t.Run(c, func(t *testing.T) { checkFakeVPX(t, c) })
	}
}
func checkFakeVPX(t *testing.T, c mediacodec.Codec) {
	requireFakeVAAPI(t)
	path := testutil.GenerateVPX(t, c, 322, 182, 60)
	units := splitStream(t, c, testutil.ReadFile(t, path))
	dec := newVPXDecoder(t, c, "vaapi")
	frames := decodePackets(t, dec, units, mediacodec.NV12)
	got := fakeLog(t, "dec")
	want := ffmpegFakeLog(t, path, c)
	if len(frames) != 60 || len(got) != len(want) || len(got) <= len(frames) {
		t.Fatalf("%d displayed, submitted %d vs ffmpeg %d", len(frames), len(got), len(want))
	}
	keys := []string{"pp", "sp"}
	if c == mediacodec.VP8 {
		keys = append(keys, "iq", "prob")
	}
	for i, p := range got {
		for _, k := range keys {
			a, b := p[k], want[i][k]
			if len(a) != len(b) || len(a) == 0 {
				t.Fatalf("picture %d %s lengths %d/%d", i, k, len(a), len(b))
			}
			for j := 0; j < len(a); j += 2 {
				if a[j:j+2] != b[j:j+2] {
					t.Fatalf("picture %d %s byte %d: %s vs ffmpeg %s", i, k, j/2, a[j:j+2], b[j:j+2])
				}
			}
		}
	}
}

func TestFakeVAAPIVP9Encode(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mode      mediacodec.RateControl
		peak, pct int
	}{{"cbr", mediacodec.CBR, 1, 100}, {"vbr", mediacodec.VBR, 2, 50}} {
		t.Run(tc.name, func(t *testing.T) {
			requireFakeVAAPI(t)
			ctx := t.Context()
			enc, err := mediacodec.NewEncoder(ctx, mediacodec.VP9, 322, 182, mediacodec.WithBitrate(1000000), mediacodec.WithRateControl(tc.mode), mediacodec.WithLowLatency(), mediacodec.WithKeyframeInterval(4))
			if err != nil {
				t.Fatal(err)
			}
			defer enc.Close()
			for i := range 6 {
				if i == 1 {
					if err := enc.SetBitrate(1500000); err != nil {
						t.Fatal(err)
					}
				}
				f := testutil.NV12Frame(fakeInputFrame(i, 322, 182), 322, 182, int64(i)*testPTSStep)
				f.ForceKeyframe = i == 2
				if err := enc.Send(ctx, f); err != nil {
					t.Fatal(err)
				}
				p, err := enc.Receive(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if p.Keyframe != (i == 0 || i == 2 || i == 4) {
					t.Errorf("frame %d key=%t", i, p.Keyframe)
				}
			}
			log := fakeLog(t, "enc")
			if len(log) != 6 {
				t.Fatalf("%d submissions", len(log))
			}
			for i, target := range []int{1000000, 1500000, 1500000, 0, 1500000, 0} {
				if logInt(t, log[i], "bps") != target*tc.peak || target != 0 && logInt(t, log[i], "pct") != tc.pct {
					t.Errorf("frame %d: %v", i, log[i])
				}
			}
		})
	}
}
