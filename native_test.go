package mediacodec_test

import (
	"context"
	"errors"
	"runtime"
	"testing"

	"github.com/crychic-dev/mediacodec"
)

// TestNativeFormatOutsideTheBrowser: frames that stay with the decoder
// exist in the browser only; everywhere else the format is refused, not
// silently replaced.
func TestNativeFormatOutsideTheBrowser(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("the browser backend offers the Native format; see internal/webcodecs TestNativeFrames")
	}
	for _, c := range []mediacodec.Codec{mediacodec.H264, mediacodec.HEVC, mediacodec.AV1} {
		dec, err := mediacodec.NewDecoder(context.Background(), c, mediacodec.WithOutputFormat(mediacodec.Native))
		if !errors.Is(err, mediacodec.ErrUnsupported) {
			if dec != nil {
				dec.Close()
			}
			t.Errorf("%s: NewDecoder with the Native format = %v, want ErrUnsupported", c, err)
		}
	}
	if mediacodec.Native.String() != "native" || mediacodec.Native.PlaneCount() != 0 || mediacodec.Native.FrameSize(640, 480) != 0 {
		t.Errorf("Native: %s, %d planes, %d bytes", mediacodec.Native, mediacodec.Native.PlaneCount(), mediacodec.Native.FrameSize(640, 480))
	}
	if _, err := mediacodec.NewEncoder(context.Background(), mediacodec.H264, 640, 480, mediacodec.WithInputFormat(mediacodec.Native)); !errors.Is(err, mediacodec.ErrUnsupported) {
		t.Errorf("NewEncoder with the Native format = %v, want ErrUnsupported", err)
	}
}
