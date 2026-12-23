package audiocodec_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/crychic-dev/mediacodec/audiocodec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/testutil"
	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/ogg"
)

// opusBackends are the backends that honour every Opus encoder control
// and loss recovery.
var opusBackends = []string{"libopus", "gopus"}

// opusEncoders are the backends that honour some of the Opus encoder
// controls; a test of a control they decline skips.
var opusEncoders = []string{"libopus", "gopus", "webcodecs", "mediacodec"}

// withBackend restricts the selection to the named backend for the rest
// of the test.
func withBackend(t *testing.T, name string) {
	t.Setenv("MEDIACODEC_AUDIO_BACKENDS", name)
}

// openOpusEncoder opens a 48 kHz mono encoder on the named backend and
// skips the test when the backend is absent here.
func openOpusEncoder(t *testing.T, backend string, opts ...audiocodec.EncoderOption) audiocodec.Encoder {
	t.Helper()
	withBackend(t, backend)
	enc := newAudioEncoderOrSkip(t, audiocodec.Opus, 48000, 1, opts...)
	if got := enc.Backend().Name; got != backend {
		t.Fatalf("encoder backend %s, want %s", got, backend)
	}
	return enc
}

// writeOgg stores Opus packets as an Ogg Opus file for ffmpeg, on the
// host when the test runs in a browser.
func writeOgg(t *testing.T, format audiocodec.Format, packets []audiocodec.Packet) string {
	t.Helper()
	var file bytes.Buffer
	w, err := ogg.NewWriter(&file, mediaformat.AudioFormat(format), 48000)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range packets {
		if err := w.WritePacket(mediaformat.Packet(p)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(testutil.TempDir(t), "out.opus")
	testutil.WriteFile(t, path, file.Bytes())
	return path
}

// TestOpusEncoderControls encodes with every control set and has ffmpeg's
// libopus decode the stream; DTX must turn silence into packets of at most
// two bytes.
func TestOpusEncoderControls(t *testing.T) {
	const rate = 48000
	speech := testutil.AudioSignal(rate, 1, rate/2)
	pcm := append(append(append([]int16(nil), speech...), make([]int16, rate)...), speech...)
	for _, backend := range opusBackends {
		t.Run(backend, func(t *testing.T) {
			enc := openOpusEncoder(t, backend, audiocodec.WithBitrate(24000),
				audiocodec.WithApplication(audiocodec.ApplicationVoIP), audiocodec.WithSignal(audiocodec.SignalVoice),
				audiocodec.WithInbandFEC(), audiocodec.WithPacketLoss(20), audiocodec.WithDTX(), audiocodec.WithComplexity(5))
			format := enc.Format()
			packets := encodeAudio(t, enc, pcm, rate, 1, 4800, 0)
			small := 0
			for _, p := range packets {
				if len(p.Data) <= 2 {
					small++
				}
			}
			if small < 20 {
				t.Errorf("%d of %d packets are DTX packets, want most of the second of silence", small, len(packets))
			}
			out := testutil.DecodeAudio(t, writeOgg(t, format, packets), true, "libopus")
			if len(out) < len(pcm)+format.Delay {
				t.Fatalf("ffmpeg decoded %d samples, want at least %d", len(out), len(pcm)+format.Delay)
			}
			out = out[format.Delay:]
			shift, snr := testutil.AudioAlignment(pcm[:len(speech)], out[:len(speech)], 1, 8)
			t.Logf("%d packets, %d of them DTX, delay %d, %.1f dB at shift %d", len(packets), small, format.Delay, snr, shift)
			if snr < 8 {
				t.Errorf("ffmpeg's decode of the speech: best SNR %.1f dB at a shift of %d samples", snr, shift)
			}
		})
	}
}

// TestOpusControlsTakeEffect encodes the same signal with a control at two
// settings and requires the streams to differ, which they would not if the
// backend ignored the control. A backend that declines it skips, and so
// does one that does not repeat its stream for the same settings. The
// restricted low-delay application must shorten the delay.
func TestOpusControlsTakeEffect(t *testing.T) {
	const rate = 48000
	pcm := testutil.AudioSignal(rate, 1, rate/2)
	type opts = []audiocodec.EncoderOption
	cases := []struct {
		name string
		a, b opts
	}{
		{"application", opts{audiocodec.WithApplication(audiocodec.ApplicationVoIP)}, opts{audiocodec.WithApplication(audiocodec.ApplicationAudio)}},
		{"signal", opts{audiocodec.WithSignal(audiocodec.SignalVoice)}, opts{audiocodec.WithSignal(audiocodec.SignalMusic)}},
		{"complexity", opts{audiocodec.WithComplexity(1)}, opts{audiocodec.WithComplexity(10)}},
		{"packet loss", opts{audiocodec.WithInbandFEC(), audiocodec.WithPacketLoss(5)}, opts{audiocodec.WithInbandFEC(), audiocodec.WithPacketLoss(40)}},
	}
	for _, backend := range opusEncoders {
		for _, c := range cases {
			t.Run(backend+"/"+c.name, func(t *testing.T) {
				encode := func(o opts) []audiocodec.Packet {
					enc := openOpusEncoder(t, backend, append(opts{audiocodec.WithBitrate(24000)}, o...)...)
					return encodeAudio(t, enc, pcm, rate, 1, 4800, 0)
				}
				first, again, other := encode(c.a), encode(c.a), encode(c.b)
				if !samePackets(first, again) {
					t.Skip("the encoder makes another stream for the same settings")
				}
				if samePackets(first, other) {
					t.Errorf("the same %d packets at both settings", len(first))
				}
			})
		}
		t.Run(backend+"/low delay", func(t *testing.T) {
			low := openOpusEncoder(t, backend, audiocodec.WithApplication(audiocodec.ApplicationRestrictedLowDelay)).Format().Delay
			audio := openOpusEncoder(t, backend, audiocodec.WithApplication(audiocodec.ApplicationAudio)).Format().Delay
			if low >= audio {
				t.Errorf("restricted low delay: delay %d, want less than the %d of the audio application", low, audio)
			}
		})
	}
}

// samePackets reports whether two streams have the same packets.
func samePackets(a, b []audiocodec.Packet) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i].Data, b[i].Data) {
			return false
		}
	}
	return true
}

