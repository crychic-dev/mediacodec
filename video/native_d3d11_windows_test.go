//go:build windows

package video_test

import (
	"context"
	"errors"
	"io"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
	"github.com/crychic-dev/mediacodec/video"
)

// TestNativeD3D11 decodes with Media Foundation into shared textures: every
// frame must carry an open NT handle to an NV12 texture that covers the
// picture, while four frames are held, and Release must close the handle.
func TestNativeD3D11(t *testing.T) {
	t.Setenv("MEDIACODEC_BACKENDS", "mediafoundation")
	for _, c := range []video.Codec{video.H264, video.HEVC} {
		t.Run(c, func(t *testing.T) {
			requireHardwareDecode(t, c)
			ctx := context.Background()
			dec, err := video.NewDecoder(ctx, c, video.WithNativeOutput(video.NativeD3D11))
			if errors.Is(err, video.ErrUnsupported) {
				t.Skipf("no Media Foundation %s decoder: %v", c, err)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer dec.Close()
			if k := dec.Backend().Native; k != video.NativeD3D11 {
				t.Fatalf("native kind %s, want d3d11", k)
			}
			const w, h, n = 322, 182, 30
			units := splitStream(t, c, testutil.ReadFile(t, testutil.GenerateStreamBFrames(t, c, w, h, n, 2).Path))
			var held []*video.Frame
			release := func(f *video.Frame) {
				handle := windows.Handle(f.Native().(*video.D3D11Frame).Handle)
				f.Release()
				if handleOpen(handle) {
					t.Fatalf("handle %#x is still open after Release", handle)
				}
			}
			got := 0
			drain := func() {
				for {
					f, err := dec.Receive(ctx)
					if errors.Is(err, video.ErrAgain) || err == io.EOF {
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					d, ok := f.Native().(*video.D3D11Frame)
					if f.Format != video.Native || !ok || f.Width != w || f.Height != h {
						t.Fatalf("frame %d: %s %dx%d, native %T", got, f.Format, f.Width, f.Height, f.Native())
					}
					if d.Format != video.SurfaceNV12 || d.Visible.Dx() != w || d.Visible.Dy() != h || uint32(d.Visible.Max.X) > d.Width || uint32(d.Visible.Max.Y) > d.Height ||
						d.AcquireKey != d.ReleaseKey || !handleOpen(windows.Handle(d.Handle)) {
						t.Fatalf("frame %d: %+v", got, d)
					}
					got++
					held = append(held, f)
					if len(held) > heldNativeFrames {
						release(held[0])
						held = held[1:]
					}
				}
			}
			for i, u := range units {
				if err := dec.Send(ctx, video.Packet{Data: u, PTS: int64(i) * 3000}); err != nil {
					t.Fatal(err)
				}
				drain()
			}
			if err := dec.Flush(ctx); err != nil {
				t.Fatal(err)
			}
			drain()
			for _, f := range held {
				release(f)
			}
			if got != n {
				t.Fatalf("%d frames, want %d", got, n)
			}
		})
	}
}

var procGetHandleInformation = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetHandleInformation")

// handleOpen reports whether h is an open handle of this process.
func handleOpen(h windows.Handle) bool {
	var flags uint32
	r, _, _ := procGetHandleInformation.Call(uintptr(h), uintptr(unsafe.Pointer(&flags)))
	return r != 0
}
