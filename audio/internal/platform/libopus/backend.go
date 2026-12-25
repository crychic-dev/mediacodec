//go:build linux && !android

// Package libopus implements Opus decoding and encoding on Linux on top
// of the system's libopus, loaded at run time with purego. Linux has no
// codec API of its own; libopus is the reference implementation of the
// royalty-free codec and part of practically every distribution. Nothing
// is bundled: without the library the backend is absent.
package libopus

import (
	"context"
	"fmt"
	"io"
	"sync"
	"unsafe"

	"github.com/crychic-dev/mediacodec/internal/fifo"

	"github.com/crychic-dev/mediacodec/audio/internal/core/audioutil"
	"github.com/crychic-dev/mediacodec/audio/internal/core/codec"
	"github.com/crychic-dev/mediacodec/container/opus"
)

// Name is the backend identifier reported in Capability.Backend.
const Name = "libopus"

// maxPending bounds the frames and packets held for Receive; Send reports
// ErrAgain beyond it.
const maxPending = 256

// frameSamples is the packet length the encoder makes: 20 ms.
const frameSamples = 960

// maxPacket is the output buffer the libopus documentation recommends.
const maxPacket = 4000

// Backend is the libopus backend.
type Backend struct{}

// Name implements codec.AudioBackend.
func (Backend) Name() string { return Name }

func unsupported(dir codec.Direction, reason string) error {
	return &codec.UnsupportedError{Backend: Name, Codec: codec.Opus, Direction: dir, Reason: reason}
}

func backendErr(op string, code int32) error {
	return &codec.BackendError{Backend: Name, Op: op, Status: int64(code), Message: errorText(code)}
}

// ProbeAudio implements codec.AudioBackend.
func (Backend) ProbeAudio(ctx context.Context) ([]codec.Capability, error) {
	if load() != nil {
		return nil, nil
	}
	return []codec.Capability{
		{Backend: Name, Codec: codec.Opus, Direction: codec.Decode},
		{Backend: Name, Codec: codec.Opus, Direction: codec.Encode},
	}, ctx.Err()
}

// NewAudioDecoder implements codec.AudioBackend.
func (Backend) NewAudioDecoder(ctx context.Context, cfg codec.AudioDecoderConfig) (codec.AudioDecoder, error) {
	f := cfg.Format
	if f.Codec != codec.Opus {
		return nil, &codec.UnsupportedError{Backend: Name, Codec: f.Codec, Direction: codec.Decode, Reason: "only opus is implemented"}
	}
	if cfg.SampleFormat.BytesPerSample() == 0 {
		return nil, unsupported(codec.Decode, "sample format "+cfg.SampleFormat.String()+" is not supported; use S16 or F32")
	}
	channels, err := audioutil.OpusChannels(f, Name)
	if err != nil {
		return nil, err
	}
	if err := load(); err != nil {
		return nil, unsupported(codec.Decode, err.Error())
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d := &decoder{format: cfg.SampleFormat, channels: channels, lossRecovery: cfg.LossRecovery}
	if err := d.create(); err != nil {
		return nil, err
	}
	return d, nil
}

type decoder struct {
	mu           sync.Mutex
	format       codec.SampleFormat
	channels     int
	lossRecovery bool
	st           uintptr
	out          []*codec.AudioFrame
	flushed      bool
	closed       bool
}

func (d *decoder) create() error {
	var code int32
	st := decoderCreate(opus.SampleRate, int32(d.channels), &code)
	if st == 0 || code != 0 {
		return backendErr("opus_decoder_create", code)
	}
	d.st = st
	return nil
}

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

// decode runs opus_decode over data (nil for concealment), with room for
// frameSize samples, and queues the frame.
func (d *decoder) decode(data []byte, frameSize int, fec bool, pts int64) error {
	d.flushed = false
	unit := d.channels * d.format.BytesPerSample()
	buf := make([]byte, frameSize*unit)
	var in *byte
	if len(data) > 0 {
		in = &data[0]
	}
	var useFEC int32
	if fec {
		useFEC = 1
	}
	var n int32
	if d.format == codec.F32 {
		n = decodeFloat(d.st, in, int32(len(data)), (*float32)(unsafe.Pointer(&buf[0])), int32(frameSize), useFEC)
	} else {
		n = decode(d.st, in, int32(len(data)), (*int16)(unsafe.Pointer(&buf[0])), int32(frameSize), useFEC)
	}
	if n < 0 {
		return fmt.Errorf("%w: %w", backendErr("opus_decode", n), codec.ErrInvalidData)
	}
	if int(n) > frameSize {
		return backendErr("opus_decode", 0) // more samples than the buffer holds
	}
	d.out = append(d.out, &codec.AudioFrame{
		SampleRate: opus.SampleRate,
		Channels:   d.channels,
		Format:     d.format,
		Data:       buf[: int(n)*unit : int(n)*unit],
		PTS:        pts,
	})
	return nil
}

// SendLost implements codec.AudioDecoder with libopus's in-band FEC
// decoding and its packet loss concealment.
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
// time Send returns; the state is replaced by a new one so that the next
// packet does not lean on the ones before.
func (d *decoder) Flush(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return codec.ErrClosed
	}
	d.flushed = true
	decoderDestroy(d.st)
	d.st = 0
	return d.create()
}

