//go:build darwin

package mediacodec_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"unsafe"

	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
	"github.com/crychic-dev/mediacodec/internal/videotoolbox/sys"
)

// TestNativeIOSurface decodes with VideoToolbox into IOSurface-backed pixel
// buffers and compares every one, read through the buffer's base address,
// with the decoder's copy to CPU memory. It holds four frames while it
// decodes on and reads each one again when it releases it.
func TestNativeIOSurface(t *testing.T) {
	t.Setenv("MEDIACODEC_BACKENDS", "videotoolbox")
	for _, c := range []mediacodec.Codec{mediacodec.H264, mediacodec.HEVC} {
		t.Run(c, func(t *testing.T) {
			requireHardwareDecode(t, c)
			ctx := context.Background()
			dec, err := mediacodec.NewDecoder(ctx, c, mediacodec.WithNativeOutput(mediacodec.NativeIOSurface))
			if err != nil {
				t.Fatal(err)
			}
			defer dec.Close()
			if k := dec.Backend().Native; k != mediacodec.NativeIOSurface {
				t.Fatalf("native kind %s, want iosurface", k)
			}
			units := splitStream(t, c, testutil.ReadFile(t, testutil.GenerateStreamBFrames(t, c, 322, 182, 30, 2).Path))
			cpu, err := mediacodec.NewDecoder(ctx, c)
			if err != nil {
				t.Fatal(err)
			}
			want := decodePackets(t, cpu, units, mediacodec.NV12)
			cpu.Close()

			var got [][]byte
			var held []*mediacodec.Frame
			release := func(f *mediacodec.Frame, i int) {
				if !bytes.Equal(readIOSurface(t, f), got[i]) {
					t.Fatalf("frame %d changed while the caller held it", i)
				}
				f.Release()
			}
			index := map[*mediacodec.Frame]int{}
			drain := func() {
				for {
					f, err := dec.Receive(ctx)
					if errors.Is(err, mediacodec.ErrAgain) || err == io.EOF {
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					if f.Format != mediacodec.Native || len(f.Planes) != 0 {
						t.Fatalf("frame %d: format %s, %d planes", len(got), f.Format, len(f.Planes))
					}
					index[f] = len(got)
					got = append(got, readIOSurface(t, f))
					held = append(held, f)
					if len(held) > heldNativeFrames {
						release(held[0], index[held[0]])
						held = held[1:]
					}
				}
			}
			for i, u := range units {
				if err := dec.Send(ctx, mediacodec.Packet{Data: u, PTS: int64(i) * 3000}); err != nil {
					t.Fatal(err)
				}
				drain()
			}
			if err := dec.Flush(ctx); err != nil {
				t.Fatal(err)
			}
			drain()
			for _, f := range held {
				release(f, index[f])
			}
			if len(got) != len(want) {
				t.Fatalf("%d native frames, %d CPU frames", len(got), len(want))
			}
			for i := range got {
				if !bytes.Equal(got[i], want[i].pix) {
					t.Fatalf("frame %d: the pixel buffer holds another picture than the CPU copy", i)
				}
			}
		})
	}
}

// readIOSurface checks the description of a Native IOSurface frame and
// returns its visible picture as tightly packed NV12.
func readIOSurface(t *testing.T, f *mediacodec.Frame) []byte {
	t.Helper()
	d, ok := f.Native().(*mediacodec.IOSurfaceFrame)
	if !ok || d.PixelBuffer == 0 || sys.CVPixelBufferGetIOSurface(d.PixelBuffer) == 0 || d.Format != mediacodec.SurfaceNV12 {
		t.Fatalf("native %T %+v", f.Native(), f.Native())
	}
	pb := d.PixelBuffer
	if d.Visible.Dx() != f.Width || d.Visible.Dy() != f.Height || uint32(sys.CVPixelBufferGetWidthOfPlane(pb, 0)) != d.Width || uint32(sys.CVPixelBufferGetHeightOfPlane(pb, 0)) != d.Height {
		t.Fatalf("frame %dx%d: %+v", f.Width, f.Height, d)
	}
	if st := sys.CVPixelBufferLockBaseAddress(pb, sys.PixelBufferLockReadOnly); st != 0 {
		t.Fatalf("CVPixelBufferLockBaseAddress: %d", st)
	}
	defer sys.CVPixelBufferUnlockBaseAddress(pb, sys.PixelBufferLockReadOnly)
	var out []byte
	for p := 0; p < 2; p++ {
		rows, rowBytes := mediacodec.NV12.PlaneLayout(p, f.Width, f.Height)
		stride := int(sys.CVPixelBufferGetBytesPerRowOfPlane(pb, uintptr(p)))
		base := unsafe.Pointer(sys.CVPixelBufferGetBaseAddressOfPlane(pb, uintptr(p)))
		for r := 0; r < rows; r++ {
			out = append(out, unsafe.Slice((*byte)(unsafe.Add(base, r*stride)), rowBytes)...)
		}
	}
	return out
}
