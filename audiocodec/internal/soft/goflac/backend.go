// Package goflac decodes FLAC in Go with github.com/mewkiz/flac. It runs
// everywhere the module builds and comes after the platform's FLAC
// decoders in the selection.
package goflac

import (
	"bytes"
	"context"
	"fmt"

	"github.com/mewkiz/flac/frame"

	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/audioutil"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
)

// Name is the backend identifier reported in Capability.Backend.
const Name = "goflac"

// Backend is the goflac backend.
type Backend struct{}

// Name implements codec.AudioBackend.
func (Backend) Name() string { return Name }

// ProbeAudio implements codec.AudioBackend.
func (Backend) ProbeAudio(ctx context.Context) ([]codec.Capability, error) {
	return []codec.Capability{{Backend: Name, Codec: codec.FLAC, Direction: codec.Decode}}, ctx.Err()
}

// NewAudioDecoder implements codec.AudioBackend.
func (Backend) NewAudioDecoder(ctx context.Context, cfg codec.AudioDecoderConfig) (codec.AudioDecoder, error) {
	f := cfg.Format
	unsupported := func(reason string) error {
		return &codec.UnsupportedError{Backend: Name, Codec: f.Codec, Direction: codec.Decode, Reason: reason}
	}
	switch {
	case f.Codec != codec.FLAC:
		return nil, unsupported("only flac is implemented")
	case cfg.SampleFormat.BytesPerSample() == 0:
		return nil, unsupported("sample format " + cfg.SampleFormat.String() + " is not supported; use S16 or F32")
	case cfg.LossRecovery:
		return nil, unsupported("no loss recovery")
	}
	d := &decoder{rate: f.SampleRate, channels: f.Channels}
	if len(f.Config) > 0 {
		si, err := audioutil.ParseFLACConfig(f.Config)
		if err != nil {
			return nil, err
		}
		d.rate, d.channels, d.bits = si.SampleRate, si.Channels, si.BitsPerSample
	}
	if d.rate <= 0 {
		return nil, fmt.Errorf("audiocodec: FLAC needs the sample rate: %w", codec.ErrInvalidData)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return audioutil.NewFrameDecoder(d, cfg.SampleFormat, codec.BackendInfo{Name: Name}), nil
}

// NewAudioEncoder implements codec.AudioBackend.
func (Backend) NewAudioEncoder(ctx context.Context, cfg codec.AudioEncoderConfig) (codec.AudioEncoder, error) {
	return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Encode, Reason: "decode only"}
}

type decoder struct {
	rate     int
	channels int // 0 until a frame or the configuration says
	bits     int // from STREAMINFO, for frames that leave it out
}

// Decode implements audioutil.PacketDecoder: samples of up to 16 bits
// become S16, wider ones F32.
func (d *decoder) Decode(data []byte) (*codec.AudioFrame, error) {
	fr, err := frame.New(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%v: %w", err, codec.ErrInvalidData)
	}
	if fr.BitsPerSample == 0 {
		fr.BitsPerSample = uint8(d.bits)
	}
	channels := fr.Channels.Count()
	switch {
	case fr.BitsPerSample == 0:
		return nil, fmt.Errorf("the frame leaves the sample size to a STREAMINFO that Format.Config lacks: %w", codec.ErrInvalidData)
	case d.channels != 0 && channels != d.channels:
		return nil, fmt.Errorf("a frame of %d channels in a stream of %d: %w", channels, d.channels, codec.ErrInvalidData)
	}
	if err := fr.Parse(); err != nil {
		return nil, fmt.Errorf("%v: %w", err, codec.ErrInvalidData)
	}
	d.channels = channels
	n := int(fr.BlockSize)
	bits := int(fr.BitsPerSample)
	out := &codec.AudioFrame{SampleRate: d.rate, Channels: channels}
	if bits <= 16 {
		pcm := make([]int16, n*channels)
		for c, sub := range fr.Subframes {
			for i, v := range sub.Samples[:n] {
				pcm[i*channels+c] = int16(v << (16 - bits))
			}
		}
		out.Format, out.Data = codec.S16, codec.S16Frame(pcm, 0, 0, 0).Data
		return out, nil
	}
	pcm := make([]float32, n*channels)
	scale := 1 / float64(int64(1)<<(bits-1))
	for c, sub := range fr.Subframes {
		for i, v := range sub.Samples[:n] {
			pcm[i*channels+c] = float32(float64(v) * scale)
		}
	}
	out.Format, out.Data = codec.F32, codec.F32Frame(pcm, 0, 0, 0).Data
	return out, nil
}

// Reset implements audioutil.PacketDecoder: FLAC frames decode on their
// own.
func (d *decoder) Reset() {}
