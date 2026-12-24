//go:build (linux && !android) || (windows && amd64)

package nvidia

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sort"
	"testing"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
	"github.com/crychic-dev/mediacodec/mediaformat/annexb"
)

// TestNativeCUDA decodes H.264 with B-frames into mapped device memory and
// compares every picture, copied out of the planes the frame describes,
// with the CPU path's copy of the same picture. It holds four frames while
// it decodes on.
func TestNativeCUDA(t *testing.T) {
	ctx := context.Background()
	open := func(native bool) codec.Decoder {
		cfg := codec.DecoderConfig{Codec: codec.H264, OutputFormat: codec.NV12, TimeScale: 90000}
		if native {
			cfg.NativeKinds = []codec.NativeKind{codec.NativeCUDA}
		}
		d, err := Backend{}.NewDecoder(ctx, cfg)
		if errors.Is(err, codec.ErrUnsupported) {
			t.Skipf("no NVDEC: %v", err)
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { d.Close() })
		return d
	}
	nat, cpu := open(true), open(false)
	if nat.Backend().Native != codec.NativeCUDA || cpu.Backend().Native != 0 {
		t.Fatalf("native kinds %s and %s", nat.Backend().Native, cpu.Backend().Native)
	}
	s := testutil.GenerateStreamBFrames(t, codec.H264, 322, 182, 30, 2)
	r := annexb.NewReader(bytes.NewReader(testutil.ReadFile(t, s.Path)), codec.H264)
	var units [][]byte
	for {
		au, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		units = append(units, au)
	}

	type picture struct {
		pts int64
		pix []byte
	}
	decode := func(d codec.Decoder, read func(f *codec.Frame) []byte, hold int) []picture {
		var out []picture
		var held []*codec.Frame
		drain := func() {
			for {
				f, err := d.Receive(ctx)
				if errors.Is(err, codec.ErrAgain) || err == io.EOF {
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, picture{f.PTS, read(f)})
				held = append(held, f)
				if len(held) > hold {
					held[0].Release()
					held = held[1:]
				}
			}
		}
		for i, u := range units {
			if err := d.Send(ctx, codec.Packet{Data: u, PTS: int64(i) * 3000}); err != nil {
				t.Fatal(err)
			}
			drain()
		}
		if err := d.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		drain()
		for _, f := range held {
			f.Release()
		}
		sort.Slice(out, func(i, j int) bool { return out[i].pts < out[j].pts })
		return out
	}
	dev := nat.(*decoder).dev
	got := decode(nat, func(f *codec.Frame) []byte {
		n, ok := f.Native().(*codec.CUDAFrame)
		if f.Format != codec.Native || !ok || len(n.Planes) != 2 || n.Context != dev.ctx || n.Visible.Dx() != f.Width || n.Visible.Dy() != f.Height {
			t.Fatalf("frame %+v native %+v", f, f.Native())
		}
		var pix []byte
		for p, pl := range n.Planes {
			rows, rowBytes := codec.NV12.PlaneLayout(p, f.Width, f.Height)
			x, y := n.Visible.Min.X, n.Visible.Min.Y
			if p == 1 {
				x, y = x/2*2, y/2
			}
			buf := make([]byte, rows*rowBytes)
			if err := dev.run(func() error { return copy2D(uint64(pl.Ptr), int(pl.Pitch), x, y, buf, rowBytes, rowBytes, rows) }); err != nil {
				t.Fatal(err)
			}
			pix = append(pix, buf...)
		}
		return pix
	}, 4)
	want := decode(cpu, testutil.FrameBytes, 0)
	if len(got) != len(want) {
		t.Fatalf("%d native frames, %d CPU frames", len(got), len(want))
	}
	for i := range got {
		if got[i].pts != want[i].pts || !bytes.Equal(got[i].pix, want[i].pix) {
			t.Fatalf("frame %d (PTS %d, %d) differs from the CPU copy", i, got[i].pts, want[i].pts)
		}
	}
}
