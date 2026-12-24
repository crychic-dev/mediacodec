//go:build (linux || darwin || windows) && (amd64 || arm64)

package dav1d

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math/rand"
	"sync"
	"testing"

	"github.com/crychic-dev/mediacodec/internal/bitstream"
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/parse/av1"
	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
	"github.com/crychic-dev/mediacodec/mediaformat/ivf"
)

// stream encodes n frames with SVT-AV1 and returns its temporal units.
func stream(t testing.TB, w, h, n int) [][]byte {
	t.Helper()
	r, err := ivf.NewReader(bytes.NewReader(testutil.ReadFile(t, testutil.GenerateAV1(t, w, h, n))))
	if err != nil {
		t.Fatal(err)
	}
	var units [][]byte
	for {
		u, _, err := r.Next()
		if err == io.EOF {
			return units
		}
		if err != nil {
			t.Fatal(err)
		}
		units = append(units, u)
	}
}

func newDecoder(t testing.TB) codec.Decoder {
	t.Helper()
	d, err := Backend{}.NewDecoder(context.Background(), codec.DecoderConfig{Codec: codec.AV1, OutputFormat: codec.NV12, TimeScale: 90000})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// drain receives every frame ready and returns the checksums of their
// pixels.
func drain(t testing.TB, d codec.Decoder) [][32]byte {
	t.Helper()
	var sums [][32]byte
	for {
		f, err := d.Receive(context.Background())
		if errors.Is(err, codec.ErrAgain) || err == io.EOF {
			return sums
		}
		if err != nil {
			t.Fatal(err)
		}
		sums = append(sums, sha256.Sum256(append(append([]byte(nil), f.Planes[0]...), f.Planes[1]...)))
		f.Release()
	}
}

// stillSequence is the sequence header OBU of a reduced still picture.
func stillSequence(width, height int, highBitDepth, mono bool) []byte {
	w := bitstream.NewWriter()
	w.WriteBits(0, 3)  // seq_profile
	w.WriteFlag(true)  // still_picture
	w.WriteFlag(true)  // reduced_still_picture_header
	w.WriteBits(31, 5) // seq_level_idx
	w.WriteBits(15, 4) // frame_width_bits_minus_1
	w.WriteBits(15, 4) // frame_height_bits_minus_1
	w.WriteBits(uint64(width-1), 16)
	w.WriteBits(uint64(height-1), 16)
	w.WriteBits(0, 6) // superblock size, filter intra, intra edge, superres, CDEF, restoration
	w.WriteFlag(highBitDepth)
	w.WriteFlag(mono)
	w.WriteBits(0, 2) // color_description_present_flag, color_range
	if !mono {
		w.WriteBits(0, 3) // chroma_sample_position, separate_uv_delta_q
	}
	w.WriteFlag(false) // film_grain_params_present
	w.Trailing()
	return av1.AppendOBU(nil, av1.OBUSequenceHeader, w.Bytes())
}

// TestDecoderRefusesSequences checks that a sequence the backend does not
// decode is refused from its sequence header, before dav1d sees it.
func TestDecoderRefusesSequences(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name          string
		width, height int
		highBitDepth  bool
		mono          bool
		ok            bool
	}{
		{"8192x8192", 8192, 8192, false, false, true},
		{"9000x100", 9000, 100, false, false, false},
		{"100x8193", 100, 8193, false, false, false},
		{"10-bit", 64, 64, true, false, false},
		{"monochrome", 64, 64, false, true, false},
	} {
		d := newDecoder(t)
		err := d.Send(ctx, codec.Packet{Data: stillSequence(c.width, c.height, c.highBitDepth, c.mono)})
		if c.ok && err != nil || !c.ok && !errors.Is(err, codec.ErrUnsupported) {
			t.Errorf("%s: Send = %v", c.name, err)
		}
	}
}

