package pixconv

import (
	"bytes"
	"context"
	"fmt"
	"sync"

	"github.com/crychic-dev/mediacodec/internal/av1"
	"github.com/crychic-dev/mediacodec/internal/bitstream"
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/h264"
	"github.com/crychic-dev/mediacodec/internal/hevc"
	"github.com/crychic-dev/mediacodec/mediaformat/annexb"
)

// Values of matrix_coeffs (ITU-T H.273).
const (
	matrixBT709       = 1
	matrixUnspecified = 2 // the stream does not name a matrix
	matrixBT470BG     = 5
	matrixSMPTE170M   = 6
	matrixSMPTE240M   = 7
	matrixBT2020NCL   = 9
)

// vp9Matrices maps the color_space of a VP9 stream to matrix_coeffs. sRGB
// (7) stores GBR in the planes, which the conversion does not handle; it
// is taken as unspecified.
var vp9Matrices = [8]uint8{matrixUnspecified, matrixBT470BG, matrixBT709, matrixSMPTE170M, matrixSMPTE240M, matrixBT2020NCL, matrixUnspecified, matrixUnspecified}

// vp9Color reads the colour description of a VP9 key frame from its
// uncompressed header (VP9 bitstream specification, section 6.2). ok is
// false for other frames and for data that does not parse. A superframe
// starts with its first frame, which is the key frame when there is one.
func vp9Color(frame []byte) (matrix uint8, fullRange, ok bool) {
	r := bitstream.New(frame)
	failed := false
	bits := func(n int) uint64 {
		v, err := r.ReadBits(n)
		failed = failed || err != nil
		return v
	}
	if bits(2) != 2 { // frame_marker
		return 0, false, false
	}
	low := bits(1)
	profile := bits(1)<<1 | low
	if profile == 3 {
		bits(1) // reserved_zero
	}
	if bits(1) == 1 || bits(1) != 0 { // show_existing_frame, frame_type (0: key frame)
		return 0, false, false
	}
	bits(2)                   // show_frame, error_resilient_mode
	if bits(24) != 0x498342 { // frame_sync_code
		return 0, false, false
	}
	if profile >= 2 {
		bits(1) // ten_or_twelve_bit
	}
	cs := bits(3)
	fullRange = cs == 7 || bits(1) == 1
	if failed {
		return 0, false, false
	}
	return vp9Matrices[cs], fullRange, true
}

// Decoder turns the NV12 frames of a backend decoder into packed RGB
// frames. It implements codec.Decoder.
//
// The matrix and range of the conversion follow the newest sequence
// parameter set (H.264, HEVC: the video signal fields of the VUI) or
// sequence header (AV1: color_config) or key frame (VP9: color_config) sent
// to the decoder; see ColorFor. VP8 pictures are BT.601 in video range.
// Frames still inside the decoder when a stream switches to parameter sets
// with another colour description are converted with the new one.
type Decoder struct {
	inner  codec.Decoder
	codec  codec.Codec
	format codec.PixelFormat

	sps       []byte // the last SPS NAL unit or sequence header payload seen
	matrix    uint8
	fullRange bool

	// pool holds the pixel buffers of released frames. Frames may be
	// released from any goroutine, also after Close.
	pool   sync.Pool
	closed bool
}

// WrapDecoder returns a decoder that delivers frames in format (RGBA or
// BGRA) on top of d, which must have been opened for NV12 output of codec c.
func WrapDecoder(d codec.Decoder, c codec.Codec, format codec.PixelFormat) *Decoder {
	return &Decoder{inner: d, codec: c, format: format, matrix: matrixUnspecified}
}

// Unwrap returns the decoder underneath.
func (d *Decoder) Unwrap() codec.Decoder { return d.inner }

// OutputsDisplayOrder implements codec.DisplayOrderer for the decoder
// underneath.
func (d *Decoder) OutputsDisplayOrder() bool {
	o, ok := d.inner.(codec.DisplayOrderer)
	return ok && o.OutputsDisplayOrder()
}

// Backend implements codec.Decoder for the decoder underneath.
func (d *Decoder) Backend() codec.BackendInfo { return d.inner.Backend() }

// Send implements codec.Decoder.
func (d *Decoder) Send(ctx context.Context, p codec.Packet) error {
	if d.closed {
		return codec.ErrClosed
	}
	d.readColor(p.Data)
	return d.inner.Send(ctx, p)
}

