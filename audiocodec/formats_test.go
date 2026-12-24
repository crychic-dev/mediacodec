package audiocodec_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/crychic-dev/mediacodec/audiocodec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/audioutil"
	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/flac"
	"github.com/crychic-dev/mediacodec/mediaformat/mp3"
	"github.com/crychic-dev/mediacodec/mediaformat/ogg"
	"github.com/crychic-dev/mediacodec/mediaformat/wav"
)

// audioFile is a file of one of the decode-only codecs, made by ffmpeg.
type audioFile struct {
	name     string
	codec    audiocodec.Codec
	rate     int
	channels int
	// file is the name of the file, whose extension picks the container.
	file string
	args []string
	// minSNR is the agreement with ffmpeg's decoder the backends must
	// reach, in dB; +Inf asks for the same samples.
	minSNR float64
	// gapless says the container trims the stream to the recording.
	gapless bool
}

var audioFiles = []audioFile{
	{"mp3 cbr", audiocodec.MP3, 44100, 2, "a.mp3", []string{"-c:a", "libmp3lame", "-b:a", "128k"}, 0, true},
	{"mp3 vbr", audiocodec.MP3, 48000, 2, "a.mp3", []string{"-c:a", "libmp3lame", "-q:a", "2"}, 0, true},
	{"mp3 mpeg2", audiocodec.MP3, 22050, 1, "a.mp3", []string{"-c:a", "libmp3lame", "-b:a", "48k"}, 0, true},
	{"mp3 mpeg2 stereo", audiocodec.MP3, 24000, 2, "a.mp3", []string{"-c:a", "libmp3lame", "-b:a", "64k"}, 0, true},
	// LAME's tag at 8 kHz leaves 44 samples more than the recording,
	// which ffmpeg plays as well.
	{"mp3 mpeg2.5", audiocodec.MP3, 8000, 1, "a.mp3", []string{"-c:a", "libmp3lame", "-b:a", "16k"}, 0, false},
	{"mp3 mpeg2.5 11k", audiocodec.MP3, 11025, 2, "a.mp3", []string{"-c:a", "libmp3lame", "-b:a", "24k"}, 0, true},
	{"flac s16", audiocodec.FLAC, 44100, 2, "a.flac", []string{"-c:a", "flac"}, math.Inf(1), true},
	{"flac s24", audiocodec.FLAC, 48000, 1, "a.flac", []string{"-c:a", "flac", "-sample_fmt", "s32", "-bits_per_raw_sample", "24"}, 80, true},
	{"flac 5.1", audiocodec.FLAC, 48000, 6, "a.flac", []string{"-c:a", "flac"}, math.Inf(1), true},
	{"ogg flac", audiocodec.FLAC, 32000, 2, "a.oga", []string{"-c:a", "flac"}, math.Inf(1), true},
	{"vorbis", audiocodec.Vorbis, 44100, 2, "a.ogg", []string{"-c:a", "libvorbis", "-q:a", "5"}, 0, true},
	{"vorbis mono", audiocodec.Vorbis, 16000, 1, "a.ogg", []string{"-c:a", "libvorbis", "-b:a", "32k"}, 0, true},
	{"vorbis 5.1", audiocodec.Vorbis, 48000, 6, "a.ogg", []string{"-c:a", "libvorbis"}, 0, true},
	{"wav u8", audiocodec.PCMU8, 22050, 1, "a.wav", []string{"-c:a", "pcm_u8"}, math.Inf(1), true},
	{"wav s16", audiocodec.PCMS16LE, 44100, 2, "a.wav", []string{"-c:a", "pcm_s16le"}, math.Inf(1), true},
	{"wav s24", audiocodec.PCMS24LE, 48000, 2, "a.wav", []string{"-c:a", "pcm_s24le"}, 90, true},
	{"wav f32", audiocodec.PCMF32LE, 48000, 2, "a.wav", []string{"-c:a", "pcm_f32le"}, 90, true},
}

// lossySNR is the agreement with ffmpeg's decoder that a lossy codec's
// backends must reach.
const lossySNR = 60

// goBackends are the decoders in Go, which give a lossless stream's
// samples exactly.
var goBackends = map[string]bool{"goflac": true, "pcm": true}

// platformLosslessSNR is the agreement with ffmpeg that the platform's
// decoders of a lossless codec must reach; Chrome's FLAC decoder gives
// 75 dB on 16 and 24-bit streams.
const platformLosslessSNR = 70

// demuxed is what a container reader gives a player.
type demuxed struct {
	format  audiocodec.Format
	packets []audiocodec.Packet
	length  time.Duration
	seeker  mediaformat.PacketSeeker
}

func demux(t *testing.T, path string) demuxed {
	t.Helper()
	var src interface {
		mediaformat.PacketSeeker
		Format() mediaformat.AudioFormat
	}
	// The file is read through the host, where ffmpeg wrote it, so that
	// the test runs in a browser too.
	data := bytes.NewReader(testutil.ReadFile(t, path))
	var err error
	switch filepath.Ext(path) {
	case ".mp3":
		src, err = mp3.NewReader(data)
	case ".flac":
		src, err = flac.NewReader(data)
	case ".ogg", ".oga":
		src, err = ogg.NewReader(data)
	case ".wav":
		src, err = wav.NewReader(data)
	}
	if err != nil {
		t.Fatal(err)
	}
	d := demuxed{format: audiocodec.Format(src.Format()), length: src.Length(), seeker: src}
	for {
		p, err := src.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		d.packets = append(d.packets, audiocodec.Packet(p))
	}
	return d
}

