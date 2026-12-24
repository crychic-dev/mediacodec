// Package mediacodec drives the operating system's hardware video decode and
// encode engines from Go without cgo.
//
// Native libraries are loaded at run time (dlopen on macOS, iOS, Linux and
// Android, LoadLibrary on Windows), so CGO_ENABLED=0 builds and
// cross-compilation work on the desktop platforms. On iOS and Android
// purego needs the cgo runtime, so mobile builds (as made by ebitenmobile)
// set CGO_ENABLED=1 with the platform's clang; the library itself still
// contains no cgo code. A platform without a usable engine reports an empty
// Probe result and ErrUnsupported from NewDecoder and NewEncoder; it never
// fails at link time.
//
// In a browser (GOOS=js GOARCH=wasm, the target Ebitengine builds for the
// web) the engine is the WebCodecs API, with the platform's codecs behind
// it. Its results arrive on the page's event loop, which a WebAssembly
// program shares: Send blocks while the browser's codec is saturated and
// Flush until everything is delivered, and that is when the frames and
// packets Receive returns come in. A loop that only polls Receive, without
// ever blocking, starves the browser; the loops below do not.
//
// # Status
//
// H.264 and HEVC decoding and encoding are implemented on macOS (Apple
// Silicon) and iOS through VideoToolbox, on Android through the NDK
// MediaCodec API (the vendor's hardware codecs), on Linux and Windows (amd64) with the NVIDIA
// driver through NVDEC and NVENC, on Linux with an Intel GPU through Intel
// VPL (a VPL or Media SDK runtime), on Linux through VA-API (AMD Mesa and
// Intel drivers), and on Windows (amd64 and arm64) through Media Foundation
// (decoding with the Microsoft decoder transforms accelerated by Direct3D 11,
// encoding with the vendor's hardware encoder transforms), and in browsers
// through WebCodecs (the codecs the browser reports as hardware ones; RGBA
// and BGRA output converted by the browser, and the Native format for
// frames that stay on the GPU). Where the NVIDIA
// driver is installed its backend is tried first. Raw frames are NV12, RGBA
// or BGRA in CPU memory, or stay in GPU memory with WithNativeOutput. VideoToolbox converts to and from the RGB formats
// itself and NVENC takes them as input; everywhere else the library converts
// in Go, so both formats work for decoding and encoding on every backend.
// Decoded frames are returned in display order (see NewDecoder and
// WithDecodeOrder; the Media Foundation and Intel VPL decoders and the
// browsers' reorder natively, so WithDecodeOrder has no effect there).
// On Linux, macOS, Windows, Android and iOS (amd64/arm64), the Go assembly backends
// openh264 and libde265 decode progressive H.264 I/P and single-slice HEVC
// Main pictures respectively (8-bit 4:2:0, display order).
// AV1 decoding is available where the GPU has an AV1 decoder: on macOS with
// an Apple M3 or newer and on iOS from the A17 Pro on (8-bit and 10-bit
// Main profile), and on Linux and
// Windows through every backend (8-bit Main profile; NVIDIA RTX 30 series,
// Intel Tiger Lake, AMD RX 6000 series and newer; Media Foundation needs the
// "AV1 Video Extension" package), on Android where the SoC has an AV1
// decoder, and in a browser that reports a hardware AV1 decoder. Without
// one, dav1d, compiled to Go assembly, decodes 8-bit 4:2:0 AV1 on amd64 and
// arm64 outside the browser, after the platform backends. A Packet
// is then one temporal unit (an IVF
// frame or ISOBMFF sample; see package mediaformat/ivf), each yielding one frame in
// presentation order. AV1 encoding is available through VA-API on Linux
// (8-bit Main profile, GPUs with an AV1 encoder such as the AMD RX 7000 series
// and Radeon 700M/800M); the other backends do not encode AV1 yet.
//
// VP8 and VP9 decode and encode on every target through govpx, a codec
// written in Go (github.com/thesyncim/govpx), after the platform backends.
// A VP8 Packet is one frame, a VP9 Packet one frame or superframe.
//
// Related packages: github.com/crychic-dev/mediacodec/mediaformat splits and assembles
// the files (MP4, WebM, Ogg, ADTS, IVF) whose packets the decoders take
// and the encoders produce (Packet and Codec here are its types), and
// github.com/crychic-dev/mediacodec/audiocodec decodes and encodes AAC
// and Opus with the codecs of the platform.
//
// On Linux the VA-API backend opens the first usable DRM render node and the
// Intel VPL backend the first Intel one; set MEDIACODEC_VAAPI_DEVICE or
// MEDIACODEC_VPL_DEVICE to a /dev/dri/renderD* path to choose a GPU.
// The NVIDIA backend uses CUDA device 0; set MEDIACODEC_NVIDIA_DEVICE to
// another device ordinal on machines with several NVIDIA GPUs.
//
// NewDecoder and NewEncoder try the platform backends for a hardware
// engine first (on Linux: nvidia, vpl, vaapi; on Windows: nvidia,
// mediafoundation; one backend each on macOS, iOS, Android and in the
// browser), then the same backends with the operating system's software
// codecs allowed, then the codecs written in Go. A backend that fails to
// open passes the request on; Backend reports which one took it, and
// WithHardwareOnly stops after the hardware engines. Set
// MEDIACODEC_BACKENDS to a comma-separated list of backend names, for
// example "vaapi" or "vaapi,vpl", to restrict and reorder them.
//
// # Decoding
//
//	dec, err := mediacodec.NewDecoder(ctx, mediacodec.H264)
//	...
//	r := annexb.NewReader(file, mediacodec.H264)
//	for {
//		au, err := r.Next()
//		if err == io.EOF { break }
//		if err := dec.Send(ctx, mediacodec.Packet{Data: au}); err != nil { ... }
//		for {
//			f, err := dec.Receive(ctx)
//			if errors.Is(err, mediacodec.ErrAgain) { break }
//			... use f ...
//			f.Release()
//		}
//	}
//	dec.Flush(ctx)
//	// Receive until io.EOF, then Close.
//
// # Encoding
//
//	enc, err := mediacodec.NewEncoder(ctx, mediacodec.H264, 1920, 1080,
//		mediacodec.WithFrameRate(30), mediacodec.WithBitrate(4_000_000))
//	...
//	for i, f := range frames { // *mediacodec.Frame in NV12
//		f.PTS = int64(i) * int64(mediacodec.DefaultTimeScale) / 30
//		if err := enc.Send(ctx, f); err != nil { ... }
//		for {
//			p, err := enc.Receive(ctx)
//			if errors.Is(err, mediacodec.ErrAgain) { break }
//			out.Write(p.Data) // Annex-B access unit
//		}
//	}
//	enc.Flush(ctx)
//	// Receive until io.EOF, then Close.
package video

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"strings"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/util/pixconv"
	"github.com/crychic-dev/mediacodec/video/internal/util/reorder"
)

