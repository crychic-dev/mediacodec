// Package audiocodec decodes and encodes AAC and Opus, and decodes MP3,
// FLAC, Vorbis and PCM: packets in, interleaved PCM out, and back.
//
// The codecs run in software on every platform, and nothing needs cgo.
// The operating system's own come first; no native codec is bundled:
//
//   - macOS and iOS: AudioToolbox
//   - Windows: the Media Foundation transforms
//   - Linux: libopus for Opus, libavcodec (FFmpeg) and libfdk-aac for AAC,
//     whichever the distribution installed; the build tag
//     mediacodec_nolibav leaves libavcodec out
//   - Android: the NDK MediaCodec framework codecs
//   - browsers (GOOS=js): WebCodecs AudioDecoder and AudioEncoder
//   - everywhere, after those: codecs in Go, Opus
//     (github.com/thesyncim/gopus), MP3 (from github.com/hajimehoshi/go-mp3),
//     FLAC (github.com/mewkiz/flac), Vorbis (from
//     github.com/jfreymuth/vorbis) and PCM
//
// The native libraries are loaded at run time (github.com/ebitengine/purego,
// golang.org/x/sys on Windows); without them only the Go codecs are left,
// and NewDecoder and NewEncoder return ErrUnsupported for AAC.
//
// The package knows nothing about files. Packets and the stream format
// come from a container library such as
// github.com/crychic-dev/mediacodec/mediaformat, whose Packet and
// AudioFormat have the same fields as Packet and Format here, so a plain
// conversion carries them across:
//
//	src := track.PacketSource() // *mp4.AudioPacketSource
//	dec, err := audiocodec.NewDecoder(ctx, audiocodec.Format(src.Format()))
//	...
//	p, err := src.ReadPacket()
//	if err := dec.Send(ctx, audiocodec.Packet(p)); err != nil { ... }
//	f, err := dec.Receive(ctx) // interleaved samples in f.Data, see f.Int16s
//
//	enc, err := audiocodec.NewEncoder(ctx, audiocodec.AAC, 48000, 2,
//		audiocodec.WithBitrate(128_000))
//	...
//	if err := enc.Send(ctx, audiocodec.S16Frame(samples, 48000, 2, pts)); err != nil { ... }
//	p, err := enc.Receive(ctx) // one raw AAC access unit; enc.Format() describes the stream
//	w.WritePacket(mediaformat.Packet(p))
package audiocodec

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/crychic-dev/mediacodec/audiocodec/internal/codec"
)

// Codec names a compressed audio format. It is a plain string, like the
// codec names of mediaformat.
type Codec = codec.Codec

const (
	// AAC is MPEG-4 AAC. A Packet holds one raw access unit (no ADTS
	// header); see Format.Config.
	AAC = codec.AAC
	// Opus is the Opus codec (RFC 6716). A Packet holds one Opus packet.
	Opus = codec.Opus
	// MP3 is MPEG-1, MPEG-2 or MPEG-2.5 Audio Layer III. A Packet holds
	// one frame, header included. Decode only.
	MP3 = codec.MP3
	// FLAC is the Free Lossless Audio Codec. A Packet holds one frame;
	// see Format.Config. Decode only.
	FLAC = codec.FLAC
	// Vorbis is Vorbis I. A Packet holds one audio packet; see
	// Format.Config. Decode only.
	Vorbis = codec.Vorbis
	// PCMU8, PCMS16LE, PCMS24LE, PCMS32LE and PCMF32LE are uncompressed
	// samples, as a WAV file holds them (unsigned 8-bit, signed
	// little-endian 16, 24 and 32-bit integers, little-endian 32-bit
	// floats). Decoding converts them to the sample format asked for.
	PCMU8    = codec.PCMU8
	PCMS16LE = codec.PCMS16LE
	PCMS24LE = codec.PCMS24LE
	PCMS32LE = codec.PCMS32LE
	PCMF32LE = codec.PCMF32LE
)

