package containertest_test

import (
	"math"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/internal/testkit/mediatest"
	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/mp4"
)

func TestAVFileRecordsVideoAndSound(t *testing.T) {
	mediatest.RequireFFmpeg(t)
	mediatest.RequireHardware(t, mediaformat.H264, mediacodec.Encode)
	const sampleRate, channels = 48000, 2
	enc := audioEncoderOrSkip(t, mediaformat.AAC, sampleRate, channels)
	out := filepath.Join(t.TempDir(), "rec.mp4")
	f, err := mp4.CreateAVFile(out, mediaformat.H264, videoTimeScale, mediaformat.AudioFormat(enc.Format()), sampleRate)
	if err != nil {
		t.Fatal(err)
	}
	if f.Video() != f.Video() || f.Audio() != f.Audio() {
		t.Error("Video and Audio must return the same writer on every call")
	}
	const w, h, fps, frames = 320, 240, 30, 60

	// The sound: 2 s in 10 ms buffers, like a microphone callback, on
	// the same clock as the pictures (both count from 0).
	pcm := testutil.AudioSignal(sampleRate, channels, sampleRate*2)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		mediatest.EncodeAudio(t, enc, pcm, sampleRate/100, 0, f.Audio())
	}()
	encodeVideo(t, f.Video(), w, h, fps, frames)
	wg.Wait()
	if err := f.Video().Close(); err != nil { // closes the video track
		t.Fatal(err)
	}
	if err := f.Audio().Close(); err != nil { // and this, the file
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Errorf("Close after both tracks: %v", err)
	}

	mediatest.CheckDecodes(t, out)
	vs, as := mediatest.VideoStream(t, out), mediatest.AudioStream(t, out)
	t.Logf("video %s from %.4f s for %.4f s, audio %s from %.4f s for %.4f s", vs.CodecName, vs.Start(), vs.Seconds(), as.CodecName, as.Start(), as.Seconds())
	if vs.CodecName != "h264" || vs.Width != w || vs.Height != h || vs.FrameCount() != frames {
		t.Errorf("video stream %s %dx%d %d frames; want h264 %dx%d %d frames", vs.CodecName, vs.Width, vs.Height, vs.FrameCount(), w, h, frames)
	}
	if as.CodecName != "aac" || as.Rate() != sampleRate || as.Channels != channels {
		t.Errorf("audio stream %s %d Hz %d channels; want aac %d Hz %d channels", as.CodecName, as.Rate(), as.Channels, sampleRate, channels)
	}
	if math.Abs(vs.Start()) > 0.0015 || math.Abs(as.Start()) > 0.0015 {
		t.Errorf("video starts at %.4f s and audio at %.4f s; want both at 0", vs.Start(), as.Start())
	}
	if math.Abs(vs.Seconds()-2) > 0.01 || math.Abs(as.Seconds()-2) > 0.002 {
		t.Errorf("video lasts %.4f s and audio %.4f s; want 2 s each", vs.Seconds(), as.Seconds())
	}

	in, err := mp4.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	v, a := in.Video(), in.Audio()
	if v == nil || a == nil {
		t.Fatalf("read back: video %v, audio %v", v != nil, a != nil)
	}
	if v.SampleCount() != frames {
		t.Errorf("read back %d pictures, want %d", v.SampleCount(), frames)
	}
	if got, want := a.Format(), enc.Format(); got.Codec != want.Codec || got.Delay != want.Delay || got.SampleRate != want.SampleRate {
		t.Errorf("audio format read back %+v, written %+v", got, want)
	}
	if d := a.PacketSource().Length(); d != 2*time.Second {
		t.Errorf("audio length read back %v, want 2 s", d)
	}
}

// TestAVFileClose checks when the file is finished: not when one track
// writer is closed, but when both are, or on Close. Writes after that fail.
func TestAVFileClose(t *testing.T) {
	mediatest.RequireFFmpeg(t)
	const sampleRate, channels = 48000, 2
	dir := t.TempDir()
	src, err := mp4.Open(mediatest.GenerateMP4(t, dir, mediatest.MP4Options{Codec: mediaformat.H264, Width: 160, Height: 120, Frames: 30, GOP: 15}))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	v := src.Video()
	pcm := testutil.AudioSignal(sampleRate, channels, sampleRate)

	for _, byTracks := range []bool{true, false} {
		name := "file"
		if byTracks {
			name = "track_writers"
		}
		t.Run(name, func(t *testing.T) {
			enc := audioEncoderOrSkip(t, mediaformat.AAC, sampleRate, channels)
			path := filepath.Join(dir, name+".mp4")
			f, err := mp4.CreateAVFile(path, v.Codec, v.TimeScale, mediaformat.AudioFormat(enc.Format()), sampleRate)
			if err != nil {
				t.Fatal(err)
			}
			for i := range v.SampleCount() {
				p, err := v.Packet(i)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.WriteVideoPacket(p); err != nil {
					t.Fatal(err)
				}
			}
			if byTracks {
				// Twice is still one track; the audio track is still
				// open, so the file takes its packets below.
				for range 2 {
					if err := f.Video().Close(); err != nil {
						t.Fatal(err)
					}
				}
			}
			mediatest.EncodeAudio(t, enc, pcm, 1024, 0, f.Audio())
			if byTracks {
				err = f.Audio().Close()
			} else {
				err = f.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := f.WriteVideoPacket(mediaformat.Packet{}); err == nil {
				t.Error("WriteVideoPacket after the file was finished succeeded")
			}
			if err := f.Close(); err != nil {
				t.Errorf("second Close: %v", err)
			}
			mediatest.CheckDecodes(t, path)
			if vs, as := mediatest.VideoStream(t, path), mediatest.AudioStream(t, path); vs.CodecName != "h264" || as.CodecName != "aac" {
				t.Errorf("streams %s and %s; want h264 and aac", vs.CodecName, as.CodecName)
			}
		})
	}
}

// TestCreateAVFileRejects checks that a format the muxer cannot write is
// refused up front.
func TestCreateAVFileRejects(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("CreateAVFile creates the file before it checks the formats, and js has no file system")
	}
	dir := t.TempDir()
	if _, err := mp4.CreateAVFile(filepath.Join(dir, "a.mp4"), mediaformat.AV1, 90000, mediaformat.AudioFormat{Codec: mediaformat.AAC, SampleRate: 48000, Channels: 2}, 48000); err == nil {
		t.Error("AV1 video accepted")
	}
	if _, err := mp4.CreateAVFile(filepath.Join(dir, "b.mp4"), mediaformat.H264, 90000, mediaformat.AudioFormat{Codec: mediaformat.AAC}, 48000); err == nil {
		t.Error("audio without a sample rate accepted")
	}
}