// Re-exported core types. See the documentation on each in package codec.
type (
	Codec            = codec.Codec
	Direction        = codec.Direction
	PixelFormat      = codec.PixelFormat
	RateControl      = codec.RateControl
	Profile          = codec.Profile
	Capability       = codec.Capability
	Packet           = codec.Packet
	Frame            = codec.Frame
	Decoder          = codec.Decoder
	Encoder          = codec.Encoder
	DecoderOption    = codec.DecoderOption
	EncoderOption    = codec.EncoderOption
	Option           = codec.Option
	UnsupportedError = codec.UnsupportedError
	BackendError     = codec.BackendError
	BackendInfo      = codec.BackendInfo

	NativeKind          = codec.NativeKind
	SurfaceFormat       = codec.SurfaceFormat
	DMABufFrame         = codec.DMABufFrame
	DMABufPlane         = codec.DMABufPlane
	IOSurfaceFrame      = codec.IOSurfaceFrame
	D3D11Frame          = codec.D3D11Frame
	HardwareBufferFrame = codec.HardwareBufferFrame
	CUDAFrame           = codec.CUDAFrame
	CUDAPlane           = codec.CUDAPlane
)

const (
	H264 = codec.H264
	HEVC = codec.HEVC
	AV1  = codec.AV1
	VP8  = codec.VP8
	VP9  = codec.VP9

	Decode = codec.Decode
	Encode = codec.Encode

	NV12   = codec.NV12
	RGBA   = codec.RGBA
	BGRA   = codec.BGRA
	Native = codec.Native

	NativeVideoFrame     = codec.NativeVideoFrame
	NativeDMABuf         = codec.NativeDMABuf
	NativeIOSurface      = codec.NativeIOSurface
	NativeD3D11          = codec.NativeD3D11
	NativeHardwareBuffer = codec.NativeHardwareBuffer
	NativeCUDA           = codec.NativeCUDA

	SurfaceNV12 = codec.SurfaceNV12
	SurfaceP010 = codec.SurfaceP010

	DRMFormatR8         = codec.DRMFormatR8
	DRMFormatGR88       = codec.DRMFormatGR88
	DRMFormatR16        = codec.DRMFormatR16
	DRMFormatGR1616     = codec.DRMFormatGR1616
	DRMFormatModLinear  = codec.DRMFormatModLinear
	DRMFormatModInvalid = codec.DRMFormatModInvalid

	VBR = codec.VBR
	CBR = codec.CBR

	ProfileDefault  = codec.ProfileDefault
	ProfileBaseline = codec.ProfileBaseline
	ProfileMain     = codec.ProfileMain
	ProfileHigh     = codec.ProfileHigh
)

