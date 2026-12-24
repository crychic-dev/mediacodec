package webm_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/internal/fftest"
	"github.com/crychic-dev/mediacodec/mediaformat/webm"
)

// TestDemuxAudioCodecs reads the Vorbis, FLAC and MP3 tracks of Matroska
// files ffmpeg writes: the packets byte for byte and their times against
// ffprobe's.
func TestDemuxAudioCodecs(t *testing.T) {
	const samples = 44100*3/2 + 17
	for _, c := range []struct {
		encoder  string
		codec    mediaformat.Codec
		channels int
	}{
		{"libvorbis", mediaformat.Vorbis, 2},
		{"flac", mediaformat.FLAC, 1},
		{"libmp3lame", mediaformat.MP3, 2},
	} {
		t.Run(c.encoder, func(t *testing.T) {
			fftest.RequireFFmpeg(t)
			if !fftest.HasEncoder(t, c.encoder) {
				t.Skipf("ffmpeg has no %s encoder", c.encoder)
			}
			pcm := fftest.AudioSignal(44100, c.channels, samples)
			path := fftest.EncodeAudio(t, pcm, 44100, c.channels, "in.mka", "-c:a", c.encoder)
			d, err := webm.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			a := d.Audio()
			if a == nil {
				t.Fatal("no audio track")
			}
			f := a.Format()
			src := a.PacketSource()
			if f.Codec != c.codec || src.Codec() != c.codec || f.SampleRate != 44100 || f.Channels != c.channels || src.TimeScale() != 44100 {
				t.Fatalf("format %+v", f)
			}
			packets := readAll(t, src)
			want := fftest.AudioPackets(t, path)
			if len(packets) != len(want) {
				t.Fatalf("%d packets, ffprobe has %d", len(packets), len(want))
			}
			var data []byte
			for i, p := range packets {
				data = append(data, p.Data...)
				// ffmpeg takes the codec delay off the block times as well.
				ms := float64(p.PTS) * 1000 / 44100
				if d := ms - float64(want[i].PTS); d < -1 || d > 1 {
					t.Errorf("packet %d at %.1f ms, ffprobe says %d ms", i, ms, want[i].PTS)
				}
				if i < len(packets)-1 && p.PTS+p.Duration != packets[i+1].PTS && (i > 0 || c.codec != mediaformat.Vorbis) {
					t.Errorf("packet %d ends at %d, the next starts at %d", i, p.PTS+p.Duration, packets[i+1].PTS)
				}
			}
			if !bytes.Equal(data, fftest.AudioPayload(t, path)) {
				t.Error("packets differ from ffmpeg's")
			}
			recording := time.Duration(samples) * time.Second / 44100
			if l := src.Length(); l < recording-time.Millisecond || l > recording+60*time.Millisecond {
				t.Errorf("Length() = %v for a recording of %v", l, recording)
			}
			for _, target := range []time.Duration{0, 700 * time.Millisecond, 10 * time.Second} {
				at, err := src.SeekKeyframe(target)
				if err != nil {
					t.Fatal(err)
				}
				p, err := src.ReadPacket()
				if err != nil {
					t.Fatal(err)
				}
				if at > target || time.Duration(p.PTS)*time.Second/44100 != at {
					t.Errorf("seek to %v lands at %v, the packet is at %d", target, at, p.PTS)
				}
			}
		})
	}
}