// backendsFor lists the backends of this platform that decode c.
func backendsFor(t *testing.T, c audiocodec.Codec) []string {
	t.Helper()
	caps, err := audiocodec.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, cp := range caps {
		if cp.Codec == c && cp.Direction == audiocodec.Decode {
			out = append(out, cp.Backend)
		}
	}
	return out
}

// present is what a player plays of the frames: the samples from PTS 0
// on, each frame cut to its packet's Duration.
func present(frames []*audiocodec.Frame, packets []audiocodec.Packet) []int16 {
	var out []int16
	for i, f := range frames {
		s := f.Int16s()
		ch := f.Channels
		n := len(s) / ch
		start := int(max(-packets[i].PTS, 0))
		end := min(n, int(packets[i].Duration))
		if start < end {
			out = append(out, s[start*ch:end*ch]...)
		}
	}
	return out
}

// TestDecodeFormats decodes ffmpeg's files with every backend that takes
// their codec and compares the samples with ffmpeg's decoder: all of
// them, and what a player keeps after the container's trimming.
func TestDecodeFormats(t *testing.T) {
	for _, c := range audioFiles {
		t.Run(c.name, func(t *testing.T) {
			if enc := c.args[1]; strings.HasPrefix(enc, "lib") && !testutil.HasEncoder(t, enc) {
				t.Skipf("ffmpeg has no %s encoder", enc)
			}
			samples := c.rate*3/2 + 99
			pcm := testutil.AudioSignal(c.rate, c.channels, samples)
			path := testutil.EncodeAudio(t, pcm, c.rate, c.channels, c.file, c.args...)
			d := demux(t, path)
			if d.format.Codec != c.codec || d.format.SampleRate != c.rate || d.format.Channels != c.channels {
				t.Fatalf("format %+v", d.format)
			}
			if want := time.Duration(samples) * time.Second / time.Duration(c.rate); c.gapless && d.length != want {
				t.Errorf("Length() = %v, want %v", d.length, want)
			}
			all := testutil.DecodeAudio(t, path, true, "")
			played := testutil.DecodeAudio(t, path, false, "")
			minSNR := c.minSNR
			if minSNR == 0 {
				minSNR = lossySNR
			}
			backends := backendsFor(t, c.codec)
			if len(backends) == 0 {
				t.Fatalf("no backend decodes %s", c.codec)
			}
			for _, b := range backends {
				t.Run(b, func(t *testing.T) {
					withBackend(t, b)
					dec := newAudioDecoderOrSkip(t, d.format)
					frames := decodeAudio(t, dec, d.packets)
					if len(frames) != len(d.packets) {
						t.Fatalf("%d frames for %d packets", len(frames), len(d.packets))
					}
					for i, f := range frames {
						if f.PTS != d.packets[i].PTS || f.SampleRate != c.rate || f.Channels != c.channels {
							t.Fatalf("frame %d: PTS %d, %d Hz, %d channels", i, f.PTS, f.SampleRate, f.Channels)
						}
					}
					got := framesPCM(frames)
					ref := all
					if c.codec == audiocodec.Vorbis && len(ref) > len(got) {
						// ffmpeg decodes the first packet as if a short
						// block came before it; the samples lie before 0.
						ref = ref[len(ref)-len(got):]
					}
					minSNR := minSNR
					if minSNR > platformLosslessSNR && !goBackends[b] {
						// A platform decoder may hand out float samples,
						// which round differently on the way back to 16
						// bits.
						minSNR = platformLosslessSNR
					}
					shift, snr := testutil.AudioAlignment(ref, got, c.channels, 2000)
					if shift != 0 || snr < minSNR || len(got) != len(ref) {
						t.Errorf("%d samples, shifted by %d at %.1f dB against ffmpeg's %d", len(got), shift, snr, len(ref))
					}
					t.Logf("%.1f dB against ffmpeg", snr)
					kept := present(frames, d.packets)
					if snr := testutil.AudioSNR(played, kept); snr < minSNR || len(kept) != len(played) {
						t.Errorf("a player keeps %d samples at %.1f dB against ffmpeg's %d", len(kept), snr, len(played))
					}
					if c.gapless && len(kept) != len(pcm) {
						t.Errorf("a player keeps %d samples of a recording of %d", len(kept), len(pcm))
					}
				})
			}
		})
	}
}