var (
	ErrUnsupported = codec.ErrUnsupported
	ErrAgain       = codec.ErrAgain
	ErrClosed      = codec.ErrClosed
	ErrInvalidData = codec.ErrInvalidData
)

// RGBAFrame wraps img as an encoder input frame without copying: the frame
// shares the image's pixels, which must stay untouched until Encoder.Send
// has returned. Open the encoder with WithInputFormat(RGBA). The opposite
// direction is Frame.RGBAImage.
func RGBAFrame(img *image.RGBA, pts int64) *Frame { return codec.RGBAFrame(img, pts) }

// DefaultTimeScale is the PTS unit used when WithTimeScale is not given.
const DefaultTimeScale int32 = 90000

// backendsEnv names the environment variable that restricts the backends
// Probe, NewDecoder and NewEncoder consider and sets their order within
// each pass of the selection: a comma-separated list of backend names as
// reported in Capability.Backend (for example "vaapi" to bypass Intel VPL
// on an Intel GPU, or "govpx" for the pure-Go codec alone). Unset or empty
// means every backend in its built-in order.
const backendsEnv = "MEDIACODEC_BACKENDS"

// candidates are the backends a request may go to: the platform's codec
// APIs and the codecs written in Go.
type candidates struct {
	platform []codec.Backend
	pureGo   []codec.Backend
}

// backends returns the backends to consult, honouring backendsEnv.
func backends() candidates {
	list := os.Getenv(backendsEnv)
	return candidates{
		platform: selectBackends(codec.Backends(), list),
		pureGo:   selectBackends(codec.GoBackends(), list),
	}
}

// attempt is one step of the selection: a backend and whether it may use
// the operating system's software codec.
type attempt struct {
	backend       codec.Backend
	allowSoftware bool
}

// chain lists the attempts for a request: the platform backends restricted
// to hardware engines, then the platform backends with the operating
// system's software codecs allowed, then the Go backends. hardwareOnly
// stops after the first pass.
func (c candidates) chain(hardwareOnly bool) []attempt {
	var out []attempt
	for _, b := range c.platform {
		out = append(out, attempt{b, false})
	}
	if hardwareOnly {
		return out
	}
	for _, b := range c.platform {
		out = append(out, attempt{b, true})
	}
	for _, b := range c.pureGo {
		out = append(out, attempt{b, true})
	}
	return out
}

// selectBackends picks the backends named in list, in the order given
// there. Names that match no backend are ignored.
func selectBackends[B interface{ Name() string }](all []B, list string) []B {
	if strings.TrimSpace(list) == "" {
		return all
	}
	out := []B{}
	seen := map[string]bool{}
	for _, name := range strings.Split(list, ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		if seen[name] {
			continue
		}
		seen[name] = true
		for _, b := range all {
			if b.Name() == name {
				out = append(out, b)
			}
		}
	}
	return out
}

