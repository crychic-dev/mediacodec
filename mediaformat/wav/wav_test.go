package wav_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/internal/fftest"
	"github.com/crychic-dev/mediacodec/mediaformat/wav"
)

func readAll(t *testing.T, r *wav.Reader) []mediaformat.Packet {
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

func join(packets []mediaformat.Packet) []byte {
	var b []byte
	for _, p := range packets {
		b = append(b, p.Data...)
	}
	return b
}

// TestReaderMatchesFFmpeg reads WAV files ffmpeg writes in every sample
// format, plain and extensible, and checks the samples byte for byte
// against what ffmpeg demuxes.
func TestReaderMatchesFFmpeg(t *testing.T) {
	const rate, samples = 44100, 44100*3/2 + 77
	for _, tc := range []struct {
		encoder  string
		codec    mediaformat.Codec
		channels int
	}{
		{"pcm_u8", mediaformat.PCMU8, 1},
		{"pcm_s16le", mediaformat.PCMS16LE, 2},
		{"pcm_s24le", mediaformat.PCMS24LE, 2},
		{"pcm_s32le", mediaformat.PCMS32LE, 1},
		{"pcm_f32le", mediaformat.PCMF32LE, 2},
		// More than two channels makes ffmpeg write WAVE_FORMAT_EXTENSIBLE.
		{"pcm_s16le", mediaformat.PCMS16LE, 6},
		{"pcm_s24le", mediaformat.PCMS24LE, 3},
	} {
		t.Run(tc.encoder, func(t *testing.T) {
			pcm := fftest.AudioSignal(rate, tc.channels, samples)
			path := fftest.EncodeAudio(t, pcm, rate, tc.channels, "in.wav", "-c:a", tc.encoder)
			r, err := wav.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			f := r.Format()
			if f.Codec != tc.codec || f.SampleRate != rate || f.Channels != tc.channels {
				t.Fatalf("format %+v", f)
			}
			if r.Samples() != samples {
				t.Errorf("Samples() = %d, want %d", r.Samples(), samples)
			}
			if l, want := r.Length(), time.Duration(samples)*time.Second/rate; l != want {
				t.Errorf("Length() = %v, want %v", l, want)
			}
			packets := readAll(t, r)
			var next int64
			for i, p := range packets {
				if p.PTS != next || p.Duration != int64(len(p.Data)/mediaformat.PCMSampleSize(f.Codec)/tc.channels) {
					t.Fatalf("packet %d: PTS %d, duration %d for %d bytes; want PTS %d", i, p.PTS, p.Duration, len(p.Data), next)
				}
				next += p.Duration
			}
			if next != samples {
				t.Errorf("packets hold %d samples, want %d", next, samples)
			}
			if got, want := join(packets), fftest.AudioPayload(t, path); !bytes.Equal(got, want) {
				t.Errorf("%d bytes of samples differ from ffmpeg's %d", len(got), len(want))
			}
		})
	}
}

func TestSeek(t *testing.T) {
	const rate = 8000
	pcm := fftest.AudioSignal(rate, 2, rate*2)
	path := fftest.EncodeAudio(t, pcm, rate, 2, "in.wav", "-c:a", "pcm_s16le")
	r, err := wav.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	all := join(readAll(t, r))
	for _, target := range []time.Duration{0, 1234567 * time.Microsecond, time.Second, 10 * time.Second} {
		at, err := r.SeekKeyframe(target)
		if err != nil {
			t.Fatal(err)
		}
		want := min(target, 2*time.Second) / (time.Second / rate) * (time.Second / rate)
		if at != want {
			t.Errorf("seek to %v lands at %v, want %v", target, at, want)
		}
		p, err := r.ReadPacket()
		if at == 2*time.Second {
			if err != io.EOF {
				t.Errorf("seek past the end: %v, want io.EOF", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		i := int(p.PTS) * 4
		if time.Duration(p.PTS)*time.Second/rate != at || !bytes.Equal(p.Data, all[i:i+len(p.Data)]) {
			t.Errorf("seek to %v: packet at %d does not match the file", target, p.PTS)
		}
	}
}

// header builds a WAV header for 16-bit stereo at 8 kHz with the given
// data size field.
func header(size uint32, extra ...byte) []byte {
	var b bytes.Buffer
	b.WriteString("RIFF\x00\x00\x00\x00WAVE")
	b.Write(extra)
	b.WriteString("fmt ")
	binary.Write(&b, binary.LittleEndian, struct {
		Size                 uint32
		Tag, Channels        uint16
		Rate, ByteRate       uint32
		Align, BitsPerSample uint16
	}{16, 1, 2, 8000, 32000, 4, 16})
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, size)
	return b.Bytes()
}

// TestStreamedHeader reads a file whose writer could not fill in the data
// size, and skips an unknown chunk of odd size with its pad byte.
func TestStreamedHeader(t *testing.T) {
	odd := []byte("junk\x03\x00\x00\x00abc\x00")
	data := append(header(0xFFFFFFFF, odd...), make([]byte, 4*5000+2)...)
	r, err := wav.NewReader(struct{ io.Reader }{bytes.NewReader(data)})
	if err != nil {
		t.Fatal(err)
	}
	if r.Samples() != -1 || r.Length() != 0 {
		t.Errorf("Samples() = %d, Length() = %v for an unknown size", r.Samples(), r.Length())
	}
	packets := readAll(t, r)
	if n := len(join(packets)); n != 4*5000 {
		t.Errorf("%d bytes of samples, want %d", n, 4*5000)
	}
	if _, err := r.SeekKeyframe(0); err == nil {
		t.Error("a plain reader seeks")
	}
}

func TestReaderRejects(t *testing.T) {
	ok := header(16)
	for name, b := range map[string][]byte{
		"empty":     nil,
		"not wave":  append([]byte("RIFF\x00\x00\x00\x00AVI "), ok[12:]...),
		"no data":   ok[:len(ok)-8],
		"no fmt":    []byte("RIFF\x00\x00\x00\x00WAVEdata\x04\x00\x00\x00abcd"),
		"zero chan": func() []byte { b := bytes.Clone(ok); b[22] = 0; return b }(),
		"bad align": func() []byte { b := bytes.Clone(ok); b[32] = 3; return b }(),
	} {
		if _, err := wav.NewReader(bytes.NewReader(b)); !errors.Is(err, mediaformat.ErrInvalidData) {
			t.Errorf("%s: %v, want ErrInvalidData", name, err)
		}
	}
	adpcm := bytes.Clone(ok)
	adpcm[20] = 2
	if _, err := wav.NewReader(bytes.NewReader(adpcm)); !errors.Is(err, mediaformat.ErrUnsupported) {
		t.Errorf("ADPCM: %v, want ErrUnsupported", err)
	}
	if _, err := wav.Open(os.DevNull); err == nil {
		t.Error("an empty file opens")
	}
}
