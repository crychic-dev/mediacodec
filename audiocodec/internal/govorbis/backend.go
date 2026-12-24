// Package govorbis decodes Vorbis in Go. The decoder is
// github.com/jfreymuth/vorbis v1.0.2 (MIT), copied into internal/vorbis
// with one fix: a floor without partitions, which the LFE channel of 5.1
// streams has, reads no class (upstream reads one and loses its place in
// the setup header). It runs everywhere the module builds and comes after
// the platform's Vorbis decoders in the selection.
package govorbis

import (
	"context"
	"fmt"

	"github.com/crychic-dev/mediacodec/audiocodec/internal/audioutil"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/codec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/govorbis/internal/vorbis"
)

// Name is the backend identifier reported in Capability.Backend.
const Name = "govorbis"

// wavOrder lists, for each WAV channel position, the Vorbis channel that
// goes there (Vorbis I specification, section 4.3.9), by channel count.
var wavOrder = map[int][]int{
	3: {0, 2, 1},
	5: {0, 2, 1, 3, 4},
	6: {0, 2, 1, 5, 3, 4},
	7: {0, 2, 1, 6, 5, 3, 4},
	8: {0, 2, 1, 7, 5, 6, 3, 4},
}

// Backend is the govorbis backend.
type Backend struct{}

// Name implements codec.AudioBackend.
func (Backend) Name() string { return Name }

// ProbeAudio implements codec.AudioBackend.
func (Backend) ProbeAudio(ctx context.Context) ([]codec.Capability, error) {
	return []codec.Capability{{Backend: Name, Codec: codec.Vorbis, Direction: codec.Decode}}, ctx.Err()
}

// NewAudioDecoder implements codec.AudioBackend.
func (Backend) NewAudioDecoder(ctx context.Context, cfg codec.AudioDecoderConfig) (codec.AudioDecoder, error) {
	f := cfg.Format
	unsupported := func(reason string) error {
		return &codec.UnsupportedError{Backend: Name, Codec: f.Codec, Direction: codec.Decode, Reason: reason}
	}
	switch {
	case f.Codec != codec.Vorbis:
		return nil, unsupported("only vorbis is implemented")
	case cfg.SampleFormat.BytesPerSample() == 0:
		return nil, unsupported("sample format " + cfg.SampleFormat.String() + " is not supported; use S16 or F32")
	case cfg.LossRecovery:
		return nil, unsupported("no loss recovery")
	}
	headers, err := audioutil.SplitXiph(f.Config)
	if err != nil {
		return nil, err
	}
	if len(headers) != 3 {
		return nil, fmt.Errorf("audiocodec: Format.Config holds %d Vorbis headers, not 3: %w", len(headers), codec.ErrInvalidData)
	}
	d := &decoder{}
	if err := d.readHeaders(headers); err != nil {
		return nil, err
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
	dec vorbis.Decoder
	buf []float32
}

// readHeaders parses the headers. The decoder panics on some malformed
// setup headers, which is an error of the stream.
func (d *decoder) readHeaders(headers [][]byte) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("audiocodec: Vorbis headers: %v: %w", r, codec.ErrInvalidData)
		}
	}()
	for _, h := range headers {
		if err := d.dec.ReadHeader(h); err != nil {
			return fmt.Errorf("audiocodec: %v: %w", err, codec.ErrInvalidData)
		}
	}
	if d.dec.Channels() == 0 || d.dec.Channels() > 8 {
		return fmt.Errorf("audiocodec: Vorbis stream of %d channels: %w", d.dec.Channels(), codec.ErrInvalidData)
	}
	d.buf = make([]float32, d.dec.BufferSize())
	return nil
}

// Decode implements audioutil.PacketDecoder. The first packet of a
// stream, and the first after Reset, primes the overlap and decodes to no
// samples.
func (d *decoder) Decode(data []byte) (*codec.AudioFrame, error) {
	out, err := d.dec.DecodeInto(data, d.buf)
	if err != nil {
		return nil, fmt.Errorf("%v: %w", err, codec.ErrInvalidData)
	}
	channels := d.dec.Channels()
	pcm := make([]float32, len(out))
	if order := wavOrder[channels]; order != nil {
		for i := 0; i+channels <= len(out); i += channels {
			for c, from := range order {
				pcm[i+c] = out[i+from]
			}
		}
	} else {
		copy(pcm, out)
	}
	f := &codec.AudioFrame{SampleRate: d.dec.SampleRate(), Channels: channels, Format: codec.F32, Data: codec.F32Frame(pcm, 0, 0, 0).Data}
	return f, nil
}

// Reset implements audioutil.PacketDecoder.
func (d *decoder) Reset() { d.dec.Clear() }