// openFirst runs the attempts until one opens. Every failure moves on to
// the next attempt unless ctx is done. When nothing opens, the error lists
// the failure of every attempt and matches ErrUnsupported.
func openFirst[T any](ctx context.Context, attempts []attempt, c Codec, dir Direction, open func(attempt) (T, error)) (T, error) {
	var zero T
	var causes []error
	for _, a := range attempts {
		v, err := open(a)
		if err == nil {
			return v, nil
		}
		if ctx.Err() != nil {
			return zero, err
		}
		causes = append(causes, err)
	}
	if len(causes) == 0 {
		return zero, &UnsupportedError{Codec: c, Direction: dir, Reason: "no backend is available on this platform"}
	}
	return zero, &UnsupportedError{Codec: c, Direction: dir, Reason: "no backend could open it", Causes: causes}
}

// Probe reports every codec/direction pair the registered backends can
// serve on this machine: the platform's engines first, then the Go codecs
// (Hardware false). It returns an empty (non-nil) slice, not an error,
// when nothing is present.
func Probe(ctx context.Context) ([]Capability, error) {
	out := []Capability{}
	c := backends()
	for _, list := range [][]codec.Backend{c.platform, c.pureGo} {
		for _, b := range list {
			caps, err := b.Probe(ctx)
			if err != nil {
				return out, fmt.Errorf("mediacodec: probe %s: %w", b.Name(), err)
			}
			out = append(out, caps...)
		}
	}
	return out, nil
}

// NewDecoder opens a decoder for c. It tries the platform's hardware
// decoders first, then the operating system's software decoders, then the
// decoders written in Go, and returns the first that opens; Backend tells
// which one that is. WithHardwareOnly stops after the hardware decoders.
// The error matches ErrUnsupported (and is an *UnsupportedError that lists
// the failure of every backend tried) when no backend can serve the
// request.
//
// Frames come back in display order: pictures are reordered by their
// picture order count, derived from the slice headers in Go, and held back
// no longer than the stream's reorder bound (num_reorder_frames in the SPS
// or, for H.264 streams without that VUI field, the DPB size of the level).
// WithDecodeOrder turns the reordering off.
func NewDecoder(ctx context.Context, c Codec, opts ...DecoderOption) (Decoder, error) {
	cfg := codec.DecoderConfig{Codec: c, OutputFormat: NV12, TimeScale: DefaultTimeScale, DisplayOrder: true}
	for _, o := range opts {
		o.ApplyDecoder(&cfg)
	}
	if !codec.IsVideo(c) {
		return nil, &UnsupportedError{Codec: c, Direction: Decode, Reason: "not a video codec (audio is github.com/crychic-dev/mediacodec/audiocodec's)"}
	}
	if cfg.TimeScale <= 0 {
		return nil, fmt.Errorf("mediacodec: time scale must be positive, got %d", cfg.TimeScale)
	}
	if cfg.OutputFormat == Native {
		cfg.OutputFormat = NV12
		cfg.NativeOnly = true
		if len(cfg.NativeKinds) == 0 {
			cfg.NativeKinds = allNativeKinds
		}
	}
	return newDecoder(ctx, backends(), cfg)
}

// newDecoder opens the decoder on the first attempt of the chain that
// supports cfg.
func newDecoder(ctx context.Context, c candidates, cfg codec.DecoderConfig) (Decoder, error) {
	return openFirst(ctx, c.chain(cfg.HardwareOnly), cfg.Codec, Decode, func(a attempt) (Decoder, error) {
		cfg := cfg
		cfg.AllowSoftware = a.allowSoftware
		return openDecoder(ctx, a.backend, cfg)
	})
}

