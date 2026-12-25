package audioutil

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/crychic-dev/mediacodec/internal/fifo"

	"github.com/crychic-dev/mediacodec/audio/internal/core/codec"
)

// PacketDecoder decodes one packet at a time on the caller's goroutine:
// a codec written in Go.
type PacketDecoder interface {
	// Decode returns the samples of one packet in a sample format of its
	// choice. Its PTS is not looked at.
	Decode(data []byte) (*codec.AudioFrame, error)
	// Reset forgets the packets decoded before.
	Reset()
}

// maxPendingFrames bounds the frames a FrameDecoder holds for Receive;
// Send reports ErrAgain beyond it.
const maxPendingFrames = 256

// FrameDecoder is a codec.AudioDecoder around a PacketDecoder: every
// packet is decoded by the time Send returns, and its frame waits for
// Receive in the sample format asked for. A panic of the decoder, which
// hostile input can cause in a codec that does not check every index,
// becomes ErrInvalidData.
type FrameDecoder struct {
	mu      sync.Mutex
	dec     PacketDecoder
	format  codec.SampleFormat
	info    codec.BackendInfo
	out     []*codec.AudioFrame
	flushed bool
	closed  bool
}

// NewFrameDecoder returns a decoder whose frames are in format.
func NewFrameDecoder(dec PacketDecoder, format codec.SampleFormat, info codec.BackendInfo) *FrameDecoder {
	return &FrameDecoder{dec: dec, format: format, info: info}
}

// Backend implements codec.AudioDecoder.
func (d *FrameDecoder) Backend() codec.BackendInfo { return d.info }

// Send implements codec.AudioDecoder.
func (d *FrameDecoder) Send(ctx context.Context, p codec.Packet) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return codec.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := CheckPacket(p.Data); err != nil {
		return err
	}
	if len(d.out) >= maxPendingFrames {
		return codec.ErrAgain
	}
	d.flushed = false
	f, err := d.decode(p.Data)
	if err != nil {
		return err
	}
	f.Data = Convert(f.Data, f.Format, d.format)
	f.Format, f.PTS = d.format, p.PTS
	d.out = append(d.out, f)
	return nil
}

func (d *FrameDecoder) decode(data []byte) (f *codec.AudioFrame, err error) {
	defer func() {
		if r := recover(); r != nil {
			d.dec.Reset()
			f, err = nil, fmt.Errorf("audiocodec: %s: %v: %w", d.info.Name, r, codec.ErrInvalidData)
		}
	}()
	f, err = d.dec.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("audiocodec: %s: %w", d.info.Name, err)
	}
	return f, nil
}

// SendLost implements codec.AudioDecoder: the Go decoders have no loss
// recovery, and their backends decline WithLossRecovery.
func (d *FrameDecoder) SendLost(context.Context, int64, int, []byte) error {
	return &codec.UnsupportedError{Backend: d.info.Name, Direction: codec.Decode, Reason: "no loss recovery"}
}

// Receive implements codec.AudioDecoder.
func (d *FrameDecoder) Receive(ctx context.Context) (*codec.AudioFrame, error) {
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
// time Send returns; the decoder forgets them so that the next packet,
// after a seek, does not lean on the ones before.
func (d *FrameDecoder) Flush(ctx context.Context) error {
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
func (d *FrameDecoder) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	d.out = nil
	return nil
}
