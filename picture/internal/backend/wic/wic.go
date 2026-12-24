//go:build windows && (amd64 || arm64)

// Package wic is the Windows picture backend: the Windows Imaging
// Component, through COM vtables called with syscall.SyscallN. WIC reads
// the formats of its installed codecs (BMP, GIF, ICO, JPEG, PNG and TIFF
// built in; HEIF, WebP and AVIF from Microsoft Store extensions), scales
// with its Fant filter and converts to premultiplied RGBA. It does not
// apply a picture's orientation; the backend reads it from the photo
// metadata (System.Photo.Orientation) and turns the pixels in Go.
//
// The decoding follows nsgo's internal/platform/windows/wic.go and
// wic_codecs.go (Apache-2.0, see NOTICE).
package wic

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// Name is the backend's name.
const Name = "wic"

var (
	ole32         = windows.NewLazySystemDLL("ole32.dll")
	kernel32      = windows.NewLazySystemDLL("kernel32.dll")
	windowscodecs = windows.NewLazySystemDLL("windowscodecs.dll")

	procCoInitializeEx         = ole32.NewProc("CoInitializeEx")
	procCoUninitialize         = ole32.NewProc("CoUninitialize")
	procCoCreateInstance       = ole32.NewProc("CoCreateInstance")
	procCreateStreamOnHGlobal  = ole32.NewProc("CreateStreamOnHGlobal")
	procGetHGlobalFromStream   = ole32.NewProc("GetHGlobalFromStream")
	procPropVariantClear       = ole32.NewProc("PropVariantClear")
	procGlobalLock             = kernel32.NewProc("GlobalLock")
	procGlobalUnlock           = kernel32.NewProc("GlobalUnlock")
	procWICConvertBitmapSource = windowscodecs.NewProc("WICConvertBitmapSource")
)

func guid(s string) windows.GUID {
	g, err := windows.GUIDFromString("{" + s + "}")
	if err != nil {
		panic(err)
	}
	return g
}

// Identifiers from wincodec.h.
var (
	clsidWICImagingFactory = guid("cacaf262-9370-4615-a13b-9f5539da4c0a")
	iidWICImagingFactory   = guid("ec5ec8a9-c395-4314-9c77-54d7a935ff70")
	iidWICBitmapCodecInfo  = guid("e87a44c4-b76e-4c47-8b09-298eb12a2714")
	formatPRGBA            = guid("3cc4a650-a527-4d37-a916-3142c7ebedba") // GUID_WICPixelFormat32bppPRGBA
	formatRGBA             = guid("f5c7ad2d-6a8d-43dd-a7a8-a29935261ae9") // GUID_WICPixelFormat32bppRGBA
	formatBGRA             = guid("6fddc324-4e03-4bfe-b185-3d77768dc90f") // GUID_WICPixelFormat32bppBGRA
	formatBGR              = guid("6fddc324-4e03-4bfe-b185-3d77768dc90c") // GUID_WICPixelFormat24bppBGR
	containerPNG           = guid("1b7cfaf4-713f-473c-bbcd-6137425faeaf")
	containerJPEG          = guid("19e4a5aa-5662-4fc5-a0c0-1758028e1057")
)

// Vtable slots, counted from IUnknown's QueryInterface (0), AddRef and
// Release.
const (
	slotRelease = 2

	// IWICImagingFactory
	factoryCreateDecoderFromFilename = 3
	factoryCreateDecoderFromStream   = 4
	factoryCreateEncoder             = 8
	factoryCreateBitmapScaler        = 11
	factoryCreateStream              = 14
	factoryCreateBitmapFromMemory    = 20
	factoryCreateComponentEnumerator = 23

	// IWICBitmapDecoder
	decoderGetFrameCount = 12
	decoderGetFrame      = 13

	// IWICBitmapSource, and IWICBitmapFrameDecode and IWICBitmapScaler
	// after it
	sourceGetSize              = 3
	sourceCopyPixels           = 7
	frameGetMetadataReader     = 8
	scalerInitialize           = 8
	metadataGetByName          = 5 // IWICMetadataQueryReader
	streamSeek                 = 5 // IStream
	streamInitializeFromMemory = 16

	// IWICBitmapEncoder, IWICBitmapFrameEncode, IPropertyBag2
	encoderInitialize     = 3
	encoderCreateNewFrame = 10
	encoderCommit         = 11
	frameInitialize       = 3
	frameSetSize          = 4
	frameSetPixelFormat   = 6
	frameWriteSource      = 11
	frameCommit           = 12
	propertyBagWrite      = 4

	// IEnumUnknown, IWICBitmapCodecInfo
	enumNext          = 3
	codecGetMimeTypes = 16
)

