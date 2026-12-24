package mediacodec_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
)

// heldNativeFrames is the number of Native frames the tests hold while
// they decode on: as many as a decoder lends.
const heldNativeFrames = 4

// TestNativeFormat: a decoder opened with the Native format leaves its
// frames in GPU memory and says of which kind, or none opens; Native is
// never silently replaced by a CPU format.
func TestNativeFormat(t *testing.T) {
	for _, c := range []mediacodec.Codec{mediacodec.H264, mediacodec.HEVC, mediacodec.AV1} {
		dec, err := mediacodec.NewDecoder(context.Background(), c, mediacodec.WithOutputFormat(mediacodec.Native))
		switch {
		case errors.Is(err, mediacodec.ErrUnsupported):
		case err != nil:
			t.Errorf("%s: NewDecoder with the Native format = %v", c, err)
		default:
			if dec.Backend().Native == 0 {
				t.Errorf("%s: %s took the Native format and reports no native kind", c, dec.Backend().Name)
			}
			dec.Close()
		}
	}
	if mediacodec.Native.String() != "native" || mediacodec.Native.PlaneCount() != 0 || mediacodec.Native.FrameSize(640, 480) != 0 {
		t.Errorf("Native: %s, %d planes, %d bytes", mediacodec.Native, mediacodec.Native.PlaneCount(), mediacodec.Native.FrameSize(640, 480))
	}
	if _, err := mediacodec.NewEncoder(context.Background(), mediacodec.H264, 640, 480, mediacodec.WithInputFormat(mediacodec.Native)); !errors.Is(err, mediacodec.ErrUnsupported) {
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
	enc, err := mediacodec.NewEncoder(ctx, mediacodec.VP8, w, h)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	frames := testutil.GenerateNV12Frames(t, w, h, 3)
	pkts := encodeAll(t, enc, frames, w, h)

	if _, err := mediacodec.NewDecoder(ctx, mediacodec.VP8, mediacodec.WithOutputFormat(mediacodec.Native)); !errors.Is(err, mediacodec.ErrUnsupported) {
		t.Fatalf("govpx with the Native format = %v, want ErrUnsupported", err)
	}
	for _, format := range []mediacodec.PixelFormat{mediacodec.NV12, mediacodec.RGBA} {
		dec, err := mediacodec.NewDecoder(ctx, mediacodec.VP8, mediacodec.WithNativeOutput(), mediacodec.WithOutputFormat(format))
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
				if errors.Is(err, mediacodec.ErrAgain) || err == io.EOF {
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
