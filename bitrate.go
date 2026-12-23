package mediacodec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/crychic-dev/mediacodec/internal/codec"
)

// rateEncoder gives every encoder SetBitrate. Where the backend cannot
// change the target of a running session, it opens a second session on
// the same backend with the new target and switches to it at the next
// frame, which that session codes as a keyframe. Until the switch the
// running session keeps encoding, and a session that fails to open leaves
// it as it is.
type rateEncoder struct {
	inner codec.Encoder
	cfg   codec.EncoderConfig
	// open opens a session with cfg on the backend inner runs on.
	open func(codec.EncoderConfig) (codec.Encoder, error)
	// next is the session opened for a new target, waiting for the switch.
	next codec.Encoder
	// held are the last packets of the replaced session, handed out before
	// those of the new one.
	held []Packet
}

// Unwrap returns the session in use.
func (e *rateEncoder) Unwrap() codec.Encoder { return e.inner }

// Backend implements codec.Encoder.
func (e *rateEncoder) Backend() BackendInfo { return e.inner.Backend() }

// SetBitrate implements codec.Encoder.
func (e *rateEncoder) SetBitrate(bitsPerSecond int) error {
	if bitsPerSecond <= 0 || bitsPerSecond > math.MaxInt32 {
		return fmt.Errorf("mediacodec: bitrate is out of range, got %d", bitsPerSecond)
	}
	cfg := e.cfg
	cfg.Bitrate, cfg.Quality = bitsPerSecond, 0
	if e.next == nil && e.cfg.Quality == 0 {
		err := e.inner.SetBitrate(bitsPerSecond)
		if err == nil {
			e.cfg = cfg
			return nil
		}
		if !errors.Is(err, ErrUnsupported) {
			return err
		}
	}
	next, err := e.open(cfg)
	if err != nil {
		return fmt.Errorf("mediacodec: a session for %d bit/s did not open, the encoder keeps its target: %w", bitsPerSecond, err)
	}
	if e.next != nil {
		e.next.Close()
	}
	e.next, e.cfg = next, cfg
	return nil
}

// swap ends the running session, keeps what it still puts out and makes
// the waiting session the running one.
func (e *rateEncoder) swap(ctx context.Context) error {
	if err := e.inner.Flush(ctx); err != nil {
		return err
	}
	for {
		p, err := e.inner.Receive(ctx)
		if err == io.EOF || errors.Is(err, ErrAgain) {
			break
		}
		if err != nil {
			return err
		}
		e.held = append(e.held, p)
	}
	e.inner.Close()
	e.inner, e.next = e.next, nil
	return nil
}

// Send implements codec.Encoder.
func (e *rateEncoder) Send(ctx context.Context, f *Frame) error {
	if e.next != nil && f != nil {
		if err := e.swap(ctx); err != nil {
			return err
		}
		key := *f
		key.ForceKeyframe = true
		f = &key
	}
	return e.inner.Send(ctx, f)
}

// Receive implements codec.Encoder.
func (e *rateEncoder) Receive(ctx context.Context) (Packet, error) {
	if len(e.held) > 0 {
		p := e.held[0]
		e.held = e.held[1:]
		return p, nil
	}
	return e.inner.Receive(ctx)
}

// Flush implements codec.Encoder.
func (e *rateEncoder) Flush(ctx context.Context) error {
	if e.next != nil {
		if err := e.swap(ctx); err != nil {
			return err
		}
	}
	return e.inner.Flush(ctx)
}

// Close implements codec.Encoder.
func (e *rateEncoder) Close() error {
	if e.next != nil {
		e.next.Close()
		e.next = nil
	}
	e.held = nil
	return e.inner.Close()
}