// TestDecoderRejectsDamagedUnits feeds truncated, corrupted and random
// temporal units, with an intact key frame now and then so that dav1d
// also decodes damaged inter frames: every failure is ErrInvalidData or
// ErrUnsupported, and the C neither traps nor crashes.
func TestDecoderRejectsDamagedUnits(t *testing.T) {
	ctx := context.Background()
	units := stream(t, 128, 96, 25)
	rng := rand.New(rand.NewSource(1))
	d := newDecoder(t)
	frames, refused := 0, 0
	for i := 0; i < 600; i++ {
		p := units[0]
		if i%20 != 0 {
			p = append([]byte(nil), units[1+i%(len(units)-1)]...)
			switch i % 4 {
			case 0:
				p = p[:rng.Intn(len(p))]
			case 1, 2:
				for range 1 + rng.Intn(4) {
					p[rng.Intn(len(p))] ^= byte(1 + rng.Intn(255))
				}
			default:
				rng.Read(p[min(len(p), 2):])
			}
		}
		err := d.Send(ctx, codec.Packet{Data: p, PTS: int64(i)})
		if err != nil && !errors.Is(err, codec.ErrInvalidData) && !errors.Is(err, codec.ErrUnsupported) {
			t.Fatalf("unit %d: %v, want ErrInvalidData or ErrUnsupported", i, err)
		}
		if err != nil {
			refused++
		}
		frames += len(drain(t, d))
	}
	t.Logf("600 units: %d frames, %d refused", frames, refused)
}

// TestDecodersRunInParallel decodes one stream on several decoders at
// once: each has its own shadow stack and dav1d context, and the tables
// dav1d shares are set up once.
func TestDecodersRunInParallel(t *testing.T) {
	units := stream(t, 128, 96, 30)
	decode := func() [][32]byte {
		d, err := Backend{}.NewDecoder(context.Background(), codec.DecoderConfig{Codec: codec.AV1, OutputFormat: codec.NV12, TimeScale: 90000})
		if err != nil {
			t.Error(err)
			return nil
		}
		defer d.Close()
		var sums [][32]byte
		for _, u := range units {
			if err := d.Send(context.Background(), codec.Packet{Data: u}); err != nil {
				t.Error(err)
				return nil
			}
			sums = append(sums, drain(t, d)...)
		}
		return sums
	}
	const n = 4
	got := make([][][32]byte, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { got[i] = decode() })
	}
	wg.Wait()
	if len(got[0]) != len(units) {
		t.Fatalf("decoded %d frames from %d units", len(got[0]), len(units))
	}
	for i := 1; i < n; i++ {
		for j := range got[0] {
			if j >= len(got[i]) || got[i][j] != got[0][j] {
				t.Fatalf("decoder %d differs from decoder 0 at frame %d", i, j)
			}
		}
	}
}

// TestContextAndClose checks the cancelled context and the closed decoder.
func TestContextAndClose(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (Backend{}).NewDecoder(ctx, codec.DecoderConfig{Codec: codec.AV1, OutputFormat: codec.NV12}); !errors.Is(err, context.Canceled) {
		t.Fatalf("NewDecoder with a cancelled context: %v", err)
	}
	d := newDecoder(t)
	if err := d.Send(ctx, codec.Packet{Data: []byte{0x12, 0}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Send with a cancelled context: %v", err)
	}
	d.Close()
	if err := d.Send(context.Background(), codec.Packet{Data: []byte{0x12, 0}}); !errors.Is(err, codec.ErrClosed) {
		t.Fatalf("Send after Close: %v", err)
	}
}

func FuzzDecode(f *testing.F) {
	seq := stillSequence(64, 64, false, false)
	f.Add(seq, []byte{0x32, 0x10, 0x00, 0x40, 0x10, 0x00, 0x00})
	f.Add(stillSequence(16, 16, false, false), []byte{0x32, 0x04, 0xff, 0xff, 0xff, 0xff})
	f.Add([]byte{0x12, 0x00}, []byte{0x32, 0x00})
	f.Fuzz(func(t *testing.T, first, second []byte) {
		d := newDecoder(t)
		for _, p := range [][]byte{first, second, append(append([]byte(nil), first...), second...)} {
			err := d.Send(context.Background(), codec.Packet{Data: p})
			if err != nil && !errors.Is(err, codec.ErrInvalidData) && !errors.Is(err, codec.ErrUnsupported) {
				t.Fatalf("%x: %v", p, err)
			}
			drain(t, d)
		}
	})
}
