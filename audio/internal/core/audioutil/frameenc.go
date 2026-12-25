package audioutil

import (
	"context"
	"fmt"
	"io"
	"math"
	"sync"

	"github.com/crychic-dev/mediacodec/internal/fifo"

	"github.com/crychic-dev/mediacodec/audio/internal/core/codec"
)

// Coder codes the fixed-length frames of a FrameEncoder.
type Coder interface {
	// Encode codes one frame of interleaved samples into a packet. The
	// packet may share memory with the next call's.
	Encode(pcm []byte) ([]byte, error)
	// Restart starts a new signal, as a new coder would.
	Restart() error
	Close() error
}

// maxPending bounds the packets a FrameEncoder holds for Receive; Send
// reports ErrAgain beyond it.
const maxPending = 256

// FrameEncoder implements codec.AudioEncoder for a codec that codes frames
// of Format.FrameSamples samples and starts Format.Delay samples early,
// such as an Opus encoder: it cuts the signal into frames, stamps the
// packets and brings out what the codec's look-ahead holds at the end.
type FrameEncoder struct {
	mu     sync.Mutex
	cfg    codec.AudioEncoderConfig
	format codec.AudioFormat
	info   codec.BackendInfo
	coder  Coder
	unit   int // one sample of every channel
	times  PacketTimes
	// fifo holds the samples not encoded yet: less than a packet's worth,
	// or the rest of the frame Send accepted last while pending is full
	// (Send refuses more until Receive has made room).
	fifo []byte

	started bool
	pending []codec.Packet
	flushed bool
	closed  bool
}

// NewFrameEncoder returns an encoder for cfg that codes with c the stream
// format describes.
func NewFrameEncoder(cfg codec.AudioEncoderConfig, format codec.AudioFormat, c Coder, info codec.BackendInfo) *FrameEncoder {
	return &FrameEncoder{
		cfg: cfg, format: format, info: info, coder: c,
		unit:  cfg.Channels * cfg.SampleFormat.BytesPerSample(),
		times: PacketTimes{SampleRate: format.SampleRate, TimeScale: cfg.TimeScale, Frame: format.FrameSamples, Delay: format.Delay},
	}
}

// Backend implements codec.AudioEncoder.
func (e *FrameEncoder) Backend() codec.BackendInfo { return e.info }

// Format implements codec.AudioEncoder.
func (e *FrameEncoder) Format() codec.AudioFormat {
	e.mu.Lock()
	defer e.mu.Unlock()
	f := e.format
	f.Config = append([]byte(nil), f.Config...)
	return f
}

// Send implements codec.AudioEncoder.
func (e *FrameEncoder) Send(ctx context.Context, f *codec.AudioFrame) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return codec.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case f == nil:
		return fmt.Errorf("audiocodec: nil audio frame: %w", codec.ErrInvalidData)
	case f.Format != e.cfg.SampleFormat:
		return fmt.Errorf("audiocodec: the frame is %s but the encoder was opened for %s: %w", f.Format, e.cfg.SampleFormat, codec.ErrInvalidData)
	case f.SampleRate != e.cfg.SampleRate || f.Channels != e.cfg.Channels:
		return fmt.Errorf("audiocodec: the frame is %d Hz with %d channels but the encoder was opened for %d Hz with %d: %w", f.SampleRate, f.Channels, e.cfg.SampleRate, e.cfg.Channels, codec.ErrInvalidData)
	case len(f.Data)%e.unit != 0:
		return fmt.Errorf("audiocodec: %d bytes are not a whole number of samples: %w", len(f.Data), codec.ErrInvalidData)
	}
	if len(e.pending) >= maxPending {
		return codec.ErrAgain
	}
	e.flushed = false
	if !e.started {
		e.started = true
		e.times.Start(f.PTS)
	}
	e.times.Sent(len(f.Data) / e.unit)
	e.fifo = append(e.fifo, f.Data...)
	return e.pump(maxPending)
}

// pump encodes whole packets from the fifo until fewer than a packet's
// worth of samples is left or limit packets are queued. A frame longer
// than the queue is encoded in parts, the rest as Receive makes room.
func (e *FrameEncoder) pump(limit int) error {
	size := e.format.FrameSamples * e.unit
	off := 0
	defer func() {
		// The rest moves to the front so the fifo keeps its memory and a
		// steady stream of frames allocates nothing.
		e.fifo = e.fifo[:copy(e.fifo, e.fifo[off:])]
	}()
	for len(e.pending) < limit && len(e.fifo)-off >= size {
		if err := e.encodeFrame(e.fifo[off : off+size]); err != nil {
			return err
		}
		off += size
	}
	return nil
}

// hasInput reports whether a packet's worth of samples waits in the fifo.
func (e *FrameEncoder) hasInput() bool { return len(e.fifo) >= e.format.FrameSamples*e.unit }

// encodeFrame codes one packet's worth of samples and queues the packet,
// unless it codes nothing of the signal.
func (e *FrameEncoder) encodeFrame(pcm []byte) error {
	data, err := e.coder.Encode(pcm)
	if err != nil {
		return err
	}
	if p, keep := e.times.Next(append([]byte(nil), data...)); keep {
		e.pending = append(e.pending, p)
	}
	return nil
}

// Receive implements codec.AudioEncoder.
func (e *FrameEncoder) Receive(ctx context.Context) (codec.Packet, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return codec.Packet{}, codec.ErrClosed
	}
	if len(e.pending) < maxPending && e.hasInput() {
		// Room for the samples Send left unencoded.
		if err := e.pump(maxPending); err != nil {
			return codec.Packet{}, err
		}
	}
	if len(e.pending) > 0 {
		p, _ := fifo.Pop(&e.pending)
		return p, nil
	}
	if e.flushed {
		return codec.Packet{}, io.EOF
	}
	return codec.Packet{}, codec.ErrAgain
}

// Flush implements codec.AudioEncoder: what Send left unencoded is
// encoded at once (so pending may exceed maxPending by what one frame
// codes to), the samples that did not fill a packet go out padded with
// silence, followed by as many packets of silence as it takes to bring
// out what the coder's look-ahead holds.
func (e *FrameEncoder) Flush(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return codec.ErrClosed
	}
	if e.started {
		if err := e.pump(math.MaxInt); err != nil {
			return err
		}
		frame := int64(e.format.FrameSamples)
		// Packets needed for the signal and the delay in front of it.
		need := (e.times.Samples() + int64(e.format.Delay) + frame - 1) / frame
		for coded := e.times.Samples() / frame; coded < need; coded++ {
			pcm := make([]byte, int(frame)*e.unit)
			copy(pcm, e.fifo)
			e.fifo = nil
			if err := e.encodeFrame(pcm); err != nil {
				return err
			}
		}
		// The next signal starts like the first.
		if err := e.coder.Restart(); err != nil {
			return err
		}
	}
	e.fifo = nil
	e.started, e.flushed = false, true
	return nil
}

// Close implements codec.AudioEncoder.
func (e *FrameEncoder) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	e.pending = nil
	e.fifo = nil
	return e.coder.Close()
}