// openDecoder opens the decoder on b. A backend that rejects packed RGB
// output is asked again for NV12 and, when it accepts, gets the conversion
// in Go behind it.
func openDecoder(ctx context.Context, b codec.Backend, cfg codec.DecoderConfig) (Decoder, error) {
	d, err := b.NewDecoder(ctx, cfg)
	convert := false
	if (cfg.OutputFormat == RGBA || cfg.OutputFormat == BGRA) && errors.Is(err, ErrUnsupported) {
		nv12 := cfg
		nv12.OutputFormat = NV12
		d, err = b.NewDecoder(ctx, nv12)
		convert = err == nil
	}
	if err != nil {
		return nil, err
	}
	if cfg.NativeOnly && d.Backend().Native == 0 {
		d.Close()
		return nil, &UnsupportedError{Backend: b.Name(), Codec: cfg.Codec, Direction: Decode, Reason: "the decoder cannot leave its frames in GPU memory of the requested kinds"}
	}
	if cfg.DisplayOrder {
		if o, ok := d.(codec.DisplayOrderer); !ok || !o.OutputsDisplayOrder() {
			d = reorder.Wrap(d, cfg.Codec)
		}
	}
	if convert {
		// Outermost, so that only frames that leave are converted.
		d = pixconv.WrapDecoder(d, cfg.Codec, cfg.OutputFormat)
	}
	return d, nil
}

// NewEncoder opens an encoder for c at the given picture size. It tries
// the platform's hardware encoders first, then the operating system's
// software encoders, then the encoders written in Go, and returns the
// first that opens; Backend tells which one that is. WithHardwareOnly
// stops after the hardware encoders. A backend that cannot honour a
// requested control (profile, rate control mode) declines, and the next
// one is tried. The error matches ErrUnsupported (and is an
// *UnsupportedError that lists the failure of every backend tried) when no
// backend can serve the request.
//
// Without options the encoder uses the backend's default rate control, no
// B-frames and the backend's keyframe placement. Set WithFrameRate so that
// rate control knows the frame rate, and give every frame an increasing PTS.
func NewEncoder(ctx context.Context, c Codec, width, height int, opts ...EncoderOption) (Encoder, error) {
	cfg := codec.EncoderConfig{
		Codec:       c,
		Width:       width,
		Height:      height,
		InputFormat: NV12,
		TimeScale:   DefaultTimeScale,
		RateControl: VBR,
	}
	for _, o := range opts {
		o.ApplyEncoder(&cfg)
	}
	switch {
	case !codec.IsVideo(c):
		return nil, &UnsupportedError{Codec: c, Direction: Encode, Reason: "not a video codec (audio is github.com/crychic-dev/mediacodec/audiocodec's)"}
	case width <= 0 || height <= 0:
		return nil, fmt.Errorf("mediacodec: picture size must be positive, got %dx%d", width, height)
	case width > math.MaxInt32 || height > math.MaxInt32 || cfg.InputFormat.PlaneCount() > 0 && cfg.InputFormat.FrameSize(width, height) == 0:
		return nil, fmt.Errorf("mediacodec: picture size cannot be represented by the backend, got %dx%d", width, height)
	case cfg.TimeScale <= 0:
		return nil, fmt.Errorf("mediacodec: time scale must be positive, got %d", cfg.TimeScale)
	case cfg.FrameRate < 0 || math.IsNaN(cfg.FrameRate) || math.IsInf(cfg.FrameRate, 0) || cfg.FrameRate > math.MaxInt32 || cfg.FrameRate > 0 && float64(cfg.TimeScale)/cfg.FrameRate >= math.MaxInt64:
		return nil, fmt.Errorf("mediacodec: frame rate is out of range, got %g", cfg.FrameRate)
	case cfg.Bitrate < 0 || cfg.Bitrate > math.MaxInt32:
		return nil, fmt.Errorf("mediacodec: bitrate is out of range, got %d", cfg.Bitrate)
	case cfg.Quality < 0 || cfg.Quality > 1 || math.IsNaN(cfg.Quality):
		return nil, fmt.Errorf("mediacodec: quality must be within [0, 1], got %g", cfg.Quality)
	case cfg.Quality > 0 && cfg.Bitrate > 0:
		return nil, errors.New("mediacodec: WithQuality and WithBitrate are mutually exclusive")
	case cfg.KeyframeInterval < 0 || cfg.KeyframeInterval > math.MaxInt32:
		return nil, fmt.Errorf("mediacodec: keyframe interval is out of range, got %d", cfg.KeyframeInterval)
	case cfg.RateControl != VBR && cfg.RateControl != CBR:
		return nil, fmt.Errorf("mediacodec: unknown rate control %s", cfg.RateControl)
	}
	return newEncoder(ctx, backends(), cfg)
}