const (
	sFalse            = 1
	rpcEChangedMode   = 0x80010106
	genericRead       = 0x80000000
	vtUI1             = 17
	vtUI2             = 18
	vtR4              = 4
	interpolationFant = 3
	encoderNoCache    = 2
)

// object is a COM interface pointer.
type object uintptr

type hresult uint32

func (hr hresult) failed() bool { return hr&0x80000000 != 0 }

// call calls the method in vtable slot of o.
//
//go:uintptrescapes
func (o object) call(slot int, args ...uintptr) hresult {
	vtbl := *(*unsafe.Pointer)(unsafe.Add(nil, o))
	fn := *(*uintptr)(unsafe.Add(vtbl, slot*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(o)}, args...)...)
	return hresult(uint32(r))
}

func (o object) release() {
	if o != 0 {
		o.call(slotRelease)
	}
}

func hrError(op string, hr hresult) error {
	return fmt.Errorf("wic: %s failed with HRESULT 0x%08X", op, uint32(hr))
}

// withFactory runs fn with an imaging factory on a thread that has
// joined COM's multithreaded apartment, or the apartment it was in.
func withFactory(fn func(factory object) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	leave, err := joinMTA()
	if err != nil {
		return err
	}
	defer leave()
	factory, err := newFactory()
	if err != nil {
		return err
	}
	defer factory.release()
	return fn(factory)
}

// joinMTA makes the locked thread join COM's multithreaded apartment,
// unless it is in an apartment already, and returns how to leave.
func joinMTA() (leave func(), err error) {
	const coinitMultithreaded = 0
	r, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded)
	if hr := hresult(uint32(r)); hr.failed() && hr != rpcEChangedMode {
		return nil, hrError("CoInitializeEx", hr)
	} else if hr.failed() {
		return func() {}, nil
	}
	return func() { procCoUninitialize.Call() }, nil
}

func newFactory() (object, error) {
	var factory object
	const clsctxInprocServer = 1
	r, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidWICImagingFactory)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidWICImagingFactory)), uintptr(unsafe.Pointer(&factory)))
	if hr := hresult(uint32(r)); hr.failed() || factory == 0 {
		return 0, hrError("create the imaging factory", hr)
	}
	return factory, nil
}

// readable lists the media types of the registered decoders.
var readable = sync.OnceValues(func() (map[string]bool, error) {
	if err := windowscodecs.Load(); err != nil {
		return nil, err
	}
	mimes := map[string]bool{}
	err := withFactory(func(factory object) error {
		var enum object
		const componentDecoder, enumerateDefault = 1, 0
		if hr := factory.call(factoryCreateComponentEnumerator, componentDecoder, enumerateDefault, uintptr(unsafe.Pointer(&enum))); hr.failed() || enum == 0 {
			return hrError("enumerate the decoders", hr)
		}
		defer enum.release()
		for {
			var unk object
			hr := enum.call(enumNext, 1, uintptr(unsafe.Pointer(&unk)), 0)
			if hr == sFalse || hr.failed() || unk == 0 {
				return nil
			}
			var codec object
			hr = unk.call(0, uintptr(unsafe.Pointer(&iidWICBitmapCodecInfo)), uintptr(unsafe.Pointer(&codec)))
			unk.release()
			if hr.failed() || codec == 0 {
				continue
			}
			var n uint32
			if hr := codec.call(codecGetMimeTypes, 0, 0, uintptr(unsafe.Pointer(&n))); !hr.failed() && n > 0 {
				buf := make([]uint16, n)
				if hr := codec.call(codecGetMimeTypes, uintptr(n), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); !hr.failed() {
					for m := range strings.SplitSeq(windows.UTF16ToString(buf), ",") {
						if m = core.Canonical(m); m != "" {
							mimes[m] = true
						}
					}
				}
			}
			codec.release()
		}
	})
	return mimes, err
})

