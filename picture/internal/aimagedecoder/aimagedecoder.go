//go:build android || mediacodec_typecheck

// Package aimagedecoder is the Android picture backend: the NDK's
// AImageDecoder for decoding and AndroidBitmap_compress for encoding,
// both in libjnigraphics.so from Android 11 (API 30). The library is
// opened with dlopen at run time, so a program built for API 28 runs on
// Android 9 and 10, where the backend reads nothing and the Go backend
// serves. AImageDecoder applies a picture's EXIF orientation itself and
// reports the upright size; the backend asks it for premultiplied RGBA
// in sRGB at the size the request allows.
package aimagedecoder

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"

	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// Name is the backend's name.
const Name = "aimagedecoder"

var (
	createFromBuffer       func(buffer unsafe.Pointer, length uintptr, out *uintptr) int32
	createFromFd           func(fd int32, out *uintptr) int32
	deleteDecoder          func(decoder uintptr)
	getHeaderInfo          func(decoder uintptr) uintptr
	headerWidth            func(info uintptr) int32
	headerHeight           func(info uintptr) int32
	setAndroidBitmapFormat func(decoder uintptr, format int32) int32
	setUnpremultiplied     func(decoder uintptr, required bool) int32
	setDataSpace           func(decoder uintptr, dataspace int32) int32
	setTargetSize          func(decoder uintptr, width, height int32) int32
	getMinimumStride       func(decoder uintptr) uintptr
	decodeImage            func(decoder uintptr, pixels unsafe.Pointer, stride, size uintptr) int32
	androidBitmapCompress  func(info *bitmapInfo, dataspace int32, pixels unsafe.Pointer, format, quality int32, userContext, fn uintptr) int32

	// Animation, from Android 12 (API 31).
	isAnimated        func(decoder uintptr) bool
	getRepeatCount    func(decoder uintptr) int32
	advanceFrame      func(decoder uintptr) int32
	rewind            func(decoder uintptr) int32
	frameInfoCreate   func() uintptr
	frameInfoDelete   func(info uintptr)
	getFrameInfo      func(decoder, info uintptr) int32
	frameInfoDuration func(info uintptr) int64
)

const (
	formatRGBA8888 = 1         // ANDROID_BITMAP_FORMAT_RGBA_8888
	dataSpaceSRGB  = 142671872 // ADATASPACE_SRGB
	compressJPEG   = 0         // ANDROID_BITMAP_COMPRESS_FORMAT_JPEG
	compressPNG    = 1         // ANDROID_BITMAP_COMPRESS_FORMAT_PNG
	flagsPremul    = 0         // ANDROID_BITMAP_FLAGS_ALPHA_PREMUL
	flagsOpaque    = 1         // ANDROID_BITMAP_FLAGS_ALPHA_OPAQUE
	decoderSuccess = 0         // ANDROID_IMAGE_DECODER_SUCCESS
	bitmapSuccess  = 0         // ANDROID_BITMAP_RESULT_SUCCESS
)

// bitmapInfo is AndroidBitmapInfo.
type bitmapInfo struct {
	width, height, stride uint32
	format                int32
	flags                 uint32
}

var load = sync.OnceValue(func() error {
	h, err := purego.Dlopen("libjnigraphics.so", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return fmt.Errorf("aimagedecoder: %w", err)
	}
	var missing error
	fn := func(fptr any, name string) {
		addr, err := purego.Dlsym(h, name)
		if err != nil {
			missing = fmt.Errorf("aimagedecoder: libjnigraphics.so lacks %s (Android 11, API 30, or later is needed)", name)
			return
		}
		purego.RegisterFunc(fptr, addr)
	}
	fn(&createFromBuffer, "AImageDecoder_createFromBuffer")
	fn(&createFromFd, "AImageDecoder_createFromFd")
	fn(&deleteDecoder, "AImageDecoder_delete")
	fn(&getHeaderInfo, "AImageDecoder_getHeaderInfo")
	fn(&headerWidth, "AImageDecoderHeaderInfo_getWidth")
	fn(&headerHeight, "AImageDecoderHeaderInfo_getHeight")
	fn(&setAndroidBitmapFormat, "AImageDecoder_setAndroidBitmapFormat")
	fn(&setUnpremultiplied, "AImageDecoder_setUnpremultipliedRequired")
	fn(&setDataSpace, "AImageDecoder_setDataSpace")
	fn(&setTargetSize, "AImageDecoder_setTargetSize")
	fn(&getMinimumStride, "AImageDecoder_getMinimumStride")
	fn(&decodeImage, "AImageDecoder_decodeImage")
	fn(&androidBitmapCompress, "AndroidBitmap_compress")
	if missing != nil {
		return missing
	}
	animates = true
	optional := func(fptr any, name string) {
		if addr, err := purego.Dlsym(h, name); err == nil {
			purego.RegisterFunc(fptr, addr)
		} else {
			animates = false
		}
	}
	optional(&isAnimated, "AImageDecoder_isAnimated")
	optional(&getRepeatCount, "AImageDecoder_getRepeatCount")
	optional(&advanceFrame, "AImageDecoder_advanceFrame")
	optional(&rewind, "AImageDecoder_rewind")
	optional(&frameInfoCreate, "AImageDecoderFrameInfo_create")
	optional(&frameInfoDelete, "AImageDecoderFrameInfo_delete")
	optional(&getFrameInfo, "AImageDecoder_getFrameInfo")
	optional(&frameInfoDuration, "AImageDecoderFrameInfo_getDuration")
	return nil
})

