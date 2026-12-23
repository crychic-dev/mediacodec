package vpx

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/testutil"
	"github.com/crychic-dev/mediacodec/mediaformat/ivf"
)

// readIVF returns the frames of an IVF file.
func readIVF(t *testing.T, path string) [][]byte {
	t.Helper()
	r, err := ivf.NewReader(bytes.NewReader(testutil.ReadFile(t, path)))
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	for {
		f, _, err := r.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, f)
	}
}

// probeKeyframes returns ffprobe's key flag of every packet.
func probeKeyframes(t *testing.T, path string) []bool {
	t.Helper()
	ffprobe, err := testutil.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not found in PATH")
	}
	out, err := testutil.Command(ffprobe, "-hide_banner", "-loglevel", "error", "-i", path,
		"-show_entries", "packet=flags", "-of", "csv=p=0").Output()
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	var keys []bool
	for _, line := range strings.Fields(string(out)) {
		keys = append(keys, strings.HasPrefix(line, "K"))
	}
	return keys
}

// TestParseMatchesFFprobe parses every packet of libvpx streams, with
// hidden frames (VP9: in superframes) and a size that is no multiple of
// the block size, and compares the key frames with ffprobe's.
func TestParseMatchesFFprobe(t *testing.T) {
	const w, h = 322, 182
	for _, c := range []codec.Codec{codec.VP8, codec.VP9} {
		t.Run(c, func(t *testing.T) {
			path := testutil.GenerateVPX(t, c, w, h, 60)
			frames := readIVF(t, path)
			keys := probeKeyframes(t, path)
			if len(keys) != len(frames) {
				t.Fatalf("ffprobe lists %d packets, the file has %d", len(keys), len(frames))
			}
			parse := ParseVP8
			if c == codec.VP9 {
				parse = ParseVP9
			}
			hidden := 0
			for i, f := range frames {
				hdr, err := parse(f)
				if err != nil {
					t.Fatalf("packet %d: %v", i, err)
				}
				if hdr.Keyframe != keys[i] {
					t.Errorf("packet %d: Keyframe %v, ffprobe %v", i, hdr.Keyframe, keys[i])
				}
				if !hdr.Show {
					hidden++
				}
				if hdr.Keyframe && (hdr.Width != w || hdr.Height != h || hdr.Profile != 0 || hdr.BitDepth != 8 || !hdr.SubsamplingX || !hdr.SubsamplingY) {
					t.Errorf("packet %d: %+v, want a %dx%d 8-bit 4:2:0 profile 0 key frame", i, hdr, w, h)
				}
			}
			if c == codec.VP8 && hidden == 0 {
				t.Error("no hidden frame; the stream does not exercise show_frame")
			}
		})
	}
}

// TestParseVP9ColorConfig reads the colour description and subsampling of
// a profile 1 (4:4:4) stream tagged BT.709 full range.
func TestParseVP9ColorConfig(t *testing.T) {
	ffmpeg := testutil.RequireFFmpeg(t)
	if !testutil.HasEncoder(t, "libvpx-vp9") {
		t.Skip("ffmpeg has no libvpx-vp9 encoder")
	}
	path := filepath.Join(testutil.TempDir(t), "444.ivf")
	cmd := testutil.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=64x48:rate=30", "-frames:v", "2", "-pix_fmt", "yuv444p",
		"-colorspace", "bt709", "-color_range", "pc", "-c:v", "libvpx-vp9", "-f", "ivf", path)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, stderr.String())
	}
	hdr, err := ParseVP9(readIVF(t, path)[0])
	if err != nil {
		t.Fatal(err)
	}
	want := Header{Profile: 1, Keyframe: true, Show: true, Width: 64, Height: 48, BitDepth: 8, ColorSpace: 2, FullRange: true}
	if hdr != want {
		t.Errorf("got %+v, want %+v", hdr, want)
	}
}

// TestParseTruncated checks that every prefix of a key frame header is
// either read or refused, never read past.
func TestParseTruncated(t *testing.T) {
	vp8 := []byte{0x50, 0x2a, 0x00, 0x9d, 0x01, 0x2a, 0x42, 0x01, 0xb6, 0x00}
	// Profile 3 key frame, 12-bit, color_space 2, full range, 4:4:0, 4096x2160.
	vp9 := []byte{0xb1, 0x24, 0xc1, 0xa1, 0x55, 0x07, 0xff, 0x84, 0x37, 0x80}
	for _, tc := range []struct {
		name  string
		parse func([]byte) (Header, error)
		data  []byte
		want  Header
	}{
		{"vp8", ParseVP8, vp8, Header{Keyframe: true, Show: true, Width: 322, Height: 182, BitDepth: 8, SubsamplingX: true, SubsamplingY: true}},
		{"vp9", ParseVP9, vp9, Header{Profile: 3, Keyframe: true, Show: true, Width: 4096, Height: 2160, BitDepth: 12, SubsamplingY: true, ColorSpace: 2, FullRange: true}},
	} {
		got, err := tc.parse(tc.data)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %+v, %v; want %+v", tc.name, got, err, tc.want)
		}
		for n := range len(tc.data) {
			if hdr, err := tc.parse(tc.data[:n]); err == nil {
				t.Errorf("%s: %d of %d bytes parsed as %+v", tc.name, n, len(tc.data), hdr)
			}
		}
	}
}