// Backend is the WIC backend.
type Backend struct{}

// Name implements core.Backend.
func (Backend) Name() string { return Name }

var info = core.Info{Name: Name}

// Reads implements core.Backend.
func (Backend) Reads(mime string) (core.Info, bool) {
	mimes, err := readable()
	return info, err == nil && (mime == "" || mimes[mime])
}

// Writes implements core.Backend.
func (Backend) Writes(mime string) (core.Info, bool) {
	return info, windowscodecs.Load() == nil && (mime == core.JPEG || mime == core.PNG)
}

// withFrame opens src's first frame and runs fn with it, its stored size
// and its EXIF orientation.
func withFrame(src *core.Source, fn func(factory, frame object, w, h, orientation int) error) error {
	if err := windowscodecs.Load(); err != nil {
		return err
	}
	return withFactory(func(factory object) error {
		decoder, free, err := openDecoder(factory, src)
		if err != nil {
			return err
		}
		defer free()
		var frame object
		if hr := decoder.call(decoderGetFrame, 0, uintptr(unsafe.Pointer(&frame))); hr.failed() || frame == 0 {
			return hrError("read the first frame", hr)
		}
		defer frame.release()
		var w, h uint32
		if hr := frame.call(sourceGetSize, uintptr(unsafe.Pointer(&w)), uintptr(unsafe.Pointer(&h))); hr.failed() {
			return hrError("read the size", hr)
		}
		if w == 0 || h == 0 || w > 1<<30 || h > 1<<30 {
			return fmt.Errorf("wic: the picture has no pixels: %w", image.ErrFormat)
		}
		return fn(factory, frame, int(w), int(h), orientation(frame))
	})
}

// openDecoder opens a decoder of src and returns the function that frees
// it and what it reads.
func openDecoder(factory object, src *core.Source) (decoder object, free func(), err error) {
	if src.Path != "" {
		path, err := windows.UTF16PtrFromString(src.Path)
		if err != nil {
			return 0, nil, err
		}
		const metadataCacheOnDemand = 0
		if hr := factory.call(factoryCreateDecoderFromFilename, uintptr(unsafe.Pointer(path)), 0, genericRead, metadataCacheOnDemand, uintptr(unsafe.Pointer(&decoder))); hr.failed() || decoder == 0 {
			return 0, nil, fmt.Errorf("%w: %w", hrError("open the file", hr), image.ErrFormat)
		}
		return decoder, decoder.release, nil
	}
	data, _ := src.Bytes()
	if len(data) == 0 || uint64(len(data)) > uint64(^uint32(0)) {
		return 0, nil, fmt.Errorf("wic: no data: %w", image.ErrFormat)
	}
	// The stream reads data in place for as long as the decoder lives.
	pin := new(runtime.Pinner)
	pin.Pin(&data[0])
	var stream object
	if hr := factory.call(factoryCreateStream, uintptr(unsafe.Pointer(&stream))); hr.failed() || stream == 0 {
		pin.Unpin()
		return 0, nil, hrError("create a stream", hr)
	}
	if hr := stream.call(streamInitializeFromMemory, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data))); hr.failed() {
		stream.release()
		pin.Unpin()
		return 0, nil, hrError("open the stream", hr)
	}
	if hr := factory.call(factoryCreateDecoderFromStream, uintptr(stream), 0, 0, uintptr(unsafe.Pointer(&decoder))); hr.failed() || decoder == 0 {
		stream.release()
		pin.Unpin()
		return 0, nil, fmt.Errorf("%w: %w", hrError("open the picture", hr), image.ErrFormat)
	}
	return decoder, func() {
		decoder.release()
		stream.release()
		pin.Unpin()
	}, nil
}

// propVariant is PROPVARIANT on 64-bit Windows.
type propVariant struct {
	vt  uint16
	_   [3]uint16
	val [2]uint64
}

