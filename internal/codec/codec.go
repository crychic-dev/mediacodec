// Package codec holds the core types shared by the public mediacodec API and
// its platform backends. It is internal; import github.com/crychic-dev/mediacodec
// instead, which re-exports these types.
package codec

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/crychic-dev/mediacodec/mediaformat"
)

// Codec identifies a coding format by name, as mediaformat does: the video
// formats H264, HEVC, AV1, VP8 and VP9 are the ones the backends handle (the audio
// formats are github.com/crychic-dev/mediacodec/audiocodec's).
type Codec = mediaformat.Codec

const (
	H264 = mediaformat.H264
	HEVC = mediaformat.HEVC
	AV1  = mediaformat.AV1
	VP8  = mediaformat.VP8
	VP9  = mediaformat.VP9
)

// IsVideo reports whether c is a codec the video backends handle.
func IsVideo(c Codec) bool { return c == H264 || c == HEVC || c == AV1 || c == VP8 || c == VP9 }

// Direction selects decoding or encoding.
type Direction uint8

const (
	Decode Direction = iota + 1
	Encode
)

func (d Direction) String() string {
	switch d {
	case Decode:
		return "decode"
	case Encode:
		return "encode"
	}
	return fmt.Sprintf("direction(%d)", uint8(d))
}

// PixelFormat describes the memory layout of a raw Frame.
type PixelFormat uint8

const (
	// NV12 is 8-bit 4:2:0 with a full-resolution Y plane followed by one
	// interleaved CbCr plane at half resolution.
	NV12 PixelFormat = iota + 1
	// RGBA is 8-bit packed RGB with alpha in one plane, R first in memory,
	// 4 bytes per pixel and rows of exactly 4*Width bytes (no padding), so
	// that Planes[0] can be handed to ebiten.Image.WritePixels or wrapped
	// in an image.RGBA as is. Decoders emit alpha 255; encoders ignore
	// alpha.
	RGBA
	// BGRA is RGBA with B first in memory (the native 32-bit format of
	// Metal, Direct3D and Core Video).
	BGRA
	// Native leaves a decoded picture in the GPU memory the decoder put it
	// in instead of copying it into CPU memory: the frame has no Planes and
	// Frame.Native returns a description of that memory, whose type
	// NativeKind names. Only decoders produce it.
	Native
)

func (p PixelFormat) String() string {
	switch p {
	case NV12:
		return "nv12"
	case RGBA:
		return "rgba"
	case BGRA:
		return "bgra"
	case Native:
		return "native"
	}
	return fmt.Sprintf("pixelformat(%d)", uint8(p))
}

// PlaneCount returns the number of planes of a frame in format p, or 0 for
// an unknown format and for Native, whose pixels are not in CPU memory.
func (p PixelFormat) PlaneCount() int {
	switch p {
	case NV12:
		return 2
	case RGBA, BGRA:
		return 1
	}
	return 0
}

// PlaneLayout returns the number of rows and the number of meaningful bytes
// per row of plane i of a picture of the given size, or (0, 0) when the
// plane does not exist.
func (p PixelFormat) PlaneLayout(i, width, height int) (rows, rowBytes int) {
	if width <= 0 || height <= 0 {
		return 0, 0
	}
	switch p {
	case NV12:
		switch i {
		case 0:
			return height, width
		case 1:
			chromaWidth := width/2 + width%2
			if chromaWidth > int(^uint(0)>>1)/2 {
				return 0, 0
			}
			return height/2 + height%2, chromaWidth * 2
		}
	case RGBA, BGRA:
		if i == 0 && width <= int(^uint(0)>>1)/4 {
			return height, width * 4
		}
	}
	return 0, 0
}

// FrameSize returns the number of bytes of a tightly packed picture of the
// given size in format p, or 0 for an invalid size, an unknown format, or
// a size that cannot be represented as an int.
func (p PixelFormat) FrameSize(width, height int) int {
	n := 0
	for i := 0; i < p.PlaneCount(); i++ {
		rows, rowBytes := p.PlaneLayout(i, width, height)
		if rows <= 0 || rowBytes <= 0 || rows > (int(^uint(0)>>1)-n)/rowBytes {
			return 0
		}
		n += rows * rowBytes
	}
	return n
}

