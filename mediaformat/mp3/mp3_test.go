package mp3_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/internal/fftest"
	"github.com/crychic-dev/mediacodec/mediaformat/mp3"
)

type mp3Case struct {
	name     string
	rate     int
	channels int
	args     []string
	// gapless says the file has a LAME tag that trims the stream.
	gapless bool
	spf     int
}

var mp3Cases = []mp3Case{
	{"cbr", 44100, 2, []string{"-b:a", "128k"}, true, 1152},
	{"vbr", 48000, 2, []string{"-q:a", "4"}, true, 1152},
	{"mpeg2 mono", 22050, 1, []string{"-b:a", "32k"}, true, 576},
	{"mpeg2.5", 8000, 1, []string{"-b:a", "16k"}, true, 576},
	{"no xing", 32000, 2, []string{"-b:a", "96k", "-write_xing", "0"}, false, 1152},
	{"id3 tags", 44100, 2, []string{"-b:a", "64k", "-id3v2_version", "4", "-write_id3v1", "1", "-metadata", "title=alice and bob"}, true, 1152},
}

// mp3File has ffmpeg encode about 1.5 s of the test signal with LAME.
func mp3File(t *testing.T, c mp3Case) (string, int) {
	t.Helper()
	fftest.RequireFFmpeg(t)
	if !fftest.HasEncoder(t, "libmp3lame") {
		t.Skip("ffmpeg has no libmp3lame encoder")
	}
	samples := c.rate*3/2 - 77
	pcm := fftest.AudioSignal(c.rate, c.channels, samples)
	args := append([]string{"-c:a", "libmp3lame"}, c.args...)
	return fftest.EncodeAudio(t, pcm, c.rate, c.channels, "in.mp3", args...), samples
}

