// Package gomp3 decodes MP3 in Go. The decoder is that of
// github.com/hajimehoshi/go-mp3 v0.3.4 (Apache-2.0), a port of PDMP3,
// copied into internal/ and changed: MPEG-2.5, MPEG-2 intensity stereo,
// intensity stereo that takes the right channel's positions and fills the
// right channel, stereo processing in band order before the reordering of
// short blocks, the scale factors of MPEG-2 mixed blocks, the 8 kHz
// region boundaries, a frame whose bit reservoir is missing decoding to
// silence, and float output of the stream's own channels. It runs
// everywhere the module builds and comes after the platform's MP3
// decoders in the selection.
package gomp3

import (
	"context"
	"fmt"
	"io"

	"github.com/crychic-dev/mediacodec/audiocodec/internal/audioutil"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/codec"
	"github.com/crychic-dev/mediacodec/audiocodec/internal/gomp3/internal/frame"
)

// Name is the backend identifier reported in Capability.Backend.
const Name = "gomp3"

// Backend is the gomp3 backend.
type Backend struct{}

// Name implements codec.AudioBackend.
func (Backend) Name() string { return Name }

// ProbeAudio implements codec.AudioBackend.
func (Backend) ProbeAudio(ctx context.Context) ([]codec.Capability, error) {
	return []codec.Capability{{Backend: Name, Codec: codec.MP3, Direction: codec.Decode}}, ctx.Err()
}

// NewAudioDecoder implements codec.AudioBackend.
func (Backend) NewAudioDecoder(ctx context.Context, cfg codec.AudioDecoderConfig) (codec.AudioDecoder, error) {
	f := cfg.Format
	unsupported := func(reason string) error {
		return &codec.UnsupportedError{Backend: Name, Codec: f.Codec, Direction: codec.Decode, Reason: reason}
	}
	switch {
	case f.Codec != codec.MP3:
		return nil, unsupported("only mp3 is implemented")
	case cfg.SampleFormat.BytesPerSample() == 0:
		return nil, unsupported("sample format " + cfg.SampleFormat.String() + " is not supported; use S16 or F32")
	case cfg.LossRecovery:
		return nil, unsupported("no loss recovery")
	case f.Channels > 2:
		return nil, unsupported(fmt.Sprintf("MP3 has 1 or 2 channels, not %d", f.Channels))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return audioutil.NewFrameDecoder(&decoder{channels: f.Channels}, cfg.SampleFormat, codec.BackendInfo{Name: Name}), nil
}

// NewAudioEncoder implements codec.AudioBackend.
func (Backend) NewAudioEncoder(ctx context.Context, cfg codec.AudioEncoderConfig) (codec.AudioEncoder, error) {
	return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Encode, Reason: "decode only"}
}

type decoder struct {
	// prev is the frame before, whose bit reservoir, overlap and
	// synthesis state the next one continues.
	prev *frame.Frame
	// channels is the channel count of the output: the format's, else
	// that of the first frame.
	channels int
}

// Decode implements audioutil.PacketDecoder. The first frames after a
// Reset whose main data begins in the frames before decode to silence.
func (d *decoder) Decode(data []byte) (*codec.AudioFrame, error) {
	fr, _, err := frame.Read(&source{b: data}, 0, d.prev)
	if err != nil {
		d.prev = nil
		return nil, fmt.Errorf("%v: %w", err, codec.ErrInvalidData)
	}
	d.prev = fr
	rate, err := fr.SamplingFrequency()
	if err != nil {
		return nil, fmt.Errorf("%v: %w", err, codec.ErrInvalidData)
	}
	pcm := fr.Decode()
	if d.channels == 0 {
		d.channels = fr.Channels()
	}
	switch {
	case fr.Channels() == 1 && d.channels == 2:
		up := make([]float32, 2*len(pcm))
		for i, v := range pcm {
			up[2*i], up[2*i+1] = v, v
		}
		pcm = up
	case fr.Channels() == 2 && d.channels == 1:
		for i := range len(pcm) / 2 {
			pcm[i] = (pcm[2*i] + pcm[2*i+1]) / 2
		}
		pcm = pcm[:len(pcm)/2]
	}
	return &codec.AudioFrame{SampleRate: rate, Channels: d.channels, Format: codec.F32, Data: codec.F32Frame(pcm, 0, 0, 0).Data}, nil
}

// Reset implements audioutil.PacketDecoder.
func (d *decoder) Reset() { d.prev = nil }

// source hands the decoder the bytes of one packet.
type source struct{ b []byte }

func (s *source) ReadFull(p []byte) (int, error) {
	n := copy(p, s.b)
	s.b = s.b[n:]
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