// RateControl selects how an encoder spends its bit budget.
type RateControl uint8

const (
	// VBR targets the configured bitrate on average and lets the size of
	// individual frames vary with content.
	VBR RateControl = iota + 1
	// CBR holds the bitrate constant, padding frames when necessary. It is
	// meant for streaming paths that require a steady rate.
	CBR
)

func (r RateControl) String() string {
	switch r {
	case VBR:
		return "vbr"
	case CBR:
		return "cbr"
	}
	return fmt.Sprintf("ratecontrol(%d)", uint8(r))
}

// Profile selects the coding profile of an encoder.
type Profile uint8

const (
	// ProfileDefault lets the backend choose.
	ProfileDefault Profile = iota
	// ProfileBaseline is H.264 Baseline (no B-frames, CAVLC).
	ProfileBaseline
	// ProfileMain is H.264 Main or HEVC Main.
	ProfileMain
	// ProfileHigh is H.264 High.
	ProfileHigh
)

func (p Profile) String() string {
	switch p {
	case ProfileDefault:
		return "default"
	case ProfileBaseline:
		return "baseline"
	case ProfileMain:
		return "main"
	case ProfileHigh:
		return "high"
	}
	return fmt.Sprintf("profile(%d)", uint8(p))
}

// Capability is one codec/direction pair a backend can serve on this machine.
type Capability struct {
	Backend   string
	Codec     Codec
	Direction Direction
	// Hardware is true when the backend reports a hardware engine for this
	// capability. Software paths are only listed when a backend exposes them.
	Hardware bool
	// MaxWidth and MaxHeight are 0 when the backend does not report limits.
	MaxWidth  int
	MaxHeight int
	// Device names the GPU (and, for Media Foundation, the transform) that
	// serves the capability as the system reports it, for example
	// "AMD Radeon(TM) Graphics (AMDh264Encoder)". It is for logs and
	// reports: on a machine with two GPUs it tells which one a backend
	// uses. Empty when the backend does not say.
	Device string
}

// Packet is one compressed access unit (one picture). Decoders consume
// Packets and encoders produce them. It is mediaformat.Packet, so the
// container packages hand their packets over as they are.
//
// For H.264 and HEVC, Data holds a complete access unit in Annex-B
// byte-stream form (start codes). Parameter sets (SPS/PPS/VPS) may be
// included in-band; encoders put them in front of every keyframe. For AV1,
// Data holds one temporal unit in the low-overhead OBU format (the content
// of an IVF frame or an ISOBMFF sample), with or without temporal delimiter
// OBUs; the sequence header travels in-band the same way. For VP8, Data
// holds one frame, and for VP9 one frame or one superframe (the content of
// an IVF frame or a WebM block).
type Packet = mediaformat.Packet

// Order is the display-order key the reorder layer derives for a picture
// from its slice header. It hands the key to the backend decoder before
// the packet (OrderSetter) and the decoder copies it to the Frame it
// produces for the packet.
type Order struct {
	// Seq counts coded video sequences: it increases whenever the picture
	// order count restarts (IDR and BLA pictures). Frames of an older
	// sequence are always displayed before frames of a newer one.
	Seq uint32
	// POC is the picture order count within the sequence.
	POC int32
	// Reorder is the number of frames that may precede this frame in decode
	// order and follow it in display order (num_reorder_frames).
	Reorder uint8
}

// OrderSetter is implemented by backend decoders that carry display-order
// keys: the reorder layer calls SetPacketOrder right before Send, and the
// decoder attaches the key to the frame of that packet. Embed OrderHolder
// to implement it.
type OrderSetter interface {
	SetPacketOrder(Order)
}

// OrderHolder holds the key of the packet being sent.
type OrderHolder struct{ next Order }

// SetPacketOrder implements OrderSetter.
func (h *OrderHolder) SetPacketOrder(o Order) { h.next = o }

// PacketOrder returns the key of the packet being sent (the zero Order
// when no reorder layer runs).
func (h *OrderHolder) PacketOrder() Order { return h.next }

