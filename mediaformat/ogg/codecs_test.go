package ogg_test

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/flac"
	"github.com/crychic-dev/mediacodec/mediaformat/internal/fftest"
	"github.com/crychic-dev/mediacodec/mediaformat/ogg"
	"github.com/crychic-dev/mediacodec/mediaformat/vorbis"
)

type oggCase struct {
	name     string
	codec    mediaformat.Codec
	rate     int
	channels int
	args     []string
}

var oggCases = []oggCase{
	{"vorbis stereo", mediaformat.Vorbis, 44100, 2, []string{"-c:a", "libvorbis", "-q:a", "4"}},
	{"vorbis mono 16k", mediaformat.Vorbis, 16000, 1, []string{"-c:a", "libvorbis", "-b:a", "32k"}},
	{"flac", mediaformat.FLAC, 48000, 2, []string{"-c:a", "flac"}},
}

func oggFile(t *testing.T, c oggCase) (string, int) {
	t.Helper()
	fftest.RequireFFmpeg(t)
	if !fftest.HasEncoder(t, c.args[1]) {
		t.Skipf("ffmpeg has no %s encoder", c.args[1])
	}
	samples := c.rate*3/2 + 111
	pcm := fftest.AudioSignal(c.rate, c.channels, samples)
	return fftest.EncodeAudio(t, pcm, c.rate, c.channels, "in.ogg", c.args...), samples
}

// TestCodecsMatchFFmpeg reads Ogg Vorbis and Ogg FLAC files and checks the
// packets byte for byte and their times against ffmpeg's demuxer.
func TestCodecsMatchFFmpeg(t *testing.T) {
	for _, c := range oggCases {
		t.Run(c.name, func(t *testing.T) {
			path, samples := oggFile(t, c)
			r, err := ogg.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			f := r.Format()
			if f.Codec != c.codec || r.Codec() != c.codec || f.SampleRate != c.rate || f.Channels != c.channels || r.TimeScale() != int32(c.rate) {
				t.Fatalf("format %+v", f)
			}
			switch c.codec {
			case mediaformat.Vorbis:
				h, headers, err := vorbis.ParseConfig(f.Config)
				if err != nil || h.SampleRate != c.rate || !bytes.Equal(headers[1], r.Tags()) {
					t.Fatalf("config: %+v, %v", h, err)
				}
			case mediaformat.FLAC:
				si, _, err := flac.ParseConfig(f.Config)
				if err != nil || si.SampleRate != c.rate || f.FrameSamples == 0 {
					t.Fatalf("config: %+v, %v", si, err)
				}
			}
			packets := readAll(t, r)
			want := fftest.AudioPackets(t, path)
			if len(packets) != len(want) {
				t.Fatalf("%d packets, ffprobe has %d", len(packets), len(want))
			}
			var data []byte
			var total int64
			for i, p := range packets {
				data = append(data, p.Data...)
				total += p.Duration
				// ffmpeg counts a first Vorbis packet that decodes to
				// nothing as if it did; the packets after it agree.
				if i > 0 && p.PTS != want[i].PTS {
					t.Errorf("packet %d at %d, ffprobe says %d", i, p.PTS, want[i].PTS)
				}
				if i > 0 && i < len(packets)-1 && p.Duration != want[i].Duration {
					t.Errorf("packet %d lasts %d, ffprobe says %d", i, p.Duration, want[i].Duration)
				}
			}
			if packets[0].PTS != 0 {
				t.Errorf("first packet at %d", packets[0].PTS)
			}
			if !bytes.Equal(data, fftest.AudioPayload(t, path)) {
				t.Error("packets differ from ffmpeg's")
			}
			if total != int64(samples) {
				t.Errorf("packets last %d samples, want %d", total, samples)
			}
			if l, want := r.Length(), time.Duration(samples)*time.Second/time.Duration(c.rate); l != want {
				t.Errorf("Length() = %v, want %v", l, want)
			}
		})
	}
}

func TestCodecsSeek(t *testing.T) {
	for _, c := range oggCases {
		path, _ := oggFile(t, c)
		r, err := ogg.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		all := readAll(t, r)
		for _, target := range []time.Duration{0, 300 * time.Millisecond, time.Second, 10 * time.Second} {
			at, err := r.SeekKeyframe(target)
			if err != nil {
				t.Fatal(err)
			}
			if at > target {
				t.Errorf("%s: seek to %v lands at %v", c.name, target, at)
			}
			p, err := r.ReadPacket()
			if err != nil {
				t.Fatal(err)
			}
			if got := time.Duration(p.PTS) * time.Second / time.Duration(c.rate); got != at {
				t.Errorf("%s: seek to %v reports %v, the packet is at %v", c.name, target, at, got)
			}
			i := slices.IndexFunc(all, func(q mediaformat.Packet) bool { return q.PTS == p.PTS })
			if i < 0 || !bytes.Equal(all[i].Data, p.Data) {
				t.Fatalf("%s: seek to %v gave a packet the stream does not have", c.name, target)
			}
			// The packets after the first have their times right.
			for j := i + 1; j < len(all) && j < i+40; j++ {
				q, err := r.ReadPacket()
				if err != nil {
					t.Fatal(err)
				}
				if q.PTS != all[j].PTS || q.Duration != all[j].Duration {
					t.Fatalf("%s: after a seek to %v packet %d is at %d+%d, want %d+%d", c.name, target, j, q.PTS, q.Duration, all[j].PTS, all[j].Duration)
				}
			}
		}
		r.Close()
	}
}