// TestDecodeAfterSeek seeks the readers and decodes from where they land:
// from the target on, the samples are those of a decode from the start.
func TestDecodeAfterSeek(t *testing.T) {
	for _, i := range []int{1, 3, 6, 10, 13} {
		c := audioFiles[i]
		t.Run(c.name, func(t *testing.T) {
			if enc := c.args[1]; strings.HasPrefix(enc, "lib") && !testutil.HasEncoder(t, enc) {
				t.Skipf("ffmpeg has no %s encoder", enc)
			}
			pcm := testutil.AudioSignal(c.rate, c.channels, c.rate*3)
			path := testutil.EncodeAudio(t, pcm, c.rate, c.channels, c.file, c.args...)
			d := demux(t, path)
			for _, b := range backendsFor(t, c.codec) {
				t.Run(b, func(t *testing.T) {
					withBackend(t, b)
					dec := newAudioDecoderOrSkip(t, d.format)
					ref := byTime(decodeAudio(t, dec, d.packets), c.channels)
					for _, target := range []time.Duration{700 * time.Millisecond, 2 * time.Second} {
						at, err := d.seeker.SeekKeyframe(target)
						if err != nil {
							t.Fatal(err)
						}
						var packets []audiocodec.Packet
						end := (target + 200*time.Millisecond).Nanoseconds() * int64(c.rate) / int64(time.Second)
						for len(packets) == 0 || packets[len(packets)-1].PTS < end {
							p, err := d.seeker.ReadPacket()
							if err != nil {
								break
							}
							packets = append(packets, audiocodec.Packet(p))
						}
						if len(packets) == 0 {
							t.Fatalf("nothing after a seek to %v (at %v)", target, at)
						}
						got := byTime(decodeAudio(t, dec, packets), c.channels)
						from := target.Nanoseconds() * int64(c.rate) / int64(time.Second)
						var checked int
						for pts, s := range got {
							if pts < from {
								continue
							}
							if r, ok := ref[pts]; !ok || r != s {
								t.Fatalf("seek to %v (at %v): sample at %d is %d, %d from the start", target, at, pts, s, r)
							}
							checked++
						}
						if checked == 0 {
							t.Errorf("seek to %v (at %v): no sample at or after the target", target, at)
						}
					}
				})
			}
		})
	}
}

// TestDecodeFormatsGarbage feeds the decoders of the decode-only codecs
// noise and damaged packets: each is refused with ErrInvalidData or
// decoded, and the decoder goes on with the next.
func TestDecodeFormatsGarbage(t *testing.T) {
	for _, i := range []int{0, 3, 6, 10, 14} {
		c := audioFiles[i]
		t.Run(c.name, func(t *testing.T) {
			if enc := c.args[1]; strings.HasPrefix(enc, "lib") && !testutil.HasEncoder(t, enc) {
				t.Skipf("ffmpeg has no %s encoder", enc)
			}
			pcm := testutil.AudioSignal(c.rate, c.channels, c.rate/2)
			path := testutil.EncodeAudio(t, pcm, c.rate, c.channels, c.file, c.args...)
			d := demux(t, path)
			noise := testutil.PCMBytes(testutil.AudioNoise(4096))
			for _, b := range backendsFor(t, c.codec) {
				t.Run(b, func(t *testing.T) {
					withBackend(t, b)
					dec := newAudioDecoderOrSkip(t, d.format)
					ctx := context.Background()
					for k, p := range d.packets {
						data := append([]byte(nil), p.Data...)
						switch k % 3 {
						case 0:
							data = noise[k*7%2000 : k*7%2000+len(data)%2000+1]
						case 1:
							for j := 2; j < len(data); j += 5 {
								data[j] ^= 0x5A
							}
						}
						p.Data = data
						if err := dec.Send(ctx, p); err != nil && !errors.Is(err, audiocodec.ErrInvalidData) {
							t.Fatalf("packet %d: %v", k, err)
						}
						for {
							if _, err := dec.Receive(ctx); err != nil {
								break
							}
						}
					}
				})
			}
		})
	}
}

// TestSampleCounter checks the sample count the platform backends give
// each packet against the containers' packet durations.
func TestSampleCounter(t *testing.T) {
	for _, i := range []int{0, 2, 7, 10, 12} {
		c := audioFiles[i]
		t.Run(c.name, func(t *testing.T) {
			if enc := c.args[1]; strings.HasPrefix(enc, "lib") && !testutil.HasEncoder(t, enc) {
				t.Skipf("ffmpeg has no %s encoder", enc)
			}
			pcm := testutil.AudioSignal(c.rate, c.channels, c.rate)
			d := demux(t, testutil.EncodeAudio(t, pcm, c.rate, c.channels, c.file, c.args...))
			counter, err := audioutil.NewSampleCounter(d.format)
			if err != nil {
				t.Fatal(err)
			}
			for k, p := range d.packets[:len(d.packets)-1] {
				n, err := counter.Next(p.Data)
				if err != nil || int64(n) != p.Duration {
					t.Fatalf("packet %d: %d samples, %v; the container says %d", k, n, err, p.Duration)
				}
			}
		})
	}
}

// byTime maps the PTS of each sample of the first channel to the sample.
func byTime(frames []*audiocodec.Frame, channels int) map[int64]int16 {
	m := map[int64]int16{}
	for _, f := range frames {
		for i, s := range f.Int16s() {
			if i%channels == 0 {
				m[f.PTS+int64(i/channels)] = s
			}
		}
	}
	return m
}