// Frame is one raw picture in CPU memory.
//
// Planes and Strides follow Format. Frames returned by a decoder are owned
// by the library and must be returned with Release once the caller is done
// with them. Frames handed to an encoder are owned by the caller; the encoder
// copies them before Send returns.
type Frame struct {
	Width   int
	Height  int
	Format  PixelFormat
	Planes  [][]byte
	Strides []int
	PTS     int64
	// ForceKeyframe asks an encoder to code this frame as a keyframe. It is
	// an input to Encoder.Send only; decoders leave it false.
	ForceKeyframe bool

	release  func()
	released uint32 // set once by the Release that runs release
	native   any
	order    Order
}

// Release returns the frame memory to the decoder. The frame must not be
// used afterwards. Release is idempotent, also when called from several
// goroutines at once, and a no-op for caller-owned frames.
func (f *Frame) Release() {
	if f == nil || f.release == nil {
		return
	}
	if !atomic.CompareAndSwapUint32(&f.released, 0, 1) {
		return
	}
	f.release()
	f.Planes = nil
	f.Strides = nil
	f.native = nil
}

// Native returns the description of the GPU memory of a frame in the
// Native format, and nil for every other frame: a *DMABufFrame,
// *IOSurfaceFrame, *D3D11Frame, *HardwareBufferFrame or *CUDAFrame, or in a
// browser the WebCodecs VideoFrame as a syscall/js Value. NativeKind names
// which.
//
// The memory belongs to the frame. Release it only once the GPU has
// finished every read of it, that is when the fence of the last GPU
// submission that sampled or copied it has signalled: after Release the
// decoder writes new pictures into the same memory.
func (f *Frame) Native() any { return f.native }

// SetRelease installs the release callback. Backends call it when they
// construct a Frame.
func SetRelease(f *Frame, fn func()) { f.release = fn }

// SetNative installs the backend-specific handle.
func SetNative(f *Frame, n any) { f.native = n }

// SetFrameOrder attaches the display-order key of the packet the frame was
// decoded from. Backends call it when they construct a Frame.
func SetFrameOrder(f *Frame, o Order) { f.order = o }

// FrameOrder returns the display-order key attached to a frame.
func FrameOrder(f *Frame) Order { return f.order }

// Decoder turns Packets into Frames.
//
// Methods are safe to call from one goroutine at a time. The typical loop is:
// Send a packet, then call Receive until it returns ErrAgain, repeat; at end
// of stream call Flush and Receive until io.EOF.
type Decoder interface {
	// Send feeds one access unit. It returns ErrAgain when the decoder cannot
	// take more input until Receive has drained output.
	Send(ctx context.Context, p Packet) error
	// Receive returns the next decoded frame. It returns ErrAgain when no
	// frame is ready and more input is needed, and io.EOF after Flush once
	// all frames have been returned.
	Receive(ctx context.Context) (*Frame, error)
	// Flush drains the decoder. After Flush the decoder can be reused; the
	// next Send must start at a keyframe (this doubles as a seek reset).
	Flush(ctx context.Context) error
	// Close releases backend resources. Frames already returned stay valid
	// until their own Release.
	Close() error
	// Backend reports the backend that decodes.
	Backend() BackendInfo
}

// Encoder turns Frames into Packets.
//
// Methods are safe to call from one goroutine at a time. The typical loop
// mirrors the Decoder: Send a frame, then call Receive until it returns
// ErrAgain, repeat; at end of stream call Flush and Receive until io.EOF.
type Encoder interface {
	// Send encodes one raw frame. The frame's Format, Width and Height must
	// match the encoder configuration and PTS must increase from frame to
	// frame. The pixel data is copied before Send returns, so the caller may
	// reuse the frame memory. Send returns ErrAgain when too many packets
	// are waiting to be received.
	Send(ctx context.Context, f *Frame) error
	// Receive returns the next encoded access unit in decode order. It
	// returns ErrAgain when no packet is ready and more input is needed, and
	// io.EOF after Flush once every packet has been returned.
	Receive(ctx context.Context) (Packet, error)
	// Flush makes the encoder emit every frame it is holding. It blocks
	// until the backend has produced them. After Flush the encoder can be
	// reused; the next frame is coded as a keyframe.
	Flush(ctx context.Context) error
	// Close releases backend resources. Packets already returned stay valid.
	Close() error
	// SetBitrate changes the target bitrate, in bits per second, of the
	// frames sent from now on; an encoder opened for constant quality
	// switches to the bitrate. Where the backend cannot change the target
	// of a running session, a new session on the same backend takes over
	// at the next frame, which is coded as a keyframe; the running one
	// keeps encoding until then and stays when the new one fails to open.
	// (A backend encoder reports ErrUnsupported for that case.)
	SetBitrate(bitsPerSecond int) error
	// Backend reports the backend that encodes.
	Backend() BackendInfo
}

