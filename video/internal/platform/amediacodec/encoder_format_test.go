//go:build android || mediacodec_typecheck

package amediacodec

import (
	"maps"
	"testing"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/platform/amediacodec/sys"
)

func TestEncoderLatencyKeys(t *testing.T) {
	set := sys.AMediaFormat_setInt32
	t.Cleanup(func() { sys.AMediaFormat_setInt32 = set })
	for _, c := range []codec.Codec{codec.H264, codec.HEVC} {
		for _, tc := range []struct {
			api  int32
			low  bool
			want map[string]int32
		}{
			{28, true, map[string]int32{"max-bframes": 0}},
			{29, true, map[string]int32{"max-bframes": 0}},
			{30, true, map[string]int32{"max-bframes": 0, "latency": 1, "low-latency": 1}},
			{31, false, map[string]int32{"max-bframes": 1}},
		} {
			got := map[string]int32{}
			sys.AMediaFormat_setInt32 = func(_ uintptr, key string, v int32) { got[key] = v }
			e := encoder{cfg: codec.EncoderConfig{Codec: c, LowLatency: tc.low, BFrames: true}}
			e.setLatency(1, tc.api)
			if !maps.Equal(got, tc.want) {
				t.Errorf("%v API %d: got %v, want %v", c, tc.api, got, tc.want)
			}
		}
	}
}
