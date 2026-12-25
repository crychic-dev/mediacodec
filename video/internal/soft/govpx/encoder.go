package govpx

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"math"

	"github.com/crychic-dev/mediacodec/internal/fifo"

	vpx "github.com/thesyncim/govpx"

	"github.com/crychic-dev/mediacodec/internal/codec"
)

// Speed presets (libvpx cpu-used). Low latency takes the fastest real-time
// settings Crychic's calls use; otherwise a middle preset of the
// good-quality mode.
const (
	vp8RealtimeSpeed = -8
	vp9RealtimeSpeed = 8
	goodSpeed        = 4
)

// defaultBitsPerPixel sets the target when neither a bitrate nor a quality
// is asked for: 0.1 bit per pixel and frame, 920 kbit/s for 640x480 at 30
// frames per second.
const defaultBitsPerPixel = 0.1

// NewEncoder implements codec.Backend.
func (Backend) NewEncoder(ctx context.Context, cfg codec.EncoderConfig) (codec.Encoder, error) {
	c := cfg.Codec
	switch {
	case c != codec.VP8 && c != codec.VP9:
		return nil, unsupported(c, codec.Encode, "only vp8 and vp9 are implemented")
	case cfg.InputFormat != codec.NV12:
		return nil, unsupported(c, codec.Encode, "input format "+cfg.InputFormat.String()+" is not supported; use NV12")
	case cfg.Profile != codec.ProfileDefault:
		return nil, unsupported(c, codec.Encode, "profile "+cfg.Profile.String()+" is not a "+c+" profile")
	case cfg.BT709 && c == codec.VP8:
		return nil, unsupported(c, codec.Encode, "a vp8 stream cannot declare BT.709")
	}
	if err := checkSize(c, codec.Encode, cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fps := 30
	if cfg.FrameRate > 0 {
		fps = max(1, int(math.Round(cfg.FrameRate)))
	}
	kbps := cfg.Bitrate / 1000
	if cfg.Bitrate == 0 {
		kbps = int(defaultBitsPerPixel * float64(cfg.Width*cfg.Height*fps) / 1000)
	}
	kbps = max(kbps, 1)
	mode := vpx.RateControlVBR
	switch {
	case cfg.Quality > 0:
		mode = vpx.RateControlQ
	case cfg.RateControl == codec.CBR:
		mode = vpx.RateControlCBR
	}
	// A quality of 1 is quantizer 0, the finest.
	level := int(math.Round((1 - cfg.Quality) * 63))
	deadline, speed, nthreads := vpx.DeadlineGoodQuality, goodSpeed, threads()
	if cfg.LowLatency {
		deadline, speed, nthreads = vpx.DeadlineRealtime, vp8RealtimeSpeed, realtimeThreads(c, cfg.Width, cfg.Height)
		if c == codec.VP9 {
			speed = vp9RealtimeSpeed
		}
	}
	e := &encoder{cfg: cfg, out: make([]byte, 2*cfg.Width*cfg.Height+64<<10)}
	cw, ch := (cfg.Width+1)/2, (cfg.Height+1)/2
	buf := make([]byte, cfg.Width*cfg.Height+2*cw*ch)
	e.img = image.YCbCr{
		Y: buf[:cfg.Width*cfg.Height], Cb: buf[cfg.Width*cfg.Height : cfg.Width*cfg.Height+cw*ch], Cr: buf[cfg.Width*cfg.Height+cw*ch:],
		YStride: cfg.Width, CStride: cw, SubsampleRatio: image.YCbCrSubsampleRatio420,
		Rect: image.Rect(0, 0, cfg.Width, cfg.Height),
	}
	var err error
	if c == codec.VP8 {
		o := vpx.EncoderOptions{
			Width: cfg.Width, Height: cfg.Height, FPS: fps, Threads: nthreads,
			RateControlMode: mode, TargetBitrateKbps: kbps,
			Deadline: deadline, CpuUsed: speed, KeyFrameInterval: cfg.KeyframeInterval,
		}
		if mode == vpx.RateControlQ {
			o.QuantizerRangeSet, o.MinQuantizer, o.MaxQuantizer, o.CQLevel = true, 0, 63, level
		}
		e.vp8, err = vpx.NewVP8Encoder(o)
	} else {
		o := vpx.VP9EncoderOptions{
			Width: cfg.Width, Height: cfg.Height, FPS: fps, Threads: nthreads, RowMT: nthreads > 1, // govpx takes row-MT only with threads
			RateControlModeSet: true, RateControlMode: mode, TargetBitrateKbps: kbps,
			Deadline: deadline, CpuUsed: int8(speed), MaxKeyframeInterval: cfg.KeyframeInterval,
		}
		if mode == vpx.RateControlQ {
			o.MinQuantizer, o.MaxQuantizer, o.CQLevel = 0, 63, level
		}
		if cfg.BT709 {
			o.ColorSpace = vpx.VP9ColorSpaceBT709
		}
		e.vp9, err = vpx.NewVP9Encoder(o)
	}
	if err != nil {
		return nil, unsupported(c, codec.Encode, "govpx does not take the configuration: "+err.Error())
	}
	return e, nil
}

// encoder encodes with a govpx VP8 or VP9 encoder; one of vp8 and vp9 is
// set. Neither looks ahead, so every frame comes out as Send returns.
type encoder struct {
	cfg codec.EncoderConfig
	vp8 *vpx.VP8Encoder
	vp9 *vpx.VP9Encoder

	img image.YCbCr // the frame being encoded, in I420
	out []byte      // the encoder's output buffer

	// frames counts the frames since the start or the last Flush, for the
	// keyframe interval; sent counts every frame, for VP8's timestamps.
	frames  int
	sent    uint64
	pending []codec.Packet
	flushed bool
	closed  bool
}

// Backend implements codec.Encoder.
func (e *encoder) Backend() codec.BackendInfo { return info }

// SetBitrate implements codec.Encoder. An encoder opened for constant
// quality reports ErrUnsupported, and the public API opens a new one.
func (e *encoder) SetBitrate(bitsPerSecond int) error {
	if e.closed {
		return codec.ErrClosed
	}
	if e.cfg.Quality > 0 {
		return codec.ErrUnsupported
	}
	kbps := max(bitsPerSecond/1000, 1)
	var err error
	if e.vp8 != nil {
		err = e.vp8.SetBitrateKbps(kbps)
	} else {
		err = e.vp9.SetBitrateKbps(kbps)
	}
	if err != nil {
		return &codec.BackendError{Backend: Name, Op: "SetBitrateKbps", Message: err.Error()}
	}
	e.cfg.Bitrate = bitsPerSecond
	return nil
}

// Send implements codec.Encoder.
func (e *encoder) Send(ctx context.Context, f *codec.Frame) error {
	if e.closed {
		return codec.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.check(f); err != nil {
		return err
	}
	if len(e.pending) >= maxPending {
		return codec.ErrAgain
	}
	e.toI420(f)
	var flags vpx.EncodeFlags
	if f.ForceKeyframe || e.frames == 0 || e.cfg.KeyframeInterval > 0 && e.frames%e.cfg.KeyframeInterval == 0 {
		flags |= vpx.EncodeForceKeyFrame
	}
	var data []byte
	var key, dropped bool
	if e.vp8 != nil {
		src := vpx.Image{Width: e.cfg.Width, Height: e.cfg.Height, Y: e.img.Y, U: e.img.Cb, V: e.img.Cr,
			YStride: e.img.YStride, UStride: e.img.CStride, VStride: e.img.CStride}
		res, err := e.vp8.EncodeInto(e.out, src, e.sent, 1, flags)
		if err != nil {
			return e.encodeError(err)
		}
		data, key, dropped = res.Data, res.KeyFrame, res.Dropped
	} else {
		res, err := e.vp9.EncodeIntoWithFlagsResult(&e.img, e.out, flags)
		if err != nil {
			return e.encodeError(err)
		}
		data, key, dropped = res.Data, res.KeyFrame, res.Dropped
	}
	e.frames++
	e.sent++
	e.flushed = false
	if dropped || len(data) == 0 {
		return nil
	}
	e.pending = append(e.pending, codec.Packet{Data: append([]byte(nil), data...), PTS: f.PTS, DTS: f.PTS, Keyframe: key})
	return nil
}

func (e *encoder) encodeError(err error) error {
	if errors.Is(err, vpx.ErrClosed) {
		return codec.ErrClosed
	}
	return &codec.BackendError{Backend: Name, Op: "encode", Message: err.Error()}
}

// check validates a frame against the encoder configuration.
func (e *encoder) check(f *codec.Frame) error {
	switch {
	case f == nil:
		return fmt.Errorf("%w: nil frame", codec.ErrInvalidData)
	case f.Format != codec.NV12:
		return fmt.Errorf("%w: frame format %s, encoder expects nv12", codec.ErrInvalidData, f.Format)
	case f.Width != e.cfg.Width || f.Height != e.cfg.Height:
		return fmt.Errorf("%w: frame size %dx%d, encoder expects %dx%d", codec.ErrInvalidData, f.Width, f.Height, e.cfg.Width, e.cfg.Height)
	}
	return f.Validate()
}

// toI420 copies an NV12 frame into img.
func (e *encoder) toI420(f *codec.Frame) {
	w, h := f.Width, f.Height
	cw, ch := (w+1)/2, (h+1)/2
	for r := 0; r < h; r++ {
		copy(e.img.Y[r*w:(r+1)*w], f.Planes[0][r*f.Strides[0]:])
	}
	for r := 0; r < ch; r++ {
		row := f.Planes[1][r*f.Strides[1]:]
		u, v := e.img.Cb[r*cw:(r+1)*cw], e.img.Cr[r*cw:(r+1)*cw]
		for x := 0; x < cw; x++ {
			u[x], v[x] = row[2*x], row[2*x+1]
		}
	}
}

// Receive implements codec.Encoder.
func (e *encoder) Receive(ctx context.Context) (codec.Packet, error) {
	if e.closed {
		return codec.Packet{}, codec.ErrClosed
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

// Flush implements codec.Encoder. Nothing is held back; the next frame is
// coded as a keyframe.
func (e *encoder) Flush(ctx context.Context) error {
	if e.closed {
		return codec.ErrClosed
	}
	e.frames = 0
	e.flushed = true
	return nil
}

// Close implements codec.Encoder.
func (e *encoder) Close() error {
	if e.closed {
		return nil
	}
	e.closed = true
	e.pending = nil
	if e.vp8 != nil {
		return e.vp8.Close()
	}
	return e.vp9.Close()
}