// Backend implements codec.AudioDecoder.
func (d *decoder) Backend() codec.BackendInfo { return codec.BackendInfo{Name: Name} }

func (d *decoder) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	if d.st != 0 {
		decoderDestroy(d.st)
		d.st = 0
	}
	d.out = nil
	return nil
}

// NewAudioEncoder implements codec.AudioBackend.
func (Backend) NewAudioEncoder(ctx context.Context, cfg codec.AudioEncoderConfig) (codec.AudioEncoder, error) {
	if cfg.Codec != codec.Opus {
		return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Encode, Reason: "only opus is implemented"}
	}
	if cfg.SampleFormat.BytesPerSample() == 0 {
		return nil, unsupported(codec.Encode, "sample format "+cfg.SampleFormat.String()+" is not supported; use S16 or F32")
	}
	if cfg.Channels < 1 || cfg.Channels > 2 {
		return nil, unsupported(codec.Encode, fmt.Sprintf("%d channels are not supported; mono and stereo are", cfg.Channels))
	}
	if cfg.SampleRate != opus.SampleRate {
		// libopus also codes 8, 12, 16 and 24 kHz input; the library keeps
		// to the one rate every backend takes.
		return nil, unsupported(codec.Encode, fmt.Sprintf("the Opus encoder takes %d Hz input, not %d Hz; resample first", opus.SampleRate, cfg.SampleRate))
	}
	if err := load(); err != nil {
		return nil, unsupported(codec.Encode, err.Error())
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e := &encoder{cfg: cfg, out: make([]byte, maxPacket)}
	if err := e.create(); err != nil {
		return nil, err
	}
	return audioutil.NewFrameEncoder(cfg, e.format, e, codec.BackendInfo{Name: Name}), nil
}

// encoder is a libopus encoder state, which audioutil.FrameEncoder feeds
// with frames.
type encoder struct {
	cfg    codec.AudioEncoderConfig
	format codec.AudioFormat
	st     uintptr
	out    []byte
}