// newEncoder opens the encoder on the first attempt of the chain that
// supports cfg.
func newEncoder(ctx context.Context, c candidates, cfg codec.EncoderConfig) (Encoder, error) {
	return openFirst(ctx, c.chain(cfg.HardwareOnly), cfg.Codec, Encode, func(a attempt) (Encoder, error) {
		cfg := cfg
		cfg.AllowSoftware = a.allowSoftware
		e, err := openEncoder(ctx, a.backend, cfg)
		if err != nil {
			return nil, err
		}
		reopen := func(cfg codec.EncoderConfig) (codec.Encoder, error) {
			return openEncoder(context.Background(), a.backend, cfg)
		}
		return &rateEncoder{inner: e, cfg: cfg, open: reopen}, nil
	})
}

// openEncoder opens the encoder on b. A backend that rejects packed RGB
// input is asked again for NV12 and, when it accepts, gets the conversion
// in Go in front of it.
func openEncoder(ctx context.Context, b codec.Backend, cfg codec.EncoderConfig) (Encoder, error) {
	e, err := b.NewEncoder(ctx, cfg)
	if (cfg.InputFormat == RGBA || cfg.InputFormat == BGRA) && errors.Is(err, ErrUnsupported) {
		m := pixconv.EncoderMatrix(cfg.Codec)
		nv12 := cfg
		nv12.InputFormat = NV12
		nv12.BT709 = m == pixconv.BT709
		if e, err = b.NewEncoder(ctx, nv12); err == nil {
			return pixconv.WrapEncoder(e, cfg.InputFormat, cfg.Width, cfg.Height, m), nil
		}
	}
	if err != nil {
		return nil, err
	}
	return e, nil
}

type decoderOption func(*codec.DecoderConfig)

func (f decoderOption) ApplyDecoder(c *codec.DecoderConfig) { f(c) }

type encoderOption func(*codec.EncoderConfig)

func (f encoderOption) ApplyEncoder(c *codec.EncoderConfig) { f(c) }

// sharedOption is an option both constructors accept.
type sharedOption struct {
	dec func(*codec.DecoderConfig)
	enc func(*codec.EncoderConfig)
}

func (o sharedOption) ApplyDecoder(c *codec.DecoderConfig) { o.dec(c) }
func (o sharedOption) ApplyEncoder(c *codec.EncoderConfig) { o.enc(c) }

// WithHardwareOnly restricts the selection to the platform's hardware
// engines: neither the operating system's software codecs nor the codecs
// written in Go are tried.
func WithHardwareOnly() Option {
	return sharedOption{
		dec: func(c *codec.DecoderConfig) { c.HardwareOnly = true },
		enc: func(c *codec.EncoderConfig) { c.HardwareOnly = true },
	}
}

// WithTimeScale sets the number of PTS units per second. The default is
// 90000 (DefaultTimeScale).
func WithTimeScale(unitsPerSecond int32) Option {
	return sharedOption{
		dec: func(c *codec.DecoderConfig) { c.TimeScale = unitsPerSecond },
		enc: func(c *codec.EncoderConfig) { c.TimeScale = unitsPerSecond },
	}
}

// WithOutputFormat requests a pixel format for decoded frames: NV12 (the
// default), RGBA or BGRA, or Native for frames that stay in GPU memory
// (WithNativeOutput of every kind, where a decoder that cannot do that is
// not taken: the error matches ErrUnsupported when none can). RGBA and BGRA frames have one plane with rows of
// exactly 4*Width bytes, ready for ebiten.Image.WritePixels or image.RGBA.
// The backend converts where it can; for a backend that returns NV12 only
// the frames are converted in Go, with the colour matrix and range the
// stream declares (for a stream that declares none, BT.709 for pictures
// larger than 704x576 and BT.601 otherwise; for VP8, BT.601).
func WithOutputFormat(f PixelFormat) DecoderOption {
	return decoderOption(func(c *codec.DecoderConfig) { c.OutputFormat = f })
}

// allNativeKinds lists every NativeKind.
var allNativeKinds = []NativeKind{NativeVideoFrame, NativeDMABuf, NativeIOSurface, NativeD3D11, NativeHardwareBuffer, NativeCUDA}