type (
	// Packet is one compressed audio packet. Its fields are those of
	// mediaformat.Packet, so the two convert into each other.
	Packet = codec.Packet
	// Format describes a compressed audio stream: what a decoder needs
	// before the first packet and what an encoder produces. Its fields are
	// those of mediaformat.AudioFormat, so the two convert into each other.
	Format = codec.AudioFormat
	// SampleFormat is the memory layout of the samples of a Frame.
	SampleFormat = codec.SampleFormat
	// Frame is a run of interleaved PCM samples in Go memory.
	Frame = codec.AudioFrame
	// Decoder turns packets into frames.
	Decoder = codec.AudioDecoder
	// Encoder turns frames into packets.
	Encoder = codec.AudioEncoder
	// Direction selects decoding or encoding.
	Direction = codec.Direction
	// RateControl selects how an encoder spends its bitrate.
	RateControl = codec.RateControl
	// Capability is one codec/direction pair a backend serves.
	Capability = codec.Capability
	// UnsupportedError explains which combination is unsupported and why.
	UnsupportedError = codec.UnsupportedError
	// BackendError carries a native status code from a backend call.
	BackendError = codec.BackendError
	// BackendInfo describes the backend behind a decoder or an encoder.
	BackendInfo = codec.BackendInfo
	// Application is the use an Opus encoder is tuned for.
	Application = codec.Application
	// Signal is a hint about the input of an Opus encoder.
	Signal = codec.Signal
)

const (
	// S16 is signed 16-bit integer PCM.
	S16 = codec.S16
	// F32 is 32-bit floating point PCM with full scale at -1 and 1.
	F32 = codec.F32

	Decode = codec.Decode
	Encode = codec.Encode

	// VBR (the default) targets the bitrate on average.
	VBR = codec.VBR
	// CBR holds the bitrate constant.
	CBR = codec.CBR

	// ApplicationVoIP favours speech intelligibility.
	ApplicationVoIP = codec.ApplicationVoIP
	// ApplicationAudio favours faithfulness to the input.
	ApplicationAudio = codec.ApplicationAudio
	// ApplicationRestrictedLowDelay codes in CELT only, for the lowest
	// delay.
	ApplicationRestrictedLowDelay = codec.ApplicationRestrictedLowDelay

	// SignalAuto lets the encoder classify the input.
	SignalAuto = codec.SignalAuto
	// SignalVoice says the input is speech.
	SignalVoice = codec.SignalVoice
	// SignalMusic says the input is music.
	SignalMusic = codec.SignalMusic
)

var (
	// ErrUnsupported is matched by errors.Is for every unsupported codec,
	// direction, format or platform.
	ErrUnsupported = codec.ErrUnsupported
	// ErrAgain means "nothing to do right now": Receive has no output and
	// the caller should Send more input, or Send cannot accept input until
	// Receive has drained output.
	ErrAgain = codec.ErrAgain
	// ErrClosed is returned after Close.
	ErrClosed = codec.ErrClosed
	// ErrInvalidData is returned for input that is not a usable packet or
	// frame.
	ErrInvalidData = codec.ErrInvalidData
)

// maxConfig bounds Format.Config. An AudioSpecificConfig or an OpusHead is
// a few dozen bytes, a program config element included.
const maxConfig = 1 << 16

// S16Frame wraps interleaved 16-bit samples as an encoder input frame
// without copying: the frame shares the slice, which must stay untouched
// until Encoder.Send has returned. The opposite direction is
// Frame.Int16s.
func S16Frame(samples []int16, sampleRate, channels int, pts int64) *Frame {
	return codec.S16Frame(samples, sampleRate, channels, pts)
}

// F32Frame wraps interleaved floating point samples as an encoder input
// frame without copying, for an encoder opened with WithSampleFormat(F32).
// The opposite direction is Frame.Float32s.
func F32Frame(samples []float32, sampleRate, channels int, pts int64) *Frame {
	return codec.F32Frame(samples, sampleRate, channels, pts)
}

// backendsEnv names the environment variable that restricts the backends
// Probe, NewDecoder and NewEncoder consider and sets their order: a
// comma-separated list of backend names as reported in Capability.Backend
// (for example "libavcodec" to decode AAC with FFmpeg's library on a Linux
// machine that has libfdk-aac as well, or "gopus" for the Opus codec in
// Go). Unset or empty means every backend in its built-in order.
const backendsEnv = "MEDIACODEC_AUDIO_BACKENDS"

// candidates are the backends a request may go to: the platform's codecs,
// then those written in Go.
type candidates struct {
	platform []codec.AudioBackend
	pureGo   []codec.AudioBackend
}

