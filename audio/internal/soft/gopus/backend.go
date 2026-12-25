// Package gopus decodes and encodes Opus in Go with
// github.com/thesyncim/gopus, a port of libopus. It runs everywhere the
// module builds, the browser included, and is the last resort of the
// selection: NewDecoder and NewEncoder reach it after every platform
// backend. It honours every Opus encoder control and loss recovery.
package gopus

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/crychic-dev/mediacodec/internal/fifo"

	"github.com/thesyncim/gopus"

	"github.com/crychic-dev/mediacodec/audio/internal/core/audioutil"
	"github.com/crychic-dev/mediacodec/audio/internal/core/codec"
	"github.com/crychic-dev/mediacodec/container/opus"
)

// Name is the backend identifier reported in Capability.Backend.
const Name = "gopus"

// maxPending bounds the frames held for Receive; Send reports ErrAgain
// beyond it.
const maxPending = 256

// frameSamples is the packet length the encoder makes: 20 ms.
const frameSamples = 960

// maxPacket is the output buffer the libopus documentation recommends.
const maxPacket = 4000

// maxPacketBytes is the largest Opus packet: 48 frames of 1275 bytes and
// their lengths (RFC 6716, section 3.2.5).
const maxPacketBytes = 48 * 1277

var info = codec.BackendInfo{Name: Name}

// Backend is the gopus backend.
type Backend struct{}

// Name implements codec.AudioBackend.
func (Backend) Name() string { return Name }

func unsupported(dir codec.Direction, reason string) error {
	return &codec.UnsupportedError{Backend: Name, Codec: codec.Opus, Direction: dir, Reason: reason}
}

// ProbeAudio implements codec.AudioBackend.
func (Backend) ProbeAudio(ctx context.Context) ([]codec.Capability, error) {
	return []codec.Capability{
		{Backend: Name, Codec: codec.Opus, Direction: codec.Decode},
		{Backend: Name, Codec: codec.Opus, Direction: codec.Encode},
	}, ctx.Err()
}

// NewAudioDecoder implements codec.AudioBackend.
func (Backend) NewAudioDecoder(ctx context.Context, cfg codec.AudioDecoderConfig) (codec.AudioDecoder, error) {
	if cfg.Format.Codec != codec.Opus {
		return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Format.Codec, Direction: codec.Decode, Reason: "only opus is implemented"}
	}
	if cfg.SampleFormat.BytesPerSample() == 0 {
		return nil, unsupported(codec.Decode, "sample format "+cfg.SampleFormat.String()+" is not supported; use S16 or F32")
	}
	channels, err := audioutil.OpusChannels(cfg.Format, Name)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dc := gopus.DefaultDecoderConfig(opus.SampleRate, channels)
	dc.MaxPacketBytes = maxPacketBytes
	dec, err := gopus.NewDecoder(dc)
	if err != nil {
		return nil, &codec.BackendError{Backend: Name, Op: "NewDecoder", Message: err.Error()}
	}
	return &decoder{dec: dec, format: cfg.SampleFormat, channels: channels, lossRecovery: cfg.LossRecovery}, nil
}

type decoder struct {
	mu           sync.Mutex
	dec          *gopus.Decoder
	format       codec.SampleFormat
	channels     int
	lossRecovery bool
	out          []*codec.AudioFrame
	flushed      bool
	closed       bool
}

// Backend implements codec.AudioDecoder.
func (d *decoder) Backend() codec.BackendInfo { return info }

// Send implements codec.AudioDecoder.
func (d *decoder) Send(ctx context.Context, p codec.Packet) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return codec.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := audioutil.CheckPacket(p.Data); err != nil {
		return err
	}
	if len(d.out) >= maxPending {
		return codec.ErrAgain
	}
	return d.decode(p.Data, audioutil.OpusDecodeSamples(p.Data), false, p.PTS)
}

// SendLost implements codec.AudioDecoder with gopus's in-band FEC decoding
// and its packet loss concealment.
func (d *decoder) SendLost(ctx context.Context, pts int64, samples int, next []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return codec.ErrClosed
	}
	if !d.lossRecovery {
		return unsupported(codec.Decode, "the decoder was opened without WithLossRecovery")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := audioutil.CheckLost(samples, opus.MaxPacketSamples, next); err != nil {
		return err
	}
	if len(d.out) >= maxPending {
		return codec.ErrAgain
	}
	return d.decode(next, samples, len(next) > 0, pts)
}

// decode decodes data (nil for concealment) into at most frameSize
// samples, from the FEC data of data when fec is set, and queues the
// frame. Only float output has an FEC path in gopus; S16 frames get it
// converted.
func (d *decoder) decode(data []byte, frameSize int, fec bool, pts int64) error {
	d.flushed = false
	var pcm []byte
	var err error
	switch {
	case d.format == codec.S16 && !fec:
		buf := make([]int16, frameSize*d.channels)
		var n int
		if n, err = d.dec.DecodeInt16(data, buf); err == nil {
			pcm = codec.S16Frame(buf[:n*d.channels], opus.SampleRate, d.channels, pts).Data
		}
	default:
		buf := make([]float32, frameSize*d.channels)
		var n int
		if fec {
			n, err = d.dec.DecodeWithFEC(data, buf, true)
		} else {
			n, err = d.dec.Decode(data, buf)
		}
		if err == nil {
			pcm = audioutil.Convert(codec.F32Frame(buf[:n*d.channels], opus.SampleRate, d.channels, pts).Data, codec.F32, d.format)
		}
	}
	if err != nil {
		return fmt.Errorf("audiocodec: gopus: %v: %w", err, codec.ErrInvalidData)
	}
	d.out = append(d.out, &codec.AudioFrame{SampleRate: opus.SampleRate, Channels: d.channels, Format: d.format, Data: pcm, PTS: pts})
	return nil
}

