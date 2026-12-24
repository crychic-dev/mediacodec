// Package pcm decodes uncompressed samples, the PCM codecs of a WAV file,
// by converting them to S16 or F32. It runs everywhere and is the only
// backend for them.
package pcm

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"

	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/audioutil"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
)

// Name is the backend identifier reported in Capability.Backend.
const Name = "pcm"

// maxChannels bounds the channel count of a stream.
const maxChannels = 64

var codecs = []codec.Codec{codec.PCMU8, codec.PCMS16LE, codec.PCMS24LE, codec.PCMS32LE, codec.PCMF32LE}

// Backend is the PCM backend.
type Backend struct{}

// Name implements codec.AudioBackend.
func (Backend) Name() string { return Name }

// ProbeAudio implements codec.AudioBackend.
func (Backend) ProbeAudio(ctx context.Context) ([]codec.Capability, error) {
	caps := make([]codec.Capability, len(codecs))
	for i, c := range codecs {
		caps[i] = codec.Capability{Backend: Name, Codec: c, Direction: codec.Decode}
	}
	return caps, ctx.Err()
}

// NewAudioDecoder implements codec.AudioBackend.
func (Backend) NewAudioDecoder(ctx context.Context, cfg codec.AudioDecoderConfig) (codec.AudioDecoder, error) {
	f := cfg.Format
	unsupported := func(reason string) error {
		return &codec.UnsupportedError{Backend: Name, Codec: f.Codec, Direction: codec.Decode, Reason: reason}
	}
	switch {
	case codec.PCMSampleSize(f.Codec) == 0:
		return nil, unsupported("not a PCM codec")
	case cfg.SampleFormat.BytesPerSample() == 0:
		return nil, unsupported("sample format " + cfg.SampleFormat.String() + " is not supported; use S16 or F32")
	case cfg.LossRecovery:
		return nil, unsupported("no loss recovery")
	case f.SampleRate <= 0 || f.Channels <= 0 || f.Channels > maxChannels:
		return nil, unsupported(fmt.Sprintf("PCM needs the sample rate and 1 to %d channels, got %d Hz and %d channels", maxChannels, f.SampleRate, f.Channels))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d := &decoder{codec: f.Codec, rate: f.SampleRate, channels: f.Channels}
	return audioutil.NewFrameDecoder(d, cfg.SampleFormat, codec.BackendInfo{Name: Name}), nil
}

// NewAudioEncoder implements codec.AudioBackend.
func (Backend) NewAudioEncoder(ctx context.Context, cfg codec.AudioEncoderConfig) (codec.AudioEncoder, error) {
	return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Encode, Reason: "decode only"}
}

type decoder struct {
	codec    codec.Codec
	rate     int
	channels int
}

// Decode implements audioutil.PacketDecoder: 8 and 16-bit samples become
// S16, the wider ones F32.
func (d *decoder) Decode(data []byte) (*codec.AudioFrame, error) {
	size := codec.PCMSampleSize(d.codec)
	if len(data)%(size*d.channels) != 0 {
		return nil, fmt.Errorf("%d bytes are not whole %d-channel samples: %w", len(data), d.channels, codec.ErrInvalidData)
	}
	n := len(data) / size
	f := &codec.AudioFrame{SampleRate: d.rate, Channels: d.channels}
	switch d.codec {
	case codec.PCMU8:
		out := make([]int16, n)
		for i, b := range data {
			out[i] = int16(int(b)-128) << 8
		}
		f.Format, f.Data = codec.S16, codec.S16Frame(out, 0, 0, 0).Data
	case codec.PCMS16LE:
		f.Format, f.Data = codec.S16, append([]byte(nil), data...)
	default:
		out := make([]float32, n)
		for i := range out {
			b := data[i*size:]
			switch d.codec {
			case codec.PCMS24LE:
				out[i] = float32(int32(uint32(b[0])<<8|uint32(b[1])<<16|uint32(b[2])<<24)) / (1 << 31)
			case codec.PCMS32LE:
				out[i] = float32(float64(int32(binary.LittleEndian.Uint32(b))) / (1 << 31))
			default:
				out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b))
			}
		}
		f.Format, f.Data = codec.F32, codec.F32Frame(out, 0, 0, 0).Data
	}
	return f, nil
}

// Reset implements audioutil.PacketDecoder: samples have no state.
func (d *decoder) Reset() {}