// readColor picks up the colour description of the sequence parameter sets
// in an access unit. A parameter set that does not parse leaves the
// description as it was; the backend reports the broken stream.
func (d *Decoder) readColor(au []byte) {
	switch d.codec {
	case codec.H264, codec.HEVC:
	case codec.AV1:
		d.readAV1Color(au)
		return
	case codec.VP8:
		d.matrix, d.fullRange = matrixSMPTE170M, false
		return
	case codec.VP9:
		if m, full, ok := vp9Color(au); ok {
			d.matrix, d.fullRange = m, full
		}
		return
	default:
		return
	}
	for _, nal := range annexb.Split(au) {
		if !d.isSPS(nal) || bytes.Equal(nal, d.sps) {
			continue
		}
		switch d.codec {
		case codec.H264:
			s, err := h264.ParseSPS(nal)
			if err != nil {
				continue
			}
			d.matrix, d.fullRange = signal(s.VUIPresent && s.VUI.VideoSignalTypePresent, s.VUI.ColourDescriptionPresent, s.VUI.MatrixCoefficients, s.VUI.VideoFullRange)
		case codec.HEVC:
			s, err := hevc.ParseSPS(nal)
			if err != nil {
				continue
			}
			d.matrix, d.fullRange = signal(s.VUIPresent && s.VUI.VideoSignalTypePresent, s.VUI.ColourDescriptionPresent, s.VUI.MatrixCoeffs, s.VUI.VideoFullRange)
		}
		d.sps = append(d.sps[:0], nal...)
	}
}

// readAV1Color is readColor for a temporal unit of an AV1 stream.
func (d *Decoder) readAV1Color(tu []byte) {
	obus, err := av1.Split(tu)
	if err != nil {
		return
	}
	for _, o := range obus {
		if o.Type != av1.OBUSequenceHeader || bytes.Equal(o.Payload, d.sps) {
			continue
		}
		sh, err := av1.ParseSequenceHeader(o.Payload)
		if err != nil {
			continue
		}
		// Without a colour description the parser reports matrix 2.
		d.matrix, d.fullRange = sh.MatrixCoefficients, sh.FullRange
		d.sps = append(d.sps[:0], o.Payload...)
	}
}

func (d *Decoder) isSPS(nal []byte) bool {
	if d.codec == codec.H264 {
		_, typ, ok := h264.NALHeader(nal)
		return ok && typ == h264.NALSPS
	}
	return hevc.Type(nal) == hevc.NALSPS
}

// signal reduces the video signal fields of a VUI to the matrix and range.
func signal(present, described bool, matrix uint8, fullRange bool) (uint8, bool) {
	if !present {
		return matrixUnspecified, false
	}
	if !described {
		matrix = matrixUnspecified
	}
	return matrix, fullRange
}

// Receive implements codec.Decoder.
func (d *Decoder) Receive(ctx context.Context) (*codec.Frame, error) {
	if d.closed {
		return nil, codec.ErrClosed
	}
	f, err := d.inner.Receive(ctx)
	if err != nil {
		return nil, err
	}
	defer f.Release()
	if err := f.Validate(); err != nil {
		return nil, err
	}
	if f.Format != codec.NV12 || codec.RGBA.FrameSize(f.Width, f.Height) == 0 {
		return nil, fmt.Errorf("%w: invalid NV12 conversion source", codec.ErrInvalidData)
	}
	return d.convert(f), nil
}

// convert returns the picture of an NV12 frame as a packed RGB frame with
// rows of exactly 4*Width bytes.
func (d *Decoder) convert(f *codec.Frame) *codec.Frame {
	stride := 4 * f.Width
	size := stride * f.Height
	var pix []byte
	if b, ok := d.pool.Get().(*[]byte); ok && cap(*b) >= size {
		pix = (*b)[:size]
	} else {
		pix = make([]byte, size)
	}
	NV12ToRGB(pix, stride, f.Planes[0], f.Strides[0], f.Planes[1], f.Strides[1], f.Width, f.Height,
		ColorFor(d.matrix, d.fullRange, f.Width, f.Height), d.format == codec.BGRA)
	out := &codec.Frame{
		Width: f.Width, Height: f.Height, Format: d.format,
		Planes: [][]byte{pix}, Strides: []int{stride}, PTS: f.PTS,
	}
	codec.SetFrameOrder(out, codec.FrameOrder(f))
	codec.SetRelease(out, func() { d.pool.Put(&pix) })
	return out
}

// Flush implements codec.Decoder.
func (d *Decoder) Flush(ctx context.Context) error {
	if d.closed {
		return codec.ErrClosed
	}
	return d.inner.Flush(ctx)
}

// Close implements codec.Decoder.
func (d *Decoder) Close() error {
	d.closed = true
	return d.inner.Close()
}