// animates is whether libjnigraphics.so has the animation functions.
var animates bool

// readable are the formats AImageDecoder reads on every Android release
// that has it. AVIF (Android 12) is left to the Go backend: whether
// AImageDecoder takes it is not documented.
var readable = map[string]bool{
	core.JPEG: true, core.PNG: true, core.GIF: true, core.WebP: true, core.BMP: true,
	core.HEIC: true, core.HEIF: true, "image/vnd.microsoft.icon": true, "image/vnd.wap.wbmp": true,
	"image/x-adobe-dng": true,
}

// Backend is the AImageDecoder backend.
type Backend struct{}

// Name implements core.Backend.
func (Backend) Name() string { return Name }

var info = core.Info{Name: Name}

// Reads implements core.Backend.
func (Backend) Reads(mime string) (core.Info, bool) {
	return info, load() == nil && (mime == "" || readable[mime])
}

// Writes implements core.Backend.
func (Backend) Writes(mime string) (core.Info, bool) {
	return info, load() == nil && (mime == core.JPEG || mime == core.PNG)
}

func decoderError(op string, code int32) error {
	names := map[int32]string{-1: "incomplete", -2: "error", -3: "invalid conversion", -4: "invalid scale",
		-5: "bad parameter", -6: "invalid input", -7: "seek error", -8: "internal error", -9: "unsupported format"}
	err := fmt.Errorf("aimagedecoder: %s: %s (%d)", op, names[code], code)
	if code == -6 || code == -9 {
		return fmt.Errorf("%w: %w", err, image.ErrFormat)
	}
	return err
}

// withDecoder runs fn with a decoder of src and its upright size.
func withDecoder(src *core.Source, fn func(decoder uintptr, w, h int) error) error {
	decoder, w, h, free, err := openDecoder(src)
	if err != nil {
		return err
	}
	defer free()
	return fn(decoder, w, h)
}

// openDecoder returns a decoder of src, its upright size, and the
// function that deletes it and frees what it reads.
func openDecoder(src *core.Source) (decoder uintptr, w, h int, free func(), err error) {
	if err := load(); err != nil {
		return 0, 0, 0, nil, err
	}
	var code int32
	if src.Path != "" {
		// The decoder reads the descriptor; it stays ours to close.
		f, err := os.Open(src.Path)
		if err != nil {
			return 0, 0, 0, nil, err
		}
		code = createFromFd(int32(f.Fd()), &decoder)
		free = func() { f.Close() }
	} else {
		data, _ := src.Bytes()
		if len(data) == 0 {
			return 0, 0, 0, nil, fmt.Errorf("aimagedecoder: no data: %w", image.ErrFormat)
		}
		// The decoder reads the buffer until it is deleted.
		pin := new(runtime.Pinner)
		pin.Pin(&data[0])
		code = createFromBuffer(unsafe.Pointer(&data[0]), uintptr(len(data)), &decoder)
		free = pin.Unpin
	}
	if code != decoderSuccess || decoder == 0 {
		free()
		return 0, 0, 0, nil, decoderError("open the picture", code)
	}
	release := free
	free = func() {
		deleteDecoder(decoder)
		release()
	}
	header := getHeaderInfo(decoder)
	w, h = int(headerWidth(header)), int(headerHeight(header))
	if w <= 0 || h <= 0 {
		free()
		return 0, 0, 0, nil, fmt.Errorf("aimagedecoder: the picture has no pixels: %w", image.ErrFormat)
	}
	return decoder, w, h, free, nil
}

