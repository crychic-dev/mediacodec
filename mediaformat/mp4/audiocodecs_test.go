package mp4_test

import (
	"bytes"
	"io"
	"testing"
	"time"

	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/flac"
	"github.com/crychic-dev/mediacodec/mediaformat/internal/fftest"
	"github.com/crychic-dev/mediacodec/mediaformat/mp4"
)

// TestDemuxMP3AndFLAC reads the MP3 and FLAC tracks of MP4 files ffmpeg
// writes and checks the packets byte for byte against its demuxer.
func TestDemuxMP3AndFLAC(t *testing.T) {
	fftest.RequireFFmpeg(t)
	const rate, samples = 44100, 44100*3/2 + 5
	for _, c := range []struct {
		encoder string
		codec   mediaformat.Codec
	}{
		{"libmp3lame", mediaformat.MP3},
		{"flac", mediaformat.FLAC},
	} {
		t.Run(c.encoder, func(t *testing.T) {
			if !fftest.HasEncoder(t, c.encoder) {
				t.Skipf("ffmpeg has no %s encoder", c.encoder)
			}
			pcm := fftest.AudioSignal(rate, 2, samples)
			path := fftest.EncodeAudio(t, pcm, rate, 2, "in.mp4", "-c:a", c.encoder)
			d, err := mp4.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			a := d.Audio()
			if a == nil {
				t.Fatal("no audio track")
			}
			f := a.Format()
			if f.Codec != c.codec || f.SampleRate != rate || f.Channels != 2 {
				t.Fatalf("format %+v", f)
			}
			if c.codec == mediaformat.FLAC {
				if si, _, err := flac.ParseConfig(f.Config); err != nil || si.SampleRate != rate {
					t.Fatalf("config: %+v, %v", si, err)
				}
			}
			src := a.PacketSource()
			var data []byte
			var n int
			for {
				p, err := src.ReadPacket()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				data = append(data, p.Data...)
				n++
			}
			if n != len(fftest.AudioPackets(t, path)) || !bytes.Equal(data, fftest.AudioPayload(t, path)) {
				t.Errorf("%d packets of %d bytes differ from ffmpeg's", n, len(data))
			}
			recording := time.Duration(samples) * time.Second / rate
			if l := src.Length(); l < recording || l > recording+60*time.Millisecond {
				t.Errorf("Length() = %v for a recording of %v", l, recording)
			}
			at, err := src.SeekKeyframe(time.Second)
			if err != nil || at > time.Second || at < 600*time.Millisecond {
				t.Errorf("seek to 1s lands at %v, %v", at, err)
			}
		})
	}
}
