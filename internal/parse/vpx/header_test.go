package vpx

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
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
			hidden, superframes := 0, 0
			for i, f := range frames {
				if sf, err := Superframe(f); err != nil {
					t.Fatalf("packet %d: %v", i, err)
				} else if len(sf) > 1 {
					superframes++
				}
				hdr, err := Parse(c, f)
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
			// libvpx puts VP8's alternate references in packets of their
			// own and VP9's in superframes with the frame shown next.
			if c == codec.VP8 && hidden == 0 || c == codec.VP9 && (superframes == 0 || hidden != 0) {
				t.Errorf("%d hidden packets, %d superframes", hidden, superframes)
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

// TestSuperframe splits a hand-made superframe and refuses an index whose
// sizes run past the data.
func TestSuperframe(t *testing.T) {
	// Two frames of 3 and 2 bytes, sizes in two bytes each.
	marker := byte(0xc0 | 1<<3 | 1)
	sf := []byte{1, 2, 3, 4, 5, marker, 3, 0, 2, 0, marker}
	frames, err := Superframe(sf)
	if err != nil || len(frames) != 2 || !bytes.Equal(frames[0], []byte{1, 2, 3}) || !bytes.Equal(frames[1], []byte{4, 5}) {
		t.Fatalf("got %v, %v", frames, err)
	}
	if frames, err := Superframe([]byte{9, 8, 7}); err != nil || len(frames) != 1 {
		t.Errorf("plain frame: got %v, %v", frames, err)
	}
	bad := []byte{1, 2, marker, 3, 0, 2, 0, marker}
	if _, err := Superframe(bad); err == nil {
		t.Error("an index larger than its data was accepted")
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

// TestVP9Level checks the level against the picture size, the sample rate
// and the picture breadth of the VP9 level table.
func TestVP9Level(t *testing.T) {
	for _, c := range []struct {
		w, h  int
		fps   float64
		level uint8
	}{
		{320, 240, 30, 20},
		{600, 40, 30, 11}, // breadth beyond level 1's 512
		{1920, 1080, 30, 40},
		{1920, 1080, 60, 41},
		{3840, 2160, 60, 51},
		{320, 240, 0, 20},
	} {
		if got := VP9Level(c.w, c.h, c.fps); got != c.level {
			t.Errorf("VP9Level(%dx%d@%g) = %d, want %d", c.w, c.h, c.fps, got, c.level)
		}
	}
}

// TestVPCodecConfiguration compares the vpcC content with the one ffmpeg's
// MP4 muxer writes for the same libvpx stream: 4:4:4 tagged BT.709 full
// range, and 4:2:0 at two levels.
func TestVPCodecConfiguration(t *testing.T) {
	ffmpeg := testutil.RequireFFmpeg(t)
	if !testutil.HasEncoder(t, "libvpx-vp9") {
		t.Skip("ffmpeg has no libvpx-vp9 encoder")
	}
	dir := testutil.TempDir(t)
	for _, tc := range []struct {
		size string
		args []string
	}{
		{"64x48", []string{"-pix_fmt", "yuv444p", "-colorspace", "bt709", "-color_range", "pc"}},
		{"320x240", []string{"-pix_fmt", "yuv420p"}},
		{"1280x720", []string{"-pix_fmt", "yuv420p"}},
	} {
		ivfPath, mp4Path := filepath.Join(dir, tc.size+".ivf"), filepath.Join(dir, tc.size+".mp4")
		args := append([]string{"-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size=" + tc.size + ":rate=30", "-frames:v", "2"}, tc.args...)
		for _, cmd := range [][]string{
			append(args, "-c:v", "libvpx-vp9", "-f", "ivf", ivfPath),
			{"-hide_banner", "-loglevel", "error", "-y", "-i", ivfPath, "-c", "copy", mp4Path},
		} {
			var stderr bytes.Buffer
			c := testutil.Command(ffmpeg, cmd...)
			c.Stderr = &stderr
			if err := c.Run(); err != nil {
				t.Fatalf("ffmpeg: %v\n%s", err, stderr.String())
			}
		}
		mp4 := testutil.ReadFile(t, mp4Path)
		i := bytes.Index(mp4, []byte("vpcC"))
		if i < 4 || i+4+12 > len(mp4) {
			t.Fatalf("%s: no vpcC box in ffmpeg's file", tc.size)
		}
		want := mp4[i+4 : i+4+12]
		h, err := ParseVP9(readIVF(t, ivfPath)[0])
		if err != nil {
			t.Fatal(err)
		}
		if got := VPCodecConfiguration(h); !bytes.Equal(got, want) {
			t.Errorf("%s: got % x, ffmpeg wrote % x", tc.size, got, want)
		}
	}
}

func TestDecodeFrames(t *testing.T) {
	wait := true
	var got []byte
	submit := func(frame []byte) error { got = append(got, frame[0]); return nil }
	if err := DecodeFrames(codec.VP8, []byte{17, 0, 0}, &wait, submit); err != nil || !wait || len(got) != 0 {
		t.Fatalf("waiting for key: %v %v", got, err)
	}
	packet := []byte{0x82, 0x49, 0x83, 0x42, 0, 0, 0, 0, 0, 0x88, 0xc1, 9, 1, 0xc1}
	if err := DecodeFrames(codec.VP9, packet, &wait, submit); err != nil || wait || !bytes.Equal(got, []byte{0x82, 0x88}) {
		t.Fatalf("superframe: %x %v", got, err)
	}
	for _, bad := range [][]byte{nil, {0xc0, 0, 0xc0}, {0xc0, 255, 0xc0}} {
		if err := DecodeFrames(codec.VP9, bad, &wait, submit); err != codec.ErrInvalidData {
			t.Errorf("%x: %v", bad, err)
		}
	}
}