// Receive implements codec.AudioDecoder.
func (d *decoder) Receive(ctx context.Context) (*codec.AudioFrame, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, codec.ErrClosed
	}
	if len(d.out) > 0 {
		f, _ := fifo.Pop(&d.out)
		return f, nil
	}
	if d.flushed {
		return nil, io.EOF
	}
	return nil, codec.ErrAgain
}

// Flush implements codec.AudioDecoder. Every packet is decoded by the
// time Send returns; the state is reset so that the next packet does not
// lean on the ones before.
func (d *decoder) Flush(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return codec.ErrClosed
	}
	d.dec.Reset()
	d.flushed = true
	return nil
}

// Close implements codec.AudioDecoder.
func (d *decoder) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	d.out = nil
	return nil
}

// NewAudioEncoder implements codec.AudioBackend.
func (Backend) NewAudioEncoder(ctx context.Context, cfg codec.AudioEncoderConfig) (codec.AudioEncoder, error) {
	switch {
	case cfg.Codec != codec.Opus:
		return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Encode, Reason: "only opus is implemented"}
	case cfg.SampleFormat.BytesPerSample() == 0:
		return nil, unsupported(codec.Encode, "sample format "+cfg.SampleFormat.String()+" is not supported; use S16 or F32")
	case cfg.Channels < 1 || cfg.Channels > 2:
		return nil, unsupported(codec.Encode, fmt.Sprintf("%d channels are not supported; mono and stereo are", cfg.Channels))
	case cfg.SampleRate != opus.SampleRate:
		return nil, unsupported(codec.Encode, fmt.Sprintf("the Opus encoder takes %d Hz input, not %d Hz; resample first", opus.SampleRate, cfg.SampleRate))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e := &encoder{cfg: cfg, out: make([]byte, maxPacket)}
	if err := e.create(); err != nil {
		return nil, err
	}
	delay := e.enc.Lookahead()
	format := codec.AudioFormat{
		Codec:        codec.Opus,
		SampleRate:   opus.SampleRate,
		Channels:     cfg.Channels,
		Config:       opus.Head{Channels: cfg.Channels, PreSkip: delay, InputSampleRate: opus.SampleRate}.Marshal(),
		FrameSamples: frameSamples,
		Delay:        delay,
	}
	return audioutil.NewFrameEncoder(cfg, format, e, info), nil
}

// encoder is a gopus encoder, which audioutil.FrameEncoder feeds with
// frames.
type encoder struct {
	cfg codec.AudioEncoderConfig
	enc *gopus.Encoder
	out []byte
}

// applications maps the requested application to gopus's; the default is
// the one the libopus backend uses.
var applications = map[codec.Application]gopus.Application{
	0:                                   gopus.ApplicationAudio,
	codec.ApplicationVoIP:               gopus.ApplicationVoIP,
	codec.ApplicationAudio:              gopus.ApplicationAudio,
	codec.ApplicationRestrictedLowDelay: gopus.ApplicationLowDelay,
}

var signals = map[codec.Signal]gopus.Signal{
	codec.SignalAuto:  gopus.SignalAuto,
	codec.SignalVoice: gopus.SignalVoice,
	codec.SignalMusic: gopus.SignalMusic,
}

// create makes an encoder with the settings of the configuration.
func (e *encoder) create() error {
	o := e.cfg.Opus
	enc, err := gopus.NewEncoder(gopus.EncoderConfig{SampleRate: opus.SampleRate, Channels: e.cfg.Channels, Application: applications[o.Application]})
	if err != nil {
		return &codec.BackendError{Backend: Name, Op: "NewEncoder", Message: err.Error()}
	}
	bitrate := gopus.BitrateAuto
	if e.cfg.Bitrate > 0 {
		bitrate = e.cfg.Bitrate
	}
	if err := enc.SetBitrate(bitrate); err != nil {
		return unsupported(codec.Encode, fmt.Sprintf("gopus does not take %d bit/s: %v", e.cfg.Bitrate, err))
	}
	var errs []error
	if e.cfg.RateControl == codec.CBR {
		errs = append(errs, enc.SetBitrateMode(gopus.BitrateModeCBR))
	}
	if o.Signal != 0 {
		errs = append(errs, enc.SetSignal(signals[o.Signal]))
	}
	enc.SetFEC(o.InbandFEC)
	enc.SetDTX(o.DTX)
	if o.PacketLoss > 0 {
		errs = append(errs, enc.SetPacketLoss(o.PacketLoss))
	}
	if o.ComplexitySet {
		errs = append(errs, enc.SetComplexity(o.Complexity))
	}
	if err := errors.Join(errs...); err != nil {
		return &codec.BackendError{Backend: Name, Op: "encoder control", Message: err.Error()}
	}
	e.enc = enc
	return nil
}

// Encode implements audioutil.Coder.
func (e *encoder) Encode(pcm []byte) ([]byte, error) {
	f := codec.AudioFrame{SampleRate: opus.SampleRate, Channels: e.cfg.Channels, Format: e.cfg.SampleFormat, Data: pcm}
	var n int
	var err error
	if f.Format == codec.F32 {
		n, err = e.enc.Encode(f.Float32s(), e.out)
	} else {
		n, err = e.enc.EncodeInt16(f.Int16s(), e.out)
	}
	if err != nil {
		return nil, &codec.BackendError{Backend: Name, Op: "encode", Message: err.Error()}
	}
	return e.out[:n], nil
}

// Restart implements audioutil.Coder with a new encoder.
func (e *encoder) Restart() error { return e.create() }

// Close implements audioutil.Coder.
func (e *encoder) Close() error { return nil }