// orientation reads the EXIF orientation of frame from its photo
// metadata, or 1.
func orientation(frame object) int {
	if o, ok := metadata(frame, "System.Photo.Orientation"); ok && o >= 1 && o <= 8 {
		return o
	}
	return 1
}

// metadata reads the unsigned integer at the metadata query name of
// frame.
func metadata(frame object, name string) (int, bool) {
	var reader object
	if hr := frame.call(frameGetMetadataReader, uintptr(unsafe.Pointer(&reader))); hr.failed() || reader == 0 {
		return 0, false
	}
	defer reader.release()
	query, _ := windows.UTF16PtrFromString(name)
	var v propVariant
	if hr := reader.call(metadataGetByName, uintptr(unsafe.Pointer(query)), uintptr(unsafe.Pointer(&v))); hr.failed() {
		return 0, false
	}
	defer procPropVariantClear.Call(uintptr(unsafe.Pointer(&v)))
	switch v.vt {
	case vtUI1:
		return int(uint8(v.val[0])), true
	case vtUI2:
		return int(uint16(v.val[0])), true
	}
	return 0, false
}

// upright returns the displayed size of a w x h frame with orientation o.
func upright(w, h, o int) (int, int) {
	if o >= 5 {
		return h, w
	}
	return w, h
}

// Probe implements core.Backend.
func (Backend) Probe(ctx context.Context, src *core.Source) (w, h int, err error) {
	err = withFrame(src, func(_, _ object, fw, fh, o int) error {
		w, h = upright(fw, fh, o)
		return nil
	})
	return w, h, err
}

