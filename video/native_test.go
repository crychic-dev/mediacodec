package video_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
	"github.com/crychic-dev/mediacodec/video"
)

// heldNativeFrames is the number of Native frames the tests hold while
// they decode on: as many as a decoder lends.
const heldNativeFrames = 4

// TestNativeFormat: a decoder opened with the Native format leaves its
// frames in GPU memory and says of which kind, or none opens; Native is
// never silently replaced by a CPU format.
func TestNativeFormat(t *testing.T) {
	for _, c := range []video.Codec{video.H264, video.HEVC, video.AV1} {
		dec, err := video.NewDecoder(context.Background(), c, video.WithOutputFormat(video.Native))
		switch {
		case errors.Is(err, video.ErrUnsupported):
		case err != nil:
			t.Errorf("%s: NewDecoder with the Native format = %v", c, err)
		default:
			if dec.Backend().Native == 0 {
				t.Errorf("%s: %s took the Native format and reports no native kind", c, dec.Backend().Name)
			}
			dec.Close()
		}
	}
	if video.Native.String() != "native" || video.Native.PlaneCount() != 0 || video.Native.FrameSize(640, 480) != 0 {
		t.Errorf("Native: %s, %d planes, %d bytes", video.Native, video.Native.PlaneCount(), video.Native.FrameSize(640, 480))
	}
	if _, err := video.NewEncoder(context.Background(), video.H264, 640, 480, video.WithInputFormat(video.Native)); !errors.Is(err, video.ErrUnsupported) {
		t.Errorf("NewEncoder with the Native format = %v, want ErrUnsupported", err)
	}
}

// TestNativeOutputFallsBack: a backend that cannot leave its frames on the
// GPU still serves WithNativeOutput, with frames in CPU memory, and
// reports no native kind; WithOutputFormat(Native) does not take it.
func TestNativeOutputFallsBack(t *testing.T) {
	t.Setenv("MEDIACODEC_BACKENDS", "govpx")
	ctx := context.Background()
	const w, h = 64, 48
	enc, err := video.NewEncoder(ctx, video.VP8, w, h)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	frames := testutil.GenerateNV12Frames(t, w, h, 3)
	pkts := encodeAll(t, enc, frames, w, h)

	if _, err := video.NewDecoder(ctx, video.VP8, video.WithOutputFormat(video.Native)); !errors.Is(err, video.ErrUnsupported) {
		t.Fatalf("govpx with the Native format = %v, want ErrUnsupported", err)
	}
	for _, format := range []video.PixelFormat{video.NV12, video.RGBA} {
		dec, err := video.NewDecoder(ctx, video.VP8, video.WithNativeOutput(), video.WithOutputFormat(format))
		if err != nil {
			t.Fatal(err)
		}
		if k := dec.Backend().Native; k != 0 {
			t.Errorf("%s: govpx reports native kind %s", format, k)
		}
		n := 0
		for _, p := range pkts {
			if err := dec.Send(ctx, p); err != nil {
				t.Fatal(err)
			}
			for {
				f, err := dec.Receive(ctx)
				if errors.Is(err, video.ErrAgain) || err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if f.Format != format || f.Native() != nil || f.Validate() != nil {
					t.Errorf("%s: frame %d: format %s, native %T, %v", format, n, f.Format, f.Native(), f.Validate())
				}
				f.Release()
				n++
			}
		}
		dec.Close()
		if n != len(frames) {
			t.Errorf("%s: %d frames, want %d", format, n, len(frames))
		}
	}
}