func readAll(t *testing.T, r *mp3.Reader) []mediaformat.Packet {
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

// TestReaderMatchesFFmpeg checks the frames against ffmpeg's demuxer
// byte for byte, and the delay and length against the recording.
func TestReaderMatchesFFmpeg(t *testing.T) {
	for _, c := range mp3Cases {
		t.Run(c.name, func(t *testing.T) {
			path, samples := mp3File(t, c)
			r, err := mp3.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			f := r.Format()
			if f.Codec != mediaformat.MP3 || f.SampleRate != c.rate || f.Channels != c.channels || f.FrameSamples != c.spf {
				t.Fatalf("format %+v", f)
			}
			if c.gapless != (f.Delay > mp3.DecoderDelay) {
				t.Errorf("delay %d", f.Delay)
			}
			packets := readAll(t, r)
			var data []byte
			var total int64
			for i, p := range packets {
				if p.PTS != int64(i*c.spf-f.Delay) {
					t.Fatalf("packet %d at %d", i, p.PTS)
				}
				data = append(data, p.Data...)
				total += p.Duration
			}
			if want := fftest.AudioPayload(t, path); !bytes.Equal(data, want) {
				t.Errorf("%d packets of %d bytes differ from ffmpeg's %d bytes", len(packets), len(data), len(want))
			}
			if n := len(fftest.AudioPackets(t, path)); n != len(packets) {
				t.Errorf("%d packets, ffprobe has %d", len(packets), n)
			}
			if c.gapless {
				// The durations add up to the delay plus the recording.
				if want := int64(f.Delay + samples); total != want {
					t.Errorf("packets last %d samples, want %d", total, want)
				}
				if l, want := r.Length(), time.Duration(samples)*time.Second/time.Duration(c.rate); l != want {
					t.Errorf("Length() = %v, want %v", l, want)
				}
			} else if l, want := r.Length(), time.Duration(len(packets)*c.spf)*time.Second/time.Duration(c.rate); l != want {
				t.Errorf("Length() = %v, want %v", l, want)
			}
		})
	}
}

func TestSeek(t *testing.T) {
	c := mp3Cases[1]
	path, _ := mp3File(t, c)
	r, err := mp3.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	all := readAll(t, r)
	f := r.Format()
	for _, target := range []time.Duration{0, 300 * time.Millisecond, time.Second, 10 * time.Second} {
		at, err := r.SeekKeyframe(target)
		if err != nil {
			t.Fatal(err)
		}
		// Two frames and the reservoir before the target, and no more
		// than a few frames.
		if at > target-2*24*time.Millisecond && target > 100*time.Millisecond && target < time.Second*3/2 {
			t.Errorf("seek to %v lands at %v, too late to decode it", target, at)
		}
		if at < min(target, time.Second*3/2)-200*time.Millisecond {
			t.Errorf("seek to %v lands at %v, far before it", target, at)
		}
		p, err := r.ReadPacket()
		if err != nil {
			t.Fatal(err)
		}
		if got := time.Duration(p.PTS) * time.Second / time.Duration(f.SampleRate); got != at {
			t.Errorf("seek to %v reports %v, the packet is at %v", target, at, got)
		}
		i := slices.IndexFunc(all, func(q mediaformat.Packet) bool { return q.PTS == p.PTS })
		if i < 0 || !bytes.Equal(all[i].Data, p.Data) {
			t.Fatalf("seek to %v gave a packet the stream does not have", target)
		}
	}
}

// TestJunk reads a file with junk before the first frame and between two
// frames, and without a Xing header a plain reader still reads it.
func TestJunk(t *testing.T) {
	path, _ := mp3File(t, mp3Cases[4])
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := mp3.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	want := readAll(t, r)
	h, err := mp3.ParseHeader(want[0].Data)
	if err != nil {
		t.Fatal(err)
	}
	junk := []byte("\x00\xff\xe0junk")
	split := len(data) - len(want[0].Data)*(len(want)-3) // after the third frame
	for len(data[:split]) > 0 {
		if _, err := mp3.ParseHeader(data[split:]); err == nil {
			break
		}
		split++
	}
	mangled := slices.Concat(junk, data[:split], junk, data[split:])
	r, err = mp3.NewReader(struct{ io.Reader }{bytes.NewReader(mangled)})
	if err != nil {
		t.Fatal(err)
	}
	got := readAll(t, r)
	if len(got) != len(want) || h.SampleRate != 32000 {
		t.Fatalf("%d packets, want %d", len(got), len(want))
	}
	for i := range got {
		if !bytes.Equal(got[i].Data, want[i].Data) {
			t.Fatalf("packet %d differs", i)
		}
	}
	if r.Length() != 0 {
		t.Error("a plain reader without a Xing header reports a length")
	}
}

func TestReaderRejects(t *testing.T) {
	for name, b := range map[string][]byte{
		"empty": nil,
		"text":  bytes.Repeat([]byte("alice and bob "), 100),
		"id3":   []byte("ID3\x04\x00\x00\x00\x00\x00\x10"),
	} {
		if _, err := mp3.NewReader(bytes.NewReader(b)); !errors.Is(err, mediaformat.ErrInvalidData) {
			t.Errorf("%s: %v, want ErrInvalidData", name, err)
		}
	}
	// Layer II frames: 128 kbit/s at 48 kHz, 384 bytes each.
	frame := make([]byte, 384)
	copy(frame, []byte{0xFF, 0xFD, 0x84, 0x00})
	if _, err := mp3.NewReader(bytes.NewReader(bytes.Repeat(frame, 4))); !errors.Is(err, mediaformat.ErrUnsupported) {
		t.Errorf("Layer II: %v, want ErrUnsupported", err)
	}
}

func TestParseHeader(t *testing.T) {
	for _, tc := range []struct {
		b    []byte
		want mp3.Header
	}{
		{[]byte{0xFF, 0xFB, 0x90, 0x64}, mp3.Header{Version: mp3.MPEG1, SampleRate: 44100, Channels: 2, Bitrate: 128000, Size: 417, Samples: 1152, Mode: 1}},
		{[]byte{0xFF, 0xF3, 0x40, 0xC4}, mp3.Header{Version: mp3.MPEG2, SampleRate: 22050, Channels: 1, Bitrate: 32000, Size: 104, Samples: 576, Mode: 3}},
		{[]byte{0xFF, 0xE2, 0x28, 0xC4}, mp3.Header{Version: mp3.MPEG25, SampleRate: 8000, Channels: 1, Bitrate: 16000, Size: 144, Samples: 576, Mode: 3, CRC: true}},
	} {
		h, err := mp3.ParseHeader(tc.b)
		if err != nil || h != tc.want {
			t.Errorf("% x: %+v, %v; want %+v", tc.b, h, err, tc.want)
		}
	}
}