// WithNativeOutput asks for decoded frames that stay in the GPU memory the
// decoder put them in, as one of kinds (any kind when none is given): the
// frames are in the Native format, without Planes, and Frame.Native
// describes the memory. A decoder whose backend cannot do that returns
// frames in the format of WithOutputFormat (NV12 by default) instead; the
// selection does not skip it. Backend().Native reports the kind the decoder
// returns, or 0 for CPU memory.
//
// The caller may hold four Native frames while decoding goes on; with more,
// Send may report ErrAgain until one is released. Release a frame only once
// the GPU has finished reading it (see Frame.Native).
func WithNativeOutput(kinds ...NativeKind) DecoderOption {
	return decoderOption(func(c *codec.DecoderConfig) {
		c.NativeKinds = append([]NativeKind(nil), kinds...)
		if len(kinds) == 0 {
			c.NativeKinds = allNativeKinds
		}
	})
}

// WithDecodeOrder makes Receive return frames in decode order, as the
// backend produces them, instead of display order. It avoids the latency of
// the reorder buffer for streams without B-frames whose headers do not say
// so, and is what a transcoder that preserves timestamps wants.
func WithDecodeOrder() DecoderOption {
	return decoderOption(func(c *codec.DecoderConfig) { c.DisplayOrder = false })
}

// WithInputFormat sets the pixel format of frames given to Encoder.Send:
// NV12 (the default), RGBA or BGRA. The alpha byte of RGBA and BGRA input
// is ignored. A backend whose encoder takes NV12 only gets RGBA and BGRA
// frames converted in Go (BT.709, video range) and declares that matrix in
// the stream where the encoder lets it; VP8, which cannot declare one, is
// converted with BT.601.
func WithInputFormat(f PixelFormat) EncoderOption {
	return encoderOption(func(c *codec.EncoderConfig) { c.InputFormat = f })
}

// WithFrameRate tells the encoder the expected frame rate. It sets the
// duration of every frame and lets rate control plan for the rate.
func WithFrameRate(fps float64) EncoderOption {
	return encoderOption(func(c *codec.EncoderConfig) { c.FrameRate = fps })
}

// WithBitrate sets the target bitrate in bits per second. The rate control
// mode is VBR unless WithRateControl(CBR) is also given.
func WithBitrate(bitsPerSecond int) EncoderOption {
	return encoderOption(func(c *codec.EncoderConfig) { c.Bitrate = bitsPerSecond })
}

// WithRateControl selects VBR (default) or CBR for the bitrate given with
// WithBitrate. Backends that cannot do CBR
// report ErrUnsupported.
func WithRateControl(rc RateControl) EncoderOption {
	return encoderOption(func(c *codec.EncoderConfig) { c.RateControl = rc })
}

// WithQuality requests constant-quality coding with q in (0, 1] (higher is
// better) instead of a bitrate target. It cannot be combined with
// WithBitrate. Backends without a quality mode report ErrUnsupported.
func WithQuality(q float64) EncoderOption {
	return encoderOption(func(c *codec.EncoderConfig) { c.Quality = q })
}

// WithKeyframeInterval makes every n-th frame a keyframe, counted from the
// first frame and from every Flush. The encoder may insert extra keyframes.
// 0 (the default) leaves keyframe placement to the backend.
func WithKeyframeInterval(frames int) EncoderOption {
	return encoderOption(func(c *codec.EncoderConfig) { c.KeyframeInterval = frames })
}

// WithBFrames allows the encoder to use B-frames. Packets then arrive in
// decode order with DTS lagging PTS. B-frames are off by default.
func WithBFrames() EncoderOption {
	return encoderOption(func(c *codec.EncoderConfig) { c.BFrames = true })
}

// WithLowLatency configures the encoder for live streaming: real-time rate
// control, no frame reordering and the backend's low-latency mode where it
// has one. WithKeyframeInterval and Frame.ForceKeyframe keep working.
func WithLowLatency() EncoderOption {
	return encoderOption(func(c *codec.EncoderConfig) { c.LowLatency = true })
}

// WithProfile selects the coding profile. Combinations the codec does not
// define (ProfileBaseline or ProfileHigh with HEVC) report ErrUnsupported.
func WithProfile(p Profile) EncoderOption {
	return encoderOption(func(c *codec.EncoderConfig) { c.Profile = p })
}