// BackendInfo describes the backend behind a decoder or an encoder.
type BackendInfo struct {
	// Name is the backend's name as Capability.Backend reports it.
	Name string
	// Hardware is true when the backend is known to run on a hardware
	// engine. A backend that was allowed the operating system's software
	// codec and cannot tell which one the system picked reports false.
	Hardware bool
	// Device names the GPU, transform or codec as the system reports it,
	// as in Capability.Device. Empty when the backend does not say.
	Device string
	// Native is the kind of the Native frames a decoder returns, or 0 when
	// it returns frames in CPU memory.
	Native NativeKind
}

var (
	// ErrUnsupported is matched by errors.Is for every unsupported codec,
	// direction, format or platform. The concrete error is *UnsupportedError.
	// It is mediaformat.ErrUnsupported, so one test covers both.
	ErrUnsupported = mediaformat.ErrUnsupported
	// ErrAgain means "nothing to do right now": Receive has no output and the
	// caller should Send more input, or Send cannot accept input until
	// Receive has drained output.
	ErrAgain = errors.New("mediacodec: try again")
	// ErrClosed is returned after Close.
	ErrClosed = errors.New("mediacodec: closed")
	// ErrInvalidData is returned for input that is not a usable bitstream or
	// frame. It is mediaformat.ErrInvalidData, so that a damaged file and a
	// damaged packet are caught by one test.
	ErrInvalidData = mediaformat.ErrInvalidData
)

// UnsupportedError explains which combination is unsupported and why.
type UnsupportedError struct {
	Backend   string
	Codec     Codec
	Direction Direction
	Reason    string
	// Causes holds the failure of every backend that was tried, in the
	// order they were tried, when no backend opened.
	Causes []error
}

func (e *UnsupportedError) Error() string {
	b := e.Backend
	if b == "" {
		b = "any backend"
	}
	msg := fmt.Sprintf("mediacodec: %s %s is unsupported by %s: %s", e.Codec, e.Direction, b, e.Reason)
	for i, c := range e.Causes {
		sep := "; "
		if i == 0 {
			sep = ": "
		}
		msg += sep + c.Error()
	}
	return msg
}

// Is reports true for ErrUnsupported so errors.Is(err, ErrUnsupported) works.
func (e *UnsupportedError) Is(target error) bool { return target == ErrUnsupported }

// Unwrap returns Causes, so that errors.As finds a backend's error.
func (e *UnsupportedError) Unwrap() []error { return e.Causes }

// BackendError carries a native status code from a backend call.
type BackendError struct {
	Backend string
	Op      string
	Status  int64
	Message string
}

func (e *BackendError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("mediacodec: %s: %s failed: %s (status %d)", e.Backend, e.Op, e.Message, e.Status)
	}
	return fmt.Sprintf("mediacodec: %s: %s failed with status %d", e.Backend, e.Op, e.Status)
}

// DecoderConfig is the resolved set of decoder options handed to a backend.
type DecoderConfig struct {
	Codec Codec
	// AllowSoftware permits a backend to use the OS software decoder when no
	// hardware engine exists. The selection sets it for its second pass;
	// without it unsupported is reported instead.
	AllowSoftware bool
	// HardwareOnly stops the selection after the hardware engines. Backends
	// do not look at it.
	HardwareOnly bool
	// OutputFormat is the pixel format of returned frames in CPU memory.
	// It is never Native: the public API turns that into NativeKinds.
	OutputFormat PixelFormat
	// NativeKinds lists the kinds of Native frames the caller takes. A
	// backend that can leave its pictures on the GPU as one of them
	// returns Native frames and reports the kind in BackendInfo.Native;
	// otherwise it returns OutputFormat frames.
	NativeKinds []NativeKind
	// NativeOnly makes the selection refuse a decoder that returns frames
	// in CPU memory. Backends do not look at it.
	NativeOnly bool
	// TimeScale is the number of PTS units per second.
	TimeScale int32
	// DisplayOrder asks for frames in display order. Backends that emit
	// decode order are wrapped in the reorder layer by the public API;
	// a backend that reorders natively should implement DisplayOrderer.
	DisplayOrder bool
}