// TestOpusControlsValidated checks that the controls are refused for
// another codec and out of range.
func TestOpusControlsValidated(t *testing.T) {
	ctx := t.Context()
	if _, err := audiocodec.NewEncoder(ctx, audiocodec.AAC, 48000, 2, audiocodec.WithDTX()); !errors.Is(err, audiocodec.ErrUnsupported) {
		t.Errorf("AAC with DTX: %v, want ErrUnsupported", err)
	}
	for name, opt := range map[string]audiocodec.EncoderOption{
		"complexity 11":    audiocodec.WithComplexity(11),
		"packet loss 101":  audiocodec.WithPacketLoss(101),
		"application 9":    audiocodec.WithApplication(9),
		"signal 9":         audiocodec.WithSignal(9),
		"complexity -1":    audiocodec.WithComplexity(-1),
		"packet loss -1 %": audiocodec.WithPacketLoss(-1),
	} {
		if _, err := audiocodec.NewEncoder(ctx, audiocodec.Opus, 48000, 1, opt); err == nil || errors.Is(err, audiocodec.ErrUnsupported) {
			t.Errorf("%s: %v, want a range error", name, err)
		}
	}
}

// TestOpusLossRecovery drops every fifth packet of a stream with in-band
// FEC and rebuilds it with SendLost: from the next packet's FEC data and by
// concealment alone. Both give a frame of the lost length; FEC must come
// closer to the samples the lost packet decodes to, which also shows that
// the encoder put FEC data in. A stream from a backend without loss
// recovery is decoded with gopus.
func TestOpusLossRecovery(t *testing.T) {
	const rate = 48000
	ctx := t.Context()
	pcm := testutil.AudioSignal(rate, 1, 2*rate)
	for _, backend := range opusEncoders {
		t.Run(backend, func(t *testing.T) {
			enc := openOpusEncoder(t, backend, audiocodec.WithBitrate(24000), audiocodec.WithInbandFEC(), audiocodec.WithPacketLoss(30))
			format := enc.Format()
			packets := encodeAudio(t, enc, pcm, rate, 1, 4800, 0)
			decoder := backend
			if !slices.Contains(opusBackends, backend) {
				decoder = "gopus"
				withBackend(t, decoder)
			}
			ref := framesOf(t, decodeAudio(t, newAudioDecoderOrSkip(t, format), packets))

			plain := newAudioDecoderOrSkip(t, format)
			if err := plain.SendLost(ctx, 0, 960, nil); !errors.Is(err, audiocodec.ErrUnsupported) {
				t.Errorf("SendLost without WithLossRecovery: %v, want ErrUnsupported", err)
			}
			var snr [2]float64
			for k, useFEC := range []bool{true, false} {
				dec := newAudioDecoderOrSkip(t, format, audiocodec.WithLossRecovery())
				if got := dec.Backend().Name; got != decoder {
					t.Fatalf("decoder backend %s, want %s", got, decoder)
				}
				if err := dec.SendLost(ctx, 0, 100, nil); !errors.Is(err, audiocodec.ErrInvalidData) {
					t.Errorf("100 lost samples: %v, want ErrInvalidData", err)
				}
				var lostRef, lostGot []int16
				for i, p := range packets {
					if i < 5 || i%5 != 0 || i+1 == len(packets) {
						if err := dec.Send(ctx, p); err != nil {
							t.Fatal(err)
						}
						receiveFrame(t, dec)
						continue
					}
					var next []byte
					if useFEC {
						next = packets[i+1].Data
					}
					if err := dec.SendLost(ctx, p.PTS, 960, next); err != nil {
						t.Fatalf("SendLost: %v", err)
					}
					f := receiveFrame(t, dec)
					if f.PTS != p.PTS || f.Samples() != 960 {
						t.Fatalf("lost packet %d: frame of %d samples at %d, want 960 at %d", i, f.Samples(), f.PTS, p.PTS)
					}
					lostRef = append(lostRef, ref[i]...)
					lostGot = append(lostGot, f.Int16s()...)
				}
				snr[k] = testutil.AudioSNR(lostRef, lostGot)
			}
			t.Logf("lost packets rebuilt from FEC: %.1f dB, concealed: %.1f dB", snr[0], snr[1])
			if snr[0] < snr[1]+1 {
				t.Errorf("FEC gives %.1f dB, concealment %.1f dB; want FEC ahead by 1 dB at least", snr[0], snr[1])
			}
		})
	}
}