// configure asks decoder for premultiplied sRGB RGBA of a w x h picture
// at the size r allows, and returns that size.
func configure(decoder uintptr, w, h int, r core.Request) (tw, th int, err error) {
	if code := setAndroidBitmapFormat(decoder, formatRGBA8888); code != decoderSuccess {
		return 0, 0, decoderError("choose RGBA", code)
	}
	if code := setUnpremultiplied(decoder, false); code != decoderSuccess {
		return 0, 0, decoderError("choose premultiplied alpha", code)
	}
	if code := setDataSpace(decoder, dataSpaceSRGB); code != decoderSuccess {
		return 0, 0, decoderError("choose sRGB", code)
	}
	tw, th = r.Size(w, h)
	if tw != w || th != h {
		if code := setTargetSize(decoder, int32(tw), int32(th)); code != decoderSuccess {
			return 0, 0, decoderError("scale", code)
		}
	}
	return tw, th, nil
}

// Probe implements core.Backend.
func (Backend) Probe(ctx context.Context, src *core.Source) (w, h int, err error) {
	err = withDecoder(src, func(_ uintptr, dw, dh int) error {
		w, h = dw, dh
		return nil
	})
	return w, h, err
}

// Decode implements core.Backend.
func (Backend) Decode(ctx context.Context, src *core.Source, r core.Request) (out *image.RGBA, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	err = withDecoder(src, func(decoder uintptr, w, h int) error {
		if err := r.Check(w, h); err != nil {
			return err
		}
		tw, th, err := configure(decoder, w, h, r)
		if err != nil {
			return err
		}
		img := image.NewRGBA(image.Rect(0, 0, tw, th))
		stride := max(int(getMinimumStride(decoder)), img.Stride)
		buf := img.Pix
		if stride != img.Stride {
			buf = make([]byte, stride*th)
		}
		var pin runtime.Pinner
		pin.Pin(&buf[0])
		defer pin.Unpin()
		if code := decodeImage(decoder, unsafe.Pointer(&buf[0]), uintptr(stride), uintptr(len(buf))); code != decoderSuccess {
			return decoderError("decode", code)
		}
		if stride != img.Stride {
			for y := range th {
				copy(img.Pix[y*img.Stride:(y+1)*img.Stride], buf[y*stride:])
			}
		}
		out = img
		return nil
	})
	return out, err
}

// writes collects what AndroidBitmap_compress writes, by the handle each
// call passes as its user context.
var writes struct {
	sync.Mutex
	once     sync.Once
	callback uintptr
	next     uintptr
	bufs     map[uintptr]*[]byte
}

func write(handle, data, size uintptr) uintptr {
	writes.Lock()
	buf := writes.bufs[handle]
	writes.Unlock()
	if buf == nil {
		return 0
	}
	*buf = append(*buf, unsafe.Slice((*byte)(unsafe.Add(nil, data)), size)...)
	return 1
}

// Encode implements core.Backend.
func (Backend) Encode(ctx context.Context, img *image.RGBA, mime string, quality int) ([]byte, error) {
	if err := load(); err != nil {
		return nil, err
	}
	format := int32(compressJPEG)
	switch mime {
	case core.JPEG:
	case core.PNG:
		format = compressPNG
	default:
		return nil, fmt.Errorf("aimagedecoder: cannot write %s", mime)
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	pix := core.Packed(img)
	bi := bitmapInfo{width: uint32(w), height: uint32(h), stride: uint32(4 * w), format: formatRGBA8888, flags: flagsPremul}
	if img.Opaque() {
		bi.flags = flagsOpaque
	}
	writes.once.Do(func() {
		writes.callback = purego.NewCallback(write)
		writes.bufs = map[uintptr]*[]byte{}
	})
	var out []byte
	writes.Lock()
	writes.next++
	handle := writes.next
	writes.bufs[handle] = &out
	writes.Unlock()
	defer func() {
		writes.Lock()
		delete(writes.bufs, handle)
		writes.Unlock()
	}()
	var pin runtime.Pinner
	pin.Pin(&pix[0])
	defer pin.Unpin()
	if code := androidBitmapCompress(&bi, dataSpaceSRGB, unsafe.Pointer(&pix[0]), format, int32(quality), handle, writes.callback); code != bitmapSuccess {
		return nil, fmt.Errorf("aimagedecoder: AndroidBitmap_compress failed (%d)", code)
	}
	if len(out) == 0 {
		return nil, errors.New("aimagedecoder: the encoder wrote nothing")
	}
	return out, nil
}