// backends returns the backends to consult, honouring backendsEnv.
func backends() candidates {
	list := os.Getenv(backendsEnv)
	return candidates{
		platform: selectBackends(codec.AudioBackends(), list),
		pureGo:   selectBackends(codec.GoAudioBackends(), list),
	}
}

// chain lists the backends in the order the selection tries them.
func (c candidates) chain() []codec.AudioBackend {
	return append(append([]codec.AudioBackend(nil), c.platform...), c.pureGo...)
}

// selectBackends picks the backends named in list, in the order given
// there. Names that match no backend are ignored.
func selectBackends(all []codec.AudioBackend, list string) []codec.AudioBackend {
	if strings.TrimSpace(list) == "" {
		return all
	}
	out := []codec.AudioBackend{}
	seen := map[string]bool{}
	for _, name := range strings.Split(list, ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		if seen[name] {
			continue
		}
		seen[name] = true
		for _, b := range all {
			if b.Name() == name {
				out = append(out, b)
			}
		}
	}
	return out
}

// openFirst tries the backends until one opens. Every failure moves on to
// the next backend unless ctx is done. When nothing opens, the error lists
// the failure of every backend and matches ErrUnsupported.
func openFirst[T any](ctx context.Context, list []codec.AudioBackend, c Codec, dir Direction, open func(codec.AudioBackend) (T, error)) (T, error) {
	var zero T
	var causes []error
	for _, b := range list {
		v, err := open(b)
		if err == nil {
			return v, nil
		}
		if ctx.Err() != nil {
			return zero, err
		}
		causes = append(causes, err)
	}
	if len(causes) == 0 {
		return zero, &UnsupportedError{Codec: c, Direction: dir, Reason: "no audio backend is available on this platform"}
	}
	return zero, &UnsupportedError{Codec: c, Direction: dir, Reason: "no audio backend could open it", Causes: causes}
}

// Probe lists what the backends of this platform offer, the platform's
// codecs first. It returns an empty (non-nil) slice, not an error, when
// nothing is present.
func Probe(ctx context.Context) ([]Capability, error) {
	out := []Capability{}
	for _, b := range backends().chain() {
		caps, err := b.ProbeAudio(ctx)
		if err != nil {
			return out, fmt.Errorf("audiocodec: probe %s: %w", b.Name(), err)
		}
		out = append(out, caps...)
	}
	return out, nil
}

// NewDecoder opens a decoder for the stream format describes on the first
// backend that supports it: the platform's codecs first, then those written
// in Go. Decoder.Backend tells which one that is. A container track reports its format and an
// Encoder reports the one of its output; for a stream from elsewhere fill
// in the codec, the sample rate and the channel count. The error matches
// ErrUnsupported (and is an *UnsupportedError) when no backend can serve
// the request.
//
// Every packet yields one frame of interleaved samples (S16 unless
// WithSampleFormat says otherwise) that carries the packet's PTS. The
// decoder returns all the samples a stream codes: the Format.Delay
// samples at its start, which lie before PTS 0 in a stream that starts
// there, and the padding of its last packet are for the caller to drop.
func NewDecoder(ctx context.Context, format Format, opts ...DecoderOption) (Decoder, error) {
	cfg := codec.AudioDecoderConfig{Format: format, SampleFormat: S16}
	for _, o := range opts {
		o.applyDecoder(&cfg)
	}
	switch {
	case !codec.IsAudio(format.Codec):
		return nil, &UnsupportedError{Codec: format.Codec, Direction: Decode, Reason: "not an audio codec of this package (AAC, Opus, MP3, FLAC, Vorbis, PCM)"}
	case format.SampleRate < 0 || format.Channels < 0:
		return nil, fmt.Errorf("audiocodec: sample rate and channel count must not be negative, got %d Hz and %d channels", format.SampleRate, format.Channels)
	case format.SampleRate > math.MaxInt32 || format.Channels > math.MaxInt32 || format.FrameSamples < 0 || format.FrameSamples > math.MaxInt32 || format.Delay < 0 || format.Delay > math.MaxInt32:
		return nil, fmt.Errorf("audiocodec: audio stream format is out of range")
	case len(format.Config) > maxConfig:
		return nil, fmt.Errorf("audiocodec: an audio configuration of %d bytes is larger than %d", len(format.Config), maxConfig)
	}
	return openFirst(ctx, backends().chain(), format.Codec, Decode, func(b codec.AudioBackend) (Decoder, error) {
		return b.NewAudioDecoder(ctx, cfg)
	})
}