// framesOf returns the samples of every frame.
func framesOf(t *testing.T, frames []*audiocodec.Frame) [][]int16 {
	out := make([][]int16, len(frames))
	for i, f := range frames {
		out[i] = f.Int16s()
	}
	return out
}

// receiveFrame returns the one frame a Send or SendLost made.
func receiveFrame(t *testing.T, dec audiocodec.Decoder) *audiocodec.Frame {
	t.Helper()
	f, err := dec.Receive(t.Context())
	if err != nil {
		t.Fatalf("Receive: %v", err)
	}
	return f
}

// TestGopusMatchesLibopus decodes an Ogg Opus file made by ffmpeg's
// libopus with the Go backend alone and compares the samples with
// ffmpeg's libopus decoder; Probe and Backend name the Go backend.
func TestGopusMatchesLibopus(t *testing.T) {
	const rate, channels = 48000, 2
	withBackend(t, "gopus")
	caps, err := audiocodec.Probe(t.Context())
	if err != nil || len(caps) != 2 {
		t.Fatalf("Probe = %+v, %v; want gopus's two capabilities", caps, err)
	}
	for _, c := range caps {
		if c.Backend != "gopus" {
			t.Errorf("capability %+v, want gopus", c)
		}
	}
	if _, err := audiocodec.NewDecoder(t.Context(), audiocodec.Format{Codec: audiocodec.AAC, SampleRate: rate, Channels: channels}); !errors.Is(err, audiocodec.ErrUnsupported) {
		t.Errorf("AAC with gopus alone: %v, want ErrUnsupported", err)
	}

	pcm := testutil.AudioSignal(rate, channels, rate)
	path := testutil.EncodeAudio(t, pcm, rate, channels, "in.opus", "-c:a", "libopus", "-b:a", "96k")
	r, err := ogg.NewReader(bytes.NewReader(testutil.ReadFile(t, path)))
	if err != nil {
		t.Fatal(err)
	}
	var packets []audiocodec.Packet
	for {
		p, err := r.ReadPacket()
		if err != nil {
			break
		}
		packets = append(packets, audiocodec.Packet(p))
	}
	dec := newAudioDecoderOrSkip(t, audiocodec.Format(r.Format()))
	if b := dec.Backend(); b.Name != "gopus" || b.Hardware {
		t.Fatalf("decoder backend %+v, want gopus", b)
	}
	got := framesPCM(decodeAudio(t, dec, packets))
	want := testutil.DecodeAudio(t, path, true, "libopus")
	n := min(len(got), len(want))
	if n < len(pcm) {
		t.Fatalf("decoded %d samples, ffmpeg %d, want at least %d", len(got), len(want), len(pcm))
	}
	snr := testutil.AudioSNR(want[:n], got[:n])
	t.Logf("%d packets, SNR against ffmpeg's libopus %.1f dB", len(packets), snr)
	if snr < 60 {
		t.Errorf("SNR against ffmpeg's libopus %.1f dB, want at least 60", snr)
	}
}
