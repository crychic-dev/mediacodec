//go:build (linux || darwin || windows) && (amd64 || arm64)

package dav1d

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/crychic-dev/mediacodec/internal/fifo"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/parse/av1"
	"github.com/crychic-dev/mediacodec/video/internal/soft/dav1d/cdav1d"
)

// NewDecoder implements codec.Backend.
func (Backend) NewDecoder(ctx context.Context, cfg codec.DecoderConfig) (codec.Decoder, error) {
	if cfg.Codec != codec.AV1 {
		return nil, unsupported(cfg.Codec, codec.Decode, "only av1 is implemented")
	}
	if cfg.OutputFormat != codec.NV12 {
		return nil, unsupported(cfg.Codec, codec.Decode, "output format "+cfg.OutputFormat.String()+" is not supported; use NV12")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dec, err := cdav1d.Open(maxSize * maxSize)
	if err != nil {
		return nil, &codec.BackendError{Backend: Name, Op: "open", Message: err.Error()}
	}
	return &decoder{dec: dec, waitKeyframe: true}, nil
}

// decoder decodes AV1 with dav1d. It implements codec.Decoder and
// codec.DisplayOrderer.
type decoder struct {
	dec *cdav1d.Decoder

	// seq is the sequence header in force and seqPayload its payload.
	// dav1d forgets it on a flush, and a key frame that decoding resumes
	// at need not repeat it; dav1dHasSeq says whether dav1d has it.
	seq         *av1.SequenceHeader
	seqPayload  []byte
	dav1dHasSeq bool

	// pool holds the pixel buffers of released frames, which may be
	// released from any goroutine, also after Close.
	pool    sync.Pool
	pending []*codec.Frame

	waitKeyframe bool
	flushed      bool
	closed       bool
}

// Backend implements codec.Decoder.
func (d *decoder) Backend() codec.BackendInfo { return info }

// OutputsDisplayOrder implements codec.DisplayOrderer: dav1d returns the
// shown pictures, one per temporal unit.
func (d *decoder) OutputsDisplayOrder() bool { return true }

// Send implements codec.Decoder.
func (d *decoder) Send(ctx context.Context, p codec.Packet) error {
	if d.closed {
		return codec.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(p.Data) == 0 {
		return fmt.Errorf("%w: empty av1 packet", codec.ErrInvalidData)
	}
	if len(d.pending) >= maxPending {
		return codec.ErrAgain
	}
	tu, err := av1.ParseTemporalUnit(p.Data, d.seq)
	if err != nil {
		return fmt.Errorf("%w: av1 temporal unit: %v", codec.ErrInvalidData, err)
	}
	d.flushed = false
	if tu.Sequence != nil {
		if err := checkSequence(tu.Sequence); err != nil {
			return err
		}
		d.seq = tu.Sequence
		d.seqPayload = append(d.seqPayload[:0], tu.SequenceHeader.Payload...)
	}
	if d.seq == nil {
		return nil // nothing decodes before the first sequence header
	}
	if d.waitKeyframe && tu.HasFrame && !tu.Keyframe {
		return nil // decoding starts, and resumes after Flush, at a shown key frame
	}
	if !d.dav1dHasSeq && tu.Sequence == nil {
		if err := d.decode(av1.AppendOBU(nil, av1.OBUSequenceHeader, d.seqPayload), p.PTS); err != nil {
			return err
		}
	}
	d.dav1dHasSeq = true
	if err := d.decode(p.Data, p.PTS); err != nil {
		return err
	}
	if tu.Keyframe {
		d.waitKeyframe = false
	}
	return nil
}

// decode hands data to dav1d and queues the pictures it shows. After a
// failure the references no longer match the stream, so decoding starts
// again at the next key frame.
func (d *decoder) decode(data []byte, pts int64) error {
	var picErr error
	err := d.dec.Decode(data, pts, func(pic *cdav1d.Picture) {
		if picErr == nil {
			picErr = d.queue(pic)
		}
	})
	if err == nil {
		err = picErr
	}
	if err != nil {
		d.reset()
		return decodeError(err)
	}
	return nil
}

func decodeError(err error) error {
	var e *cdav1d.Error
	if errors.As(err, &e) {
		switch e.Errno {
		case cdav1d.EINVAL:
			return fmt.Errorf("%w: av1: %v", codec.ErrInvalidData, err)
		case cdav1d.ENOPROTOOPT:
			return unsupported(codec.AV1, codec.Decode, err.Error())
		}
		return &codec.BackendError{Backend: Name, Op: e.Op, Status: int64(-e.Errno), Message: err.Error()}
	}
	if errors.Is(err, cdav1d.ErrTrapped) {
		return &codec.BackendError{Backend: Name, Op: "decode", Message: err.Error()}
	}
	return err
}

// reset makes dav1d forget the stream; decoding resumes at a key frame.
func (d *decoder) reset() {
	d.dec.Flush()
	d.waitKeyframe, d.dav1dHasSeq = true, false
}

// queue copies a decoded I420 picture into a pooled NV12 frame.
func (d *decoder) queue(pic *cdav1d.Picture) error {
	if pic.Layout != cdav1d.I420 || pic.BitDepth != 8 {
		return unsupported(codec.AV1, codec.Decode, "only 8-bit 4:2:0 pictures are supported")
	}
	w, h := pic.Width, pic.Height
	cw, ch := (w+1)/2, (h+1)/2
	size := w*h + cw*2*ch
	var buf []byte
	if b, ok := d.pool.Get().(*[]byte); ok && cap(*b) >= size {
		buf = (*b)[:size]
	} else {
		buf = make([]byte, size)
	}
	y, uv := buf[:w*h], buf[w*h:]
	for r := 0; r < h; r++ {
		copy(y[r*w:(r+1)*w], pic.Y[r*pic.YStride:])
	}
	for r := 0; r < ch; r++ {
		row := uv[r*cw*2 : (r+1)*cw*2]
		u, v := pic.U[r*pic.UVStride:], pic.V[r*pic.UVStride:]
		for x := 0; x < cw; x++ {
			row[2*x], row[2*x+1] = u[x], v[x]
		}
	}
	f := &codec.Frame{
		Width: w, Height: h, Format: codec.NV12,
		Planes: [][]byte{y, uv}, Strides: []int{w, cw * 2}, PTS: pic.PTS,
	}
	codec.SetRelease(f, func() { d.pool.Put(&buf) })
	d.pending = append(d.pending, f)
	return nil
}

// Receive implements codec.Decoder.
func (d *decoder) Receive(ctx context.Context) (*codec.Frame, error) {
	if d.closed {
		return nil, codec.ErrClosed
	}
	if len(d.pending) > 0 {
		f, _ := fifo.Pop(&d.pending)
		return f, nil
	}
	if d.flushed {
		return nil, io.EOF
	}
	return nil, codec.ErrAgain
}

// Flush implements codec.Decoder. dav1d has shown every picture by the
// time Send returns; Flush forgets the references, so the next packet
// must be a key frame.
func (d *decoder) Flush(ctx context.Context) error {
	if d.closed {
		return codec.ErrClosed
	}
	d.reset()
	d.flushed = true
	return nil
}

// Close implements codec.Decoder.
func (d *decoder) Close() error {
	if d.closed {
		return nil
	}
	d.closed = true
	for _, f := range d.pending {
		f.Release()
	}
	d.pending = nil
	d.dec.Close()
	return nil
}
