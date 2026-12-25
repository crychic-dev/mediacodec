package govpx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/crychic-dev/mediacodec/internal/fifo"

	vpx "github.com/thesyncim/govpx"

	"github.com/crychic-dev/mediacodec/internal/codec"
)

// NewDecoder implements codec.Backend.
func (Backend) NewDecoder(ctx context.Context, cfg codec.DecoderConfig) (codec.Decoder, error) {
	if cfg.Codec != codec.VP8 && cfg.Codec != codec.VP9 {
		return nil, unsupported(cfg.Codec, codec.Decode, "only vp8 and vp9 are implemented")
	}
	if cfg.OutputFormat != codec.NV12 {
		return nil, unsupported(cfg.Codec, codec.Decode, "output format "+cfg.OutputFormat.String()+" is not supported; use NV12")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d := &decoder{codec: cfg.Codec, waitKeyframe: true}
	var err error
	if cfg.Codec == codec.VP8 {
		d.vp8, err = vpx.NewVP8Decoder(vpx.DecoderOptions{Threads: threads(), MaxWidth: maxSize, MaxHeight: maxSize})
	} else {
		d.vp9, err = vpx.NewVP9Decoder(vpx.VP9DecoderOptions{Threads: threads(), MaxWidth: maxSize, MaxHeight: maxSize})
	}
	if err != nil {
		return nil, &codec.BackendError{Backend: Name, Op: "new decoder", Message: err.Error()}
	}
	return d, nil
}

// decoder decodes with a govpx VP8 or VP9 decoder; one of vp8 and vp9 is
// set. It implements codec.Decoder and codec.DisplayOrderer.
type decoder struct {
	codec codec.Codec
	vp8   *vpx.VP8Decoder
	vp9   *vpx.VP9Decoder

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

// OutputsDisplayOrder implements codec.DisplayOrderer: a packet yields its
// shown picture or nothing.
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
		return fmt.Errorf("%w: empty %s packet", codec.ErrInvalidData, d.codec)
	}
	if len(d.pending) >= maxPending {
		return codec.ErrAgain
	}
	d.flushed = false
	if d.waitKeyframe {
		key, err := d.isKeyframe(p.Data)
		if err != nil {
			return fmt.Errorf("%w: %s packet: %v", codec.ErrInvalidData, d.codec, err)
		}
		if !key {
			return nil // decoding starts, and resumes after Flush, at a key frame
		}
		d.waitKeyframe = false
	}
	var img vpx.Image
	var shown bool
	if d.vp8 != nil {
		if err := d.vp8.Decode(p.Data); err != nil {
			return d.decodeError(err)
		}
		img, shown = d.vp8.NextFrame()
	} else {
		if err := d.vp9.Decode(p.Data); err != nil {
			return d.decodeError(err)
		}
		img, shown = d.vp9.NextFrame()
	}
	if !shown {
		return nil
	}
	if img.EffectiveBitDepth() != 8 || img.Subsampling != vpx.Subsampling420 {
		return unsupported(d.codec, codec.Decode, "only 8-bit 4:2:0 pictures are supported")
	}
	d.pending = append(d.pending, d.frame(img, p.PTS))
	return nil
}

func (d *decoder) isKeyframe(data []byte) (bool, error) {
	if d.vp8 != nil {
		info, err := vpx.PeekVP8StreamInfo(data)
		return info.KeyFrame, err
	}
	info, err := vpx.PeekVP9StreamInfo(data)
	return info.KeyFrame, err
}

func (d *decoder) decodeError(err error) error {
	switch {
	case errors.Is(err, vpx.ErrVP9NotImplemented):
		return unsupported(d.codec, codec.Decode, err.Error())
	case errors.Is(err, vpx.ErrFrameRejected):
		return unsupported(d.codec, codec.Decode, fmt.Sprintf("the picture is larger than %dx%d", maxSize, maxSize))
	}
	return fmt.Errorf("%w: %s: %v", codec.ErrInvalidData, d.codec, err)
}

// frame copies a decoded I420 picture into a pooled NV12 frame.
func (d *decoder) frame(img vpx.Image, pts int64) *codec.Frame {
	w, h := img.Width, img.Height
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
		copy(y[r*w:(r+1)*w], img.Y[r*img.YStride:])
	}
	for r := 0; r < ch; r++ {
		row := uv[r*cw*2 : (r+1)*cw*2]
		u, v := img.U[r*img.UStride:], img.V[r*img.VStride:]
		for x := 0; x < cw; x++ {
			row[2*x], row[2*x+1] = u[x], v[x]
		}
	}
	f := &codec.Frame{
		Width: w, Height: h, Format: codec.NV12,
		Planes: [][]byte{y, uv}, Strides: []int{w, cw * 2}, PTS: pts,
	}
	codec.SetRelease(f, func() { d.pool.Put(&buf) })
	return f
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

// Flush implements codec.Decoder. Every packet is decoded by the time Send
// returns; Flush forgets the reference pictures, so the next packet must
// be a key frame.
func (d *decoder) Flush(ctx context.Context) error {
	if d.closed {
		return codec.ErrClosed
	}
	if d.vp8 != nil {
		d.vp8.Reset()
	} else {
		d.vp9.Reset()
	}
	d.flushed, d.waitKeyframe = true, true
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
	if d.vp8 != nil {
		return d.vp8.Close()
	}
	return d.vp9.Close()
}