// NewEncoder opens an encoder for c that takes interleaved samples at the
// given rate and channel count (S16 unless WithSampleFormat says
// otherwise) on the first backend that supports it: the platform's codecs
// first, then those written in Go. Encoder.Backend tells which one that is. The error matches
// ErrUnsupported (and is an *UnsupportedError) when no backend can serve
// the request, including a sample rate or a bitrate the codec does not
// offer.
//
// Without options the encoder uses the backend's default bitrate. PTS and
// Packet.Duration count in samples (the time scale is the sample rate)
// unless WithTimeScale sets another unit. The first packets of a stream
// have a PTS before that of the first frame: an encoder starts
// Format.Delay samples early (see Encoder.Format).
func NewEncoder(ctx context.Context, c Codec, sampleRate, channels int, opts ...EncoderOption) (Encoder, error) {
	cfg := codec.AudioEncoderConfig{
		Codec:        c,
		SampleRate:   sampleRate,
		Channels:     channels,
		SampleFormat: S16,
		RateControl:  VBR,
	}
	for _, o := range opts {
		o.applyEncoder(&cfg)
	}
	if cfg.TimeScale == 0 {
		cfg.TimeScale = int32(min(sampleRate, math.MaxInt32))
	}
	switch {
	case !codec.IsAudio(c):
		return nil, &UnsupportedError{Codec: c, Direction: Encode, Reason: "not an audio codec of this package (AAC, Opus, MP3, FLAC, Vorbis, PCM)"}
	case sampleRate <= 0 || channels <= 0:
		return nil, fmt.Errorf("audiocodec: sample rate and channel count must be positive, got %d Hz and %d channels", sampleRate, channels)
	case sampleRate > math.MaxInt32 || channels > math.MaxInt32:
		return nil, fmt.Errorf("audiocodec: audio stream format is out of range")
	case cfg.TimeScale < 0:
		return nil, fmt.Errorf("audiocodec: time scale must be positive, got %d", cfg.TimeScale)
	case cfg.Bitrate < 0 || cfg.Bitrate > math.MaxInt32:
		return nil, fmt.Errorf("audiocodec: bitrate is out of range, got %d", cfg.Bitrate)
	case cfg.RateControl != VBR && cfg.RateControl != CBR:
		return nil, fmt.Errorf("audiocodec: unknown rate control %s", cfg.RateControl)
	case cfg.Opus.Requested() && c != Opus:
		return nil, &UnsupportedError{Codec: c, Direction: Encode, Reason: "the encoder controls are those of Opus"}
	case cfg.Opus.Application > ApplicationRestrictedLowDelay:
		return nil, fmt.Errorf("audiocodec: unknown Opus application %s", cfg.Opus.Application)
	case cfg.Opus.Signal > SignalMusic:
		return nil, fmt.Errorf("audiocodec: unknown Opus signal %s", cfg.Opus.Signal)
	case cfg.Opus.PacketLoss < 0 || cfg.Opus.PacketLoss > 100:
		return nil, fmt.Errorf("audiocodec: packet loss must be within [0, 100] percent, got %d", cfg.Opus.PacketLoss)
	case cfg.Opus.Complexity < 0 || cfg.Opus.Complexity > 10:
		return nil, fmt.Errorf("audiocodec: complexity must be within [0, 10], got %d", cfg.Opus.Complexity)
	}
	return openFirst(ctx, backends().chain(), c, Encode, func(b codec.AudioBackend) (Encoder, error) {
		return b.NewAudioEncoder(ctx, cfg)
	})
}

// DecoderOption configures NewDecoder.
type DecoderOption interface {
	applyDecoder(*codec.AudioDecoderConfig)
}

// EncoderOption configures NewEncoder.
type EncoderOption interface {
	applyEncoder(*codec.AudioEncoderConfig)
}

// Option is accepted by both NewDecoder and NewEncoder.
type Option interface {
	DecoderOption
	EncoderOption
}

type option struct {
	dec func(*codec.AudioDecoderConfig)
	enc func(*codec.AudioEncoderConfig)
}