// Decode implements core.Backend.
func (Backend) Decode(ctx context.Context, src *core.Source, r core.Request) (out *image.RGBA, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	err = withFrame(src, func(factory, frame object, w, h, o int) error {
		uw, uh := upright(w, h, o)
		if err := r.Check(uw, uh); err != nil {
			return err
		}
		tw, th := r.Size(uw, uh)
		tw, th = upright(tw, th, o) // back to the stored orientation
		var source object
		if r, _, _ := procWICConvertBitmapSource.Call(uintptr(unsafe.Pointer(&formatPRGBA)), uintptr(frame), uintptr(unsafe.Pointer(&source))); hresult(uint32(r)).failed() || source == 0 {
			return hrError("convert the pixels", hresult(uint32(r)))
		}
		defer source.release()
		if tw != w || th != h {
			var scaler object
			if hr := factory.call(factoryCreateBitmapScaler, uintptr(unsafe.Pointer(&scaler))); hr.failed() || scaler == 0 {
				return hrError("create a scaler", hr)
			}
			defer scaler.release()
			if hr := scaler.call(scalerInitialize, uintptr(source), uintptr(tw), uintptr(th), interpolationFant); hr.failed() {
				return hrError("scale", hr)
			}
			source = scaler
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		img := image.NewRGBA(image.Rect(0, 0, tw, th))
		if hr := source.call(sourceCopyPixels, 0, uintptr(img.Stride), uintptr(len(img.Pix)), uintptr(unsafe.Pointer(&img.Pix[0]))); hr.failed() {
			return hrError("decode the pixels", hr)
		}
		out = core.Orient(img, o)
		return nil
	})
	return out, err
}

// propBag2 is PROPBAG2 on 64-bit Windows.
type propBag2 struct {
	typ    uint32
	vt     uint16
	cfType uint16
	hint   uint32
	name   *uint16
	clsid  windows.GUID
}

// variant is VARIANT on 64-bit Windows.
type variant struct {
	vt  uint16
	_   [3]uint16
	val [2]uint64
}

// Encode implements core.Backend. JPEG takes img's colour over black;
// PNG takes straight alpha.
func (Backend) Encode(ctx context.Context, img *image.RGBA, mime string, quality int) (out []byte, err error) {
	if err := windowscodecs.Load(); err != nil {
		return nil, err
	}
	container, format, pix := &containerJPEG, formatBGR, core.Packed(img)
	switch mime {
	case core.JPEG:
	case core.PNG:
		container, format, pix = &containerPNG, formatBGRA, core.Unpremultiplied(img)
	default:
		return nil, fmt.Errorf("wic: cannot write %s", mime)
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	err = withFactory(func(factory object) error {
		var stream object
		if r, _, _ := procCreateStreamOnHGlobal.Call(0, 1, uintptr(unsafe.Pointer(&stream))); hresult(uint32(r)).failed() || stream == 0 {
			return hrError("CreateStreamOnHGlobal", hresult(uint32(r)))
		}
		defer stream.release()
		var encoder object
		if hr := factory.call(factoryCreateEncoder, uintptr(unsafe.Pointer(container)), 0, uintptr(unsafe.Pointer(&encoder))); hr.failed() || encoder == 0 {
			return hrError("create the encoder", hr)
		}
		defer encoder.release()
		if hr := encoder.call(encoderInitialize, uintptr(stream), encoderNoCache); hr.failed() {
			return hrError("initialise the encoder", hr)
		}
		var frame, props object
		if hr := encoder.call(encoderCreateNewFrame, uintptr(unsafe.Pointer(&frame)), uintptr(unsafe.Pointer(&props))); hr.failed() || frame == 0 {
			return hrError("create a frame", hr)
		}
		defer frame.release()
		defer props.release()
		if mime == core.JPEG && props != 0 {
			name, _ := windows.UTF16PtrFromString("ImageQuality")
			const propBagTypeData = 1
			bag := propBag2{typ: propBagTypeData, vt: vtR4, name: name}
			v := variant{vt: vtR4}
			*(*float32)(unsafe.Pointer(&v.val)) = float32(quality) / 100
			if hr := props.call(propertyBagWrite, 1, uintptr(unsafe.Pointer(&bag)), uintptr(unsafe.Pointer(&v))); hr.failed() {
				return hrError("set the quality", hr)
			}
		}
		if hr := frame.call(frameInitialize, uintptr(props)); hr.failed() {
			return hrError("initialise the frame", hr)
		}
		if hr := frame.call(frameSetSize, uintptr(w), uintptr(h)); hr.failed() {
			return hrError("set the size", hr)
		}
		if hr := frame.call(frameSetPixelFormat, uintptr(unsafe.Pointer(&format))); hr.failed() {
			return hrError("set the pixel format", hr)
		}
		var bitmap object
		if hr := factory.call(factoryCreateBitmapFromMemory, uintptr(w), uintptr(h), uintptr(unsafe.Pointer(&formatRGBA)),
			uintptr(4*w), uintptr(len(pix)), uintptr(unsafe.Pointer(&pix[0])), uintptr(unsafe.Pointer(&bitmap))); hr.failed() || bitmap == 0 {
			return hrError("create a bitmap", hr)
		}
		defer bitmap.release()
		var converted object
		if r, _, _ := procWICConvertBitmapSource.Call(uintptr(unsafe.Pointer(&format)), uintptr(bitmap), uintptr(unsafe.Pointer(&converted))); hresult(uint32(r)).failed() || converted == 0 {
			return hrError("convert the pixels", hresult(uint32(r)))
		}
		defer converted.release()
		if hr := frame.call(frameWriteSource, uintptr(converted), 0); hr.failed() {
			return hrError("write the pixels", hr)
		}
		if hr := frame.call(frameCommit); hr.failed() {
			return hrError("commit the frame", hr)
		}
		if hr := encoder.call(encoderCommit); hr.failed() {
			return hrError("commit the encoder", hr)
		}
		const streamSeekCur = 1
		var size uint64
		if hr := stream.call(streamSeek, 0, streamSeekCur, uintptr(unsafe.Pointer(&size))); hr.failed() {
			return hrError("measure the output", hr)
		}
		var global uintptr
		if r, _, _ := procGetHGlobalFromStream.Call(uintptr(stream), uintptr(unsafe.Pointer(&global))); hresult(uint32(r)).failed() {
			return hrError("GetHGlobalFromStream", hresult(uint32(r)))
		}
		p, _, _ := procGlobalLock.Call(global)
		if p == 0 {
			return errors.New("wic: cannot read the output")
		}
		out = append([]byte(nil), unsafe.Slice((*byte)(unsafe.Add(nil, p)), size)...)
		procGlobalUnlock.Call(global)
		return nil
	})
	return out, err
}