// AcceptsNative reports whether the caller takes Native frames of kind k.
func (c *DecoderConfig) AcceptsNative(k NativeKind) bool {
	for _, a := range c.NativeKinds {
		if a == k {
			return true
		}
	}
	return false
}

// DisplayOrderer is implemented by decoders that already emit frames in
// display order, so the public API does not wrap them in the reorder layer.
type DisplayOrderer interface {
	OutputsDisplayOrder() bool
}

// EncoderConfig is the resolved set of encoder options handed to a backend.
type EncoderConfig struct {
	Codec  Codec
	Width  int
	Height int
	// AllowSoftware permits a backend to use the OS software encoder when no
	// hardware engine exists. The selection sets it for its second pass;
	// without it unsupported is reported instead.
	AllowSoftware bool
	// HardwareOnly stops the selection after the hardware engines. Backends
	// do not look at it.
	HardwareOnly bool
	// InputFormat is the pixel format of frames given to Send.
	InputFormat PixelFormat
	// TimeScale is the number of PTS units per second.
	TimeScale int32
	// FrameRate is the expected frames per second, or 0 when unknown. Rate
	// control is more accurate when it is set.
	FrameRate float64
	// Bitrate is the target in bits per second, or 0 for the backend default.
	Bitrate int
	// RateControl selects VBR (default) or CBR when Bitrate is set.
	RateControl RateControl
	// Quality is a constant-quality target in (0, 1], or 0 when bitrate
	// control is used instead.
	Quality float64
	// KeyframeInterval is the number of frames from one keyframe to the
	// next, or 0 for the backend default.
	KeyframeInterval int
	// BFrames allows the encoder to reorder frames (use B-frames).
	BFrames bool
	// LowLatency configures the encoder for live streaming.
	LowLatency bool
	// Profile selects the coding profile; ProfileDefault lets the backend
	// choose.
	Profile Profile
	// BT709 asks the backend to declare BT.709 primaries, transfer
	// function and matrix in video range in the stream. The public API
	// sets it when it converts packed RGB input to NV12 itself (package
	// pixconv), so that decoders convert back with the same matrix.
	BT709 bool
}

// DecoderOption adjusts a DecoderConfig.
type DecoderOption interface {
	ApplyDecoder(*DecoderConfig)
}

// EncoderOption adjusts an EncoderConfig.
type EncoderOption interface {
	ApplyEncoder(*EncoderConfig)
}

// Option is accepted by both NewDecoder and NewEncoder.
type Option interface {
	DecoderOption
	EncoderOption
}

// Backend is implemented by each platform package.
type Backend interface {
	Name() string
	// Probe lists hardware capabilities. A backend whose native library is
	// absent returns (nil, nil); an error means the probe itself failed.
	Probe(ctx context.Context) ([]Capability, error)
	// NewDecoder returns a decoder or an error matching ErrUnsupported.
	NewDecoder(ctx context.Context, cfg DecoderConfig) (Decoder, error)
	// NewEncoder returns an encoder or an error matching ErrUnsupported.
	NewEncoder(ctx context.Context, cfg EncoderConfig) (Encoder, error)
}

var (
	registryMu sync.RWMutex
	registry   []Backend
	goRegistry []Backend
)

// Register adds a platform backend. Backends register themselves from init
// functions of the platform-specific files in the root package.
func Register(b Backend) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry = append(registry, b)
}

// RegisterGo adds a backend written in Go, which the selection tries after
// every platform backend.
func RegisterGo(b Backend) {
	registryMu.Lock()
	defer registryMu.Unlock()
	goRegistry = append(goRegistry, b)
}

// Backends returns the registered platform backends in registration order.
func Backends() []Backend {
	registryMu.RLock()
	defer registryMu.RUnlock()
	return append([]Backend(nil), registry...)
}

// GoBackends returns the registered Go backends in registration order.
func GoBackends() []Backend {
	registryMu.RLock()
	defer registryMu.RUnlock()
	return append([]Backend(nil), goRegistry...)
}
