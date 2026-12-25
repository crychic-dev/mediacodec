package govpx

import (
	"context"
	"errors"
	"io"
	"math/rand"
	"runtime"
	"testing"

	"github.com/crychic-dev/mediacodec/internal/codec"
)

// encodeStream codes n frames of a moving gradient with the backend.
func encodeStream(t *testing.T, c codec.Codec, w, h, n int) [][]byte {
	t.Helper()
	ctx := context.Background()
	enc, err := Backend{}.NewEncoder(ctx, codec.EncoderConfig{Codec: c, Width: w, Height: h, InputFormat: codec.NV12, TimeScale: 90000, RateControl: codec.VBR, Bitrate: 500_000, LowLatency: true})
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	cw, ch := (w+1)/2, (h+1)/2
	var out [][]byte
	for i := 0; i < n; i++ {
		pix := make([]byte, w*h+cw*2*ch)
		for j := range pix[:w*h] {
			pix[j] = byte(j%w + i*3)
		}
		f := &codec.Frame{Width: w, Height: h, Format: codec.NV12, Planes: [][]byte{pix[:w*h], pix[w*h:]}, Strides: []int{w, cw * 2}, PTS: int64(i)}
		if err := enc.Send(ctx, f); err != nil {
			t.Fatal(err)
		}
		p, err := enc.Receive(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p.Data)
	}
	return out
}

func newDecoder(t *testing.T, c codec.Codec) codec.Decoder {
	t.Helper()
	d, err := Backend{}.NewDecoder(context.Background(), codec.DecoderConfig{Codec: c, OutputFormat: codec.NV12, TimeScale: 90000})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// drain receives and releases every frame ready, and counts them.
func drain(t *testing.T, d codec.Decoder) int {
	t.Helper()
	n := 0
	for {
		f, err := d.Receive(context.Background())
		if errors.Is(err, codec.ErrAgain) || err == io.EOF {
			return n
		}
		if err != nil {
			t.Fatal(err)
		}
		f.Release()
		n++
	}
}

// TestDecoderStartsAtKeyframe checks that inter frames before the first
// key frame and after a Flush are dropped rather than reported.
func TestDecoderStartsAtKeyframe(t *testing.T) {
	ctx := context.Background()
	for _, c := range []codec.Codec{codec.VP8, codec.VP9} {
		pkts := encodeStream(t, c, 64, 48, 4)
		d := newDecoder(t, c)
		for _, p := range pkts[1:] {
			if err := d.Send(ctx, codec.Packet{Data: p}); err != nil {
				t.Fatalf("%s: inter frame before the key frame: %v", c, err)
			}
		}
		if n := drain(t, d); n != 0 {
			t.Fatalf("%s: %d frames from inter frames alone", c, n)
		}
		for _, p := range pkts {
			if err := d.Send(ctx, codec.Packet{Data: p}); err != nil {
				t.Fatalf("%s: %v", c, err)
			}
		}
		if n := drain(t, d); n != len(pkts) {
			t.Fatalf("%s: %d frames from %d packets", c, n, len(pkts))
		}
		if err := d.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		if err := d.Send(ctx, codec.Packet{Data: pkts[2]}); err != nil {
			t.Fatalf("%s: inter frame after Flush: %v", c, err)
		}
		if n := drain(t, d); n != 0 {
			t.Fatalf("%s: %d frames from an inter frame after Flush", c, n)
		}
	}
}

// TestDecoderRejectsDamagedPackets feeds truncated and corrupted packets
// after a valid key frame: every failure is ErrInvalidData, and nothing
// panics.
func TestDecoderRejectsDamagedPackets(t *testing.T) {
	ctx := context.Background()
	rng := rand.New(rand.NewSource(1))
	for _, c := range []codec.Codec{codec.VP8, codec.VP9} {
		pkts := encodeStream(t, c, 96, 64, 6)
		d := newDecoder(t, c)
		if err := d.Send(ctx, codec.Packet{Data: pkts[0]}); err != nil {
			t.Fatal(err)
		}
		drain(t, d)
		for i := 0; i < 300; i++ {
			p := append([]byte(nil), pkts[1+i%5]...)
			switch i % 3 {
			case 0:
				p = p[:rng.Intn(len(p))]
			case 1:
				p[rng.Intn(len(p))] ^= byte(1 + rng.Intn(255))
			default:
				rng.Read(p)
			}
			err := d.Send(ctx, codec.Packet{Data: p})
			if err != nil && !errors.Is(err, codec.ErrInvalidData) && !errors.Is(err, codec.ErrUnsupported) {
				t.Fatalf("%s packet %d: %v, want ErrInvalidData", c, i, err)
			}
			drain(t, d)
		}
	}
}

// TestDecoderLimitsSize checks that a key frame larger than 8192x8192 is
// refused before anything is allocated for it.
func TestDecoderLimitsSize(t *testing.T) {
	// VP8 key frame tag (show_frame, first partition of 10 bytes), start
	// code, 9000x100.
	key := append([]byte{0x50, 0x01, 0x00, 0x9d, 0x01, 0x2a, 0x28, 0x23, 0x64, 0x00}, make([]byte, 32)...)
	d := newDecoder(t, codec.VP8)
	if err := d.Send(context.Background(), codec.Packet{Data: key}); !errors.Is(err, codec.ErrUnsupported) {
		t.Fatalf("9000x100 key frame: %v, want ErrUnsupported", err)
	}
	if _, err := (Backend{}).NewEncoder(context.Background(), codec.EncoderConfig{Codec: codec.VP9, Width: 9000, Height: 64, InputFormat: codec.NV12, TimeScale: 90000, RateControl: codec.VBR}); !errors.Is(err, codec.ErrUnsupported) {
		t.Fatalf("9000x64 encoder: %v, want ErrUnsupported", err)
	}
}

func TestRealtimeThreadsFollowLibwebrtc(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(0))
	for _, c := range []struct {
		codec      codec.Codec
		w, h, cpus int
		want       int
	}{
		{codec.VP8, 1920, 1080, 16, 8},
		{codec.VP8, 1280, 720, 16, 3},
		{codec.VP8, 1280, 720, 4, 2},
		{codec.VP8, 640, 480, 16, 1},
		{codec.VP9, 1280, 720, 16, 0},
	} {
		runtime.GOMAXPROCS(c.cpus)
		if got := realtimeThreads(c.codec, c.w, c.h); got != c.want {
			t.Errorf("realtimeThreads(%s, %dx%d) on %d CPUs = %d, want %d", c.codec, c.w, c.h, c.cpus, got, c.want)
		}
	}
}
