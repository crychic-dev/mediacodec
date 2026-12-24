package flac_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/flac"
	"github.com/crychic-dev/mediacodec/mediaformat/internal/fftest"
)

type flacCase struct {
	name     string
	rate     int
	channels int
	bits     int
	args     []string
}

var flacCases = []flacCase{
	{"s16 stereo", 44100, 2, 16, nil},
	{"s24 mono", 96000, 1, 24, []string{"-sample_fmt", "s32", "-bits_per_raw_sample", "24"}},
	{"s16 5.1 small blocks", 48000, 6, 16, []string{"-frame_size", "1152"}},
}

func flacFile(t *testing.T, c flacCase) (string, int) {
	t.Helper()
	samples := c.rate*3/2 + 333
	pcm := fftest.AudioSignal(c.rate, c.channels, samples)
	args := append([]string{"-c:a", "flac"}, c.args...)
	return fftest.EncodeAudio(t, pcm, c.rate, c.channels, "in.flac", args...), samples
}

func readAll(t *testing.T, r *flac.Reader) []mediaformat.Packet {
	t.Helper()
	var out []mediaformat.Packet
	for {
		p, err := r.ReadPacket()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
}

// checkPackets compares the frames with ffmpeg's demuxer byte for byte
// and checks that their times run without a gap.
func checkPackets(t *testing.T, path string, packets []mediaformat.Packet, samples int) {
	t.Helper()
	var data []byte
	var next int64
	for i, p := range packets {
		if p.PTS != next {
			t.Fatalf("packet %d at %d, want %d", i, p.PTS, next)
		}
		next += p.Duration
		data = append(data, p.Data...)
	}
	if next != int64(samples) {
		t.Errorf("packets hold %d samples, want %d", next, samples)
	}
	if want := fftest.AudioPayload(t, path); !bytes.Equal(data, want) {
		t.Errorf("%d packets of %d bytes differ from ffmpeg's %d bytes", len(packets), len(data), len(want))
	}
}

func TestReaderMatchesFFmpeg(t *testing.T) {
	for _, c := range flacCases {
		t.Run(c.name, func(t *testing.T) {
			path, samples := flacFile(t, c)
			r, err := flac.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			f := r.Format()
			si, body, err := flac.ParseConfig(f.Config)
			if err != nil || si != r.Info() || len(body) != flac.StreamInfoSize {
				t.Fatalf("config: %+v, %v", si, err)
			}
			if f.Codec != mediaformat.FLAC || f.SampleRate != c.rate || f.Channels != c.channels || si.BitsPerSample != c.bits || si.TotalSamples != int64(samples) {
				t.Fatalf("format %+v, info %+v", f, si)
			}
			checkPackets(t, path, readAll(t, r), samples)
			if l, want := r.Length(), time.Duration(samples)*time.Second/time.Duration(c.rate); l != want {
				t.Errorf("Length() = %v, want %v", l, want)
			}
		})
	}
}

// TestStreamedFile reads a file ffmpeg wrote to a pipe, whose STREAMINFO
// counts no samples, after an ID3v2 tag and with an ID3v1 tag at the end.
func TestStreamedFile(t *testing.T) {
	fftest.RequireFFmpeg(t)
	c := flacCases[0]
	path, samples := flacFile(t, c)
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-i", path, "-c:a", "flac", "-f", "flac", "-")
	piped, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	id3 := []byte("ID3\x04\x00\x00\x00\x00\x00\x05alice")
	tail := append([]byte("TAG"), make([]byte, 125)...)
	file := filepath.Join(t.TempDir(), "piped.flac")
	if err := os.WriteFile(file, slices.Concat(id3, piped, tail), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := flac.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.Info().TotalSamples != 0 {
		t.Fatalf("STREAMINFO of a piped file counts %d samples", r.Info().TotalSamples)
	}
	if l, want := r.Length(), time.Duration(samples)*time.Second/time.Duration(c.rate); l != want {
		t.Errorf("Length() = %v, want %v", l, want)
	}
	checkPackets(t, path, readAll(t, r), samples)

	plain, err := flac.NewReader(struct{ io.Reader }{bytes.NewReader(piped)})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(readAll(t, plain)); n != len(fftest.AudioPackets(t, path)) || plain.Length() != 0 {
		t.Errorf("plain reader: %d packets, length %v", n, plain.Length())
	}
}

func TestSeek(t *testing.T) {
	for _, c := range flacCases[:2] {
		path, samples := flacFile(t, c)
		r, err := flac.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		all := readAll(t, r)
		for _, target := range []time.Duration{0, 1, 300 * time.Millisecond, 1234 * time.Millisecond, 10 * time.Second} {
			at, err := r.SeekKeyframe(target)
			if err != nil {
				t.Fatal(err)
			}
			p, err := r.ReadPacket()
			if err != nil {
				t.Fatal(err)
			}
			if got := time.Duration(p.PTS) * time.Second / time.Duration(c.rate); got != at {
				t.Errorf("%s: seek to %v reports %v, the packet is at %v", c.name, target, at, got)
			}
			s := min(int64(target)*int64(c.rate)/int64(time.Second), int64(samples-1))
			if p.PTS > s || p.PTS+p.Duration <= s {
				t.Errorf("%s: seek to %v gave the frame of %d to %d", c.name, target, p.PTS, p.PTS+p.Duration)
			}
			i := slices.IndexFunc(all, func(q mediaformat.Packet) bool { return q.PTS == p.PTS })
			if i < 0 || !bytes.Equal(all[i].Data, p.Data) {
				t.Fatalf("%s: seek to %v gave a packet the stream does not have", c.name, target)
			}
		}
		r.Close()
	}
}

func TestReaderRejects(t *testing.T) {
	for name, b := range map[string][]byte{
		"empty":      nil,
		"no marker":  []byte("OggS"),
		"no info":    []byte("fLaC\x84\x00\x00\x04abcd"),
		"short info": []byte("fLaC\x80\x00\x00\x22\x10\x00"),
	} {
		if _, err := flac.NewReader(bytes.NewReader(b)); !errors.Is(err, mediaformat.ErrInvalidData) {
			t.Errorf("%s: %v, want ErrInvalidData", name, err)
		}
	}
}

func TestParseFrameHeader(t *testing.T) {
	// Fixed blocks of 4096 samples at 44.1 kHz, stereo with mid/side,
	// 16-bit, frame 2.
	b := []byte{0xFF, 0xF8, 0xC9, 0xA8, 0x02, 0}
	for _, x := range b[:5] {
		b[5] ^= x
		for range 8 {
			if b[5]&0x80 != 0 {
				b[5] = b[5]<<1 ^ 0x07
			} else {
				b[5] <<= 1
			}
		}
	}
	h, err := flac.ParseFrameHeader(b)
	want := flac.FrameHeader{Number: 2, BlockSize: 4096, SampleRate: 44100, BitsPerSample: 16, Channels: 2, Size: 6}
	if err != nil || h != want {
		t.Errorf("%+v, %v; want %+v", h, err, want)
	}
	b[5]++
	if _, err := flac.ParseFrameHeader(b); err == nil {
		t.Error("a bad CRC-8 passes")
	}
}