// create makes an encoder state with the options of the configuration
// and reads its delay.
func (e *encoder) create() error {
	o := e.cfg.Opus
	app := map[codec.Application]int32{0: applicationAudio, codec.ApplicationVoIP: applicationVoIP,
		codec.ApplicationAudio: applicationAudio, codec.ApplicationRestrictedLowDelay: applicationRestrictedLowDelay}[o.Application]
	var code int32
	st := encoderCreate(opus.SampleRate, int32(e.cfg.Channels), app, &code)
	if st == 0 || code != 0 {
		return backendErr("opus_encoder_create", code)
	}
	e.st = st
	for _, s := range settings(o) {
		// The argument is a C int; the callee reads the low 32 bits.
		if code := encoderCtl(st, s.request, uintptr(uint32(s.value))); code != 0 {
			e.release()
			return backendErr("opus_encoder_ctl("+s.name+")", code)
		}
	}
	if e.cfg.Bitrate > 0 {
		if code := encoderCtl(st, ctlSetBitrate, uintptr(e.cfg.Bitrate)); code != 0 {
			e.release()
			return unsupported(codec.Encode, fmt.Sprintf("libopus does not take %d bit/s: %s", e.cfg.Bitrate, errorText(code)))
		}
	}
	if e.cfg.RateControl == codec.CBR {
		if code := encoderCtl(st, ctlSetVBR, 0); code != 0 {
			e.release()
			return backendErr("opus_encoder_ctl(OPUS_SET_VBR)", code)
		}
	}
	var lookahead int32
	if code := encoderCtl(st, ctlGetLookahead, uintptr(unsafe.Pointer(&lookahead))); code != 0 {
		e.release()
		return backendErr("opus_encoder_ctl(OPUS_GET_LOOKAHEAD)", code)
	}
	e.format = codec.AudioFormat{
		Codec:        codec.Opus,
		SampleRate:   opus.SampleRate,
		Channels:     e.cfg.Channels,
		Config:       opus.Head{Channels: e.cfg.Channels, PreSkip: int(lookahead), InputSampleRate: opus.SampleRate}.Marshal(),
		FrameSamples: frameSamples,
		Delay:        int(lookahead),
	}
	return nil
}

// setting is an opus_encoder_ctl request with an integer argument.
type setting struct {
	name           string
	request, value int32
}

// settings lists the requests the controls in o make.
func settings(o codec.OpusControls) []setting {
	var out []setting
	if o.Signal != 0 {
		v := map[codec.Signal]int32{codec.SignalAuto: signalAuto, codec.SignalVoice: signalVoice, codec.SignalMusic: signalMusic}[o.Signal]
		out = append(out, setting{"OPUS_SET_SIGNAL", ctlSetSignal, v})
	}
	if o.InbandFEC {
		out = append(out, setting{"OPUS_SET_INBAND_FEC", ctlSetInbandFEC, 1})
	}
	if o.DTX {
		out = append(out, setting{"OPUS_SET_DTX", ctlSetDTX, 1})
	}
	if o.PacketLoss > 0 {
		out = append(out, setting{"OPUS_SET_PACKET_LOSS_PERC", ctlSetPacketLossPerc, int32(o.PacketLoss)})
	}
	if o.ComplexitySet {
		out = append(out, setting{"OPUS_SET_COMPLEXITY", ctlSetComplexity, int32(o.Complexity)})
	}
	return out
}

func (e *encoder) release() {
	if e.st != 0 {
		encoderDestroy(e.st)
		e.st = 0
	}
}

// Encode implements audioutil.Coder.
func (e *encoder) Encode(pcm []byte) ([]byte, error) {
	var n int32
	if e.cfg.SampleFormat == codec.F32 {
		n = encodeFloat(e.st, (*float32)(unsafe.Pointer(&pcm[0])), frameSamples, &e.out[0], int32(len(e.out)))
	} else {
		n = encode(e.st, (*int16)(unsafe.Pointer(&pcm[0])), frameSamples, &e.out[0], int32(len(e.out)))
	}
	if n < 0 {
		return nil, backendErr("opus_encode", n)
	}
	return e.out[:n], nil
}

// Restart implements audioutil.Coder with a new state.
func (e *encoder) Restart() error {
	e.release()
	return e.create()
}

// Close implements audioutil.Coder.
func (e *encoder) Close() error {
	e.release()
	return nil
}
