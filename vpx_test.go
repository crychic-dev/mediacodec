package mediacodec_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/internal/testutil"
	"github.com/crychic-dev/mediacodec/mediaformat/ivf"
)

var vpxCodecs = []mediacodec.Codec{mediacodec.VP8, mediacodec.VP9}

// writeIVF stores packets as an IVF file for ffmpeg.
func writeIVF(t *testing.T, c mediacodec.Codec, w, h int, pkts []mediacodec.Packet) string {
	t.Helper()
	var buf bytes.Buffer
	iw := ivf.NewWriter(&buf, map[mediacodec.Codec]string{mediacodec.VP8: "VP80", mediacodec.VP9: "VP90"}[c], w, h, 1, testFPS)
	for i, p := range pkts {
		if err := iw.WriteFrame(p.Data, uint64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := iw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "out.ivf")
	testutil.WriteFile(t, path, buf.Bytes())
	return path
}

// cropNV12 cuts the top left w x h of a tightly packed NV12 picture of
// size fw x fh.
func cropNV12(f []byte, fw, fh, w, h int) []byte {
	cw, ch := (w+1)/2, (h+1)/2
	out := make([]byte, 0, w*h+cw*2*ch)
	for r := 0; r < h; r++ {
		out = append(out, f[r*fw:r*fw+w]...)
	}
	uv := f[fw*fh:]
	for r := 0; r < ch; r++ {
		out = append(out, uv[r*fw:r*fw+cw*2]...)
	}
	return out
}

// requireGo checks that a VP8 or VP9 coder came from the Go backend, which
// is the only one that has them so far.
func requireGo(t *testing.T, b mediacodec.BackendInfo) {
	t.Helper()
	if b.Name != "govpx" || b.Hardware {
		t.Fatalf("backend %+v, want govpx in software", b)
	}
}

// TestDecodeVPXMatchesReference decodes libvpx streams with hidden
// alternate reference frames (VP9: in superframes), also of a size that is
// no multiple of the block size, and compares every frame with ffmpeg's
// decoder bit for bit.
func TestDecodeVPXMatchesReference(t *testing.T) {
	for _, c := range vpxCodecs {
		for _, size := range [][2]int{{320, 240}, {322, 182}} {
			t.Run(fmt.Sprintf("%s-%dx%d", c, size[0], size[1]), func(t *testing.T) {
				w, h := size[0], size[1]
				path := testutil.GenerateVPX(t, c, w, h, 60)
				want := testutil.ReferenceNV12(t, path, c, w, h)
				units := splitStream(t, c, testutil.ReadFile(t, path))
				superframes := 0
				for _, u := range units {
					if u[len(u)-1]&0xe0 == 0xc0 { // superframe index marker
						superframes++
					}
				}
				if c == mediacodec.VP8 && len(units) <= len(want) || c == mediacodec.VP9 && superframes == 0 {
					t.Fatalf("%d packets, %d superframes for %d frames; the test needs hidden frames", len(units), superframes, len(want))
				}
				dec, err := mediacodec.NewDecoder(context.Background(), c)
				if err != nil {
					t.Fatalf("NewDecoder: %v", err)
				}
				defer dec.Close()
				requireGo(t, dec.Backend())
				frames := decodePackets(t, dec, units, mediacodec.NV12)
				for i, f := range frames {
					if f.width != w || f.height != h {
						t.Fatalf("frame %d is %dx%d", i, f.width, f.height)
					}
				}
				compareChecksums(t, checksums(frames), want)
			})
		}
	}
}

// TestDecodeVPXRGBA checks the conversion of VP8 and VP9 pictures against
// ffmpeg's, which applies the matrix the stream implies.
func TestDecodeVPXRGBA(t *testing.T) {
	const minPSNR = 30.0
	for _, c := range vpxCodecs {
		t.Run(c, func(t *testing.T) {
			path := testutil.GenerateVPX(t, c, 320, 240, 20)
			want := testutil.ReferenceFrames(t, path, c, mediacodec.RGBA, 320, 240)
			dec, err := mediacodec.NewDecoder(context.Background(), c, mediacodec.WithOutputFormat(mediacodec.RGBA))
			if err != nil {
				t.Fatalf("NewDecoder: %v", err)
			}
			defer dec.Close()
			got := decodeFrames(t, dec, c, testutil.ReadFile(t, path), mediacodec.RGBA)
			if len(got) != len(want) {
				t.Fatalf("frame count: got %d want %d", len(got), len(want))
			}
			worst := 1e9
			for i := range got {
				worst = min(worst, testutil.BlockPSNR(got[i].pix, want[i], 320, 240, 8))
			}
			t.Logf("worst 8x8-block PSNR against ffmpeg: %.2f dB", worst)
			if worst < minPSNR {
				t.Fatalf("worst PSNR %.2f dB is below %.0f dB", worst, minPSNR)
			}
		})
	}
}

// TestEncodeVPXRoundTrip encodes with each rate control mode, checks the
// keyframes against ffprobe and decodes the stream with ffmpeg (libvpx's
// format) and with the library, which must agree bit for bit.
func TestEncodeVPXRoundTrip(t *testing.T) {
	for _, c := range vpxCodecs {
		for _, tc := range []struct {
			name string
			w, h int
			opts []mediacodec.EncoderOption
		}{
			{"default", 320, 240, nil},
			{"odd size", 321, 181, nil},
			{"bitrate", 320, 240, []mediacodec.EncoderOption{mediacodec.WithBitrate(1_000_000)}},
			{"cbr", 320, 240, []mediacodec.EncoderOption{mediacodec.WithBitrate(1_000_000), mediacodec.WithRateControl(mediacodec.CBR)}},
			{"quality", 320, 240, []mediacodec.EncoderOption{mediacodec.WithQuality(0.8)}},
			{"lowlatency", 320, 240, []mediacodec.EncoderOption{mediacodec.WithBitrate(2_000_000), mediacodec.WithRateControl(mediacodec.CBR), mediacodec.WithLowLatency()}},
		} {
			t.Run(c+"-"+tc.name, func(t *testing.T) {
				w, h := tc.w, tc.h
				opts := append([]mediacodec.EncoderOption{mediacodec.WithFrameRate(testFPS), mediacodec.WithKeyframeInterval(10)}, tc.opts...)
				enc, err := mediacodec.NewEncoder(t.Context(), c, w, h, opts...)
				if err != nil {
					t.Fatalf("NewEncoder: %v", err)
				}
				defer enc.Close()
				requireGo(t, enc.Backend())
				src := testutil.GenerateNV12Frames(t, w+w%2, h+h%2, 30) // ffmpeg makes even sizes only
				for i := range src {
					src[i] = cropNV12(src[i], w+w%2, h+h%2, w, h)
				}
				pkts := encodeAll(t, enc, src, w, h, 15)
				if len(pkts) != len(src) {
					t.Fatalf("got %d packets for %d frames", len(pkts), len(src))
				}
				checkTimestamps(t, pkts, false)
				path := writeIVF(t, c, w, h, pkts)
				probed := testutil.ProbeFrames(t, path, c)
				for i, p := range pkts {
					wantKey := i%10 == 0 || i == 15
					if p.Keyframe != wantKey || i < len(probed) && probed[i].Keyframe != wantKey {
						t.Errorf("packet %d: Keyframe %v, ffprobe %v, want %v", i, p.Keyframe, probed[i].Keyframe, wantKey)
					}
				}
				ref := testutil.ReferenceNV12Frames(t, path, c, w, h)
				if len(ref) != len(src) {
					t.Fatalf("ffmpeg decoded %d frames, want %d", len(ref), len(src))
				}
				worst := 1e9
				for i := range src {
					worst = min(worst, testutil.PSNRY(src[i], ref[i], w, h))
				}
				t.Logf("worst luma PSNR %.2f dB", worst)
				if worst < minPSNR {
					t.Errorf("worst luma PSNR %.1f dB, want at least %.0f", worst, minPSNR)
				}
				dec, err := mediacodec.NewDecoder(t.Context(), c)
				if err != nil {
					t.Fatalf("NewDecoder: %v", err)
				}
				defer dec.Close()
				units := make([][]byte, len(pkts))
				for i, p := range pkts {
					units[i] = p.Data
				}
				got := decodePackets(t, dec, units, mediacodec.NV12)
				wantSums := make([][32]byte, len(ref))
				for i, f := range ref {
					wantSums[i] = sha256.Sum256(f)
				}
				compareChecksums(t, checksums(got), wantSums)
			})
		}
	}
}

// TestEncodeVPXRGBA encodes RGB input and has ffmpeg convert the decoded
// pictures back: VP8 is converted with BT.601, which its decoders assume,
// and VP9 declares the BT.709 it was converted with.
func TestEncodeVPXRGBA(t *testing.T) {
	const minRGBPSNR = 35.0
	for _, c := range vpxCodecs {
		t.Run(c, func(t *testing.T) {
			src := testutil.GenerateRawFrames(t, mediacodec.RGBA, encodeWidth, encodeHeight, 10)
			enc, err := mediacodec.NewEncoder(t.Context(), c, encodeWidth, encodeHeight,
				mediacodec.WithFrameRate(testFPS), mediacodec.WithBitrate(3_000_000), mediacodec.WithInputFormat(mediacodec.RGBA))
			if err != nil {
				t.Fatalf("NewEncoder: %v", err)
			}
			defer enc.Close()
			var pkts []mediacodec.Packet
			ctx := t.Context()
			for i, raw := range src {
				if err := enc.Send(ctx, testutil.RawFrame(raw, mediacodec.RGBA, encodeWidth, encodeHeight, int64(i)*testPTSStep)); err != nil {
					t.Fatalf("Send frame %d: %v", i, err)
				}
				p, err := enc.Receive(ctx)
				if err != nil {
					t.Fatalf("Receive: %v", err)
				}
				pkts = append(pkts, p)
			}
			path := writeIVF(t, c, encodeWidth, encodeHeight, pkts)
			got := testutil.ReferenceFrames(t, path, c, mediacodec.RGBA, encodeWidth, encodeHeight)
			if len(got) != len(src) {
				t.Fatalf("ffmpeg decoded %d frames, want %d", len(got), len(src))
			}
			worst := 1e9
			for i := range src {
				worst = min(worst, testutil.BlockPSNR(src[i], got[i], encodeWidth, encodeHeight, 8))
			}
			t.Logf("worst 8x8-block PSNR %.2f dB", worst)
			if worst < minRGBPSNR {
				t.Fatalf("worst PSNR %.2f dB is below %.0f dB", worst, minRGBPSNR)
			}
		})
	}
}

// TestEncodeVPXSetBitrate changes the target of a running VP8 and VP9
// encoder.
func TestEncodeVPXSetBitrate(t *testing.T) {
	for _, c := range vpxCodecs {
		t.Run(c, func(t *testing.T) {
			src := testutil.GenerateNV12Frames(t, encodeWidth, encodeHeight, 60)
			enc, err := mediacodec.NewEncoder(t.Context(), c, encodeWidth, encodeHeight,
				mediacodec.WithFrameRate(testFPS), mediacodec.WithBitrate(200_000), mediacodec.WithRateControl(mediacodec.CBR), mediacodec.WithLowLatency())
			if err != nil {
				t.Fatalf("NewEncoder: %v", err)
			}
			defer enc.Close()
			first := encodeAll(t, enc, src[:30], encodeWidth, encodeHeight)
			if err := enc.SetBitrate(2_000_000); err != nil {
				t.Fatalf("SetBitrate: %v", err)
			}
			second := encodeAll(t, enc, src[30:], encodeWidth, encodeHeight)
			size := func(pkts []mediacodec.Packet) (n int) {
				for _, p := range pkts[1:] {
					n += len(p.Data)
				}
				return n
			}
			t.Logf("%d bytes at 200 kbit/s, %d bytes at 2 Mbit/s", size(first), size(second))
			if size(second) < 2*size(first) {
				t.Errorf("2 Mbit/s half (%d bytes) is not at least twice the 200 kbit/s half (%d bytes)", size(second), size(first))
			}
		})
	}
}
