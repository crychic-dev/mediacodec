//go:build !android

package mediacodec_test

import (
	"testing"

	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/internal/testutil"
)

func TestFakeVAAPIVP9(t *testing.T) {
	requireFakeVAAPI(t)
	path := testutil.GenerateVPX(t, mediacodec.VP9, 322, 182, 60)
	units := splitStream(t, mediacodec.VP9, testutil.ReadFile(t, path))
	dec := newVPXDecoder(t, mediacodec.VP9, "vaapi")
	frames := decodePackets(t, dec, units, mediacodec.NV12)
	got := fakeLog(t, "dec")
	want := ffmpegFakeLog(t, path, "vp9")
	if len(frames) != 60 || len(got) != len(want) || len(got) <= len(frames) {
		t.Fatalf("%d displayed, submitted %d vs ffmpeg %d", len(frames), len(got), len(want))
	}
	for i, p := range got {
		for _, k := range []string{"pp", "sp"} {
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