func (o option) applyDecoder(c *codec.AudioDecoderConfig) { o.dec(c) }
func (o option) applyEncoder(c *codec.AudioEncoderConfig) { o.enc(c) }

type decoderOption func(*codec.AudioDecoderConfig)

func (f decoderOption) applyDecoder(c *codec.AudioDecoderConfig) { f(c) }

type encoderOption func(*codec.AudioEncoderConfig)

func (f encoderOption) applyEncoder(c *codec.AudioEncoderConfig) { f(c) }

// WithSampleFormat sets the format of the samples a decoder returns and an
// encoder is given: S16 (the default) or F32.
func WithSampleFormat(f SampleFormat) Option {
	return option{
		dec: func(c *codec.AudioDecoderConfig) { c.SampleFormat = f },
		enc: func(c *codec.AudioEncoderConfig) { c.SampleFormat = f },
	}
}

// WithLossRecovery opens a decoder whose SendLost rebuilds the samples of a
// lost packet, from the in-band FEC data of the next packet (see
// WithInbandFEC) or by concealment. Backends that cannot do it decline.
func WithLossRecovery() DecoderOption {
	return decoderOption(func(c *codec.AudioDecoderConfig) { c.LossRecovery = true })
}

// WithTimeScale sets the number of PTS units per second of an encoder's
// frames and packets. The default is the sample rate, so that timestamps
// count samples. (A decoder hands the PTS of each packet on unchanged,
// whatever its unit.)
func WithTimeScale(unitsPerSecond int32) EncoderOption {
	return encoderOption(func(c *codec.AudioEncoderConfig) { c.TimeScale = unitsPerSecond })
}

// WithBitrate sets the target bitrate in bits per second. The rate
// control mode is VBR unless WithRateControl(CBR) is also given.
func WithBitrate(bitsPerSecond int) EncoderOption {
	return encoderOption(func(c *codec.AudioEncoderConfig) { c.Bitrate = bitsPerSecond })
}

// WithRateControl selects VBR (default) or CBR for the bitrate given with
// WithBitrate. Backends that cannot do CBR report ErrUnsupported.
func WithRateControl(rc RateControl) EncoderOption {
	return encoderOption(func(c *codec.AudioEncoderConfig) { c.RateControl = rc })
}

// The options below control an Opus encoder. Each is a requirement: a
// backend that cannot honour it declines and the next one is tried, and
// with another codec NewEncoder reports ErrUnsupported.

// WithApplication tunes the encoder for speech (ApplicationVoIP), for
// faithful audio (ApplicationAudio) or for the lowest delay
// (ApplicationRestrictedLowDelay). The application changes Format.Delay.
func WithApplication(a Application) EncoderOption {
	return encoderOption(func(c *codec.AudioEncoderConfig) { c.Opus.Application = a })
}

// WithSignal tells the encoder what the input is.
func WithSignal(s Signal) EncoderOption {
	return encoderOption(func(c *codec.AudioEncoderConfig) { c.Opus.Signal = s })
}

// WithInbandFEC codes a low-rate copy of each frame into the next packet,
// from which a decoder opened with WithLossRecovery rebuilds a lost
// packet. Opus adds the copy to speech coded in SILK; see WithPacketLoss.
func WithInbandFEC() EncoderOption {
	return encoderOption(func(c *codec.AudioEncoderConfig) { c.Opus.InbandFEC = true })
}

// WithDTX makes the encoder send packets of one or two bytes during
// silence. Each still has its PTS and Duration.
func WithDTX() EncoderOption {
	return encoderOption(func(c *codec.AudioEncoderConfig) { c.Opus.DTX = true })
}

// WithPacketLoss tells the encoder to expect the given percentage of
// packets to be lost, which sets the strength of the in-band FEC.
func WithPacketLoss(percent int) EncoderOption {
	return encoderOption(func(c *codec.AudioEncoderConfig) { c.Opus.PacketLoss = percent })
}

// WithComplexity sets the encoder's effort from 0 (fastest) to 10 (best).
func WithComplexity(complexity int) EncoderOption {
	return encoderOption(func(c *codec.AudioEncoderConfig) {
		c.Opus.Complexity, c.Opus.ComplexitySet = complexity, true
	})
}
