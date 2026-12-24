//go:build linux && !android

// Package glycin is the Linux picture backend: GNOME's image loading
// library, libglycin-2, which decodes each format in a sandboxed loader
// process of its own and hands the pixels back in shared memory. The
// library is opened at run time by its soname, so the dynamic linker's
// search (LD_LIBRARY_PATH included) finds it where GTK's libraries are;
// its loaders are found apart from it, through XDG_DATA_DIRS, and the
// backend reads only the formats they list. Without the library or
// loaders it reads nothing.
//
// The bindings follow nsgo's internal/platform/linux/glycin.go
// (Apache-2.0, see NOTICE).
package glycin

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"

	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// Name is the backend's name.
const Name = "glycin"

var (
	glyLoaderNew                  func(file uintptr) uintptr
	glyLoaderNewForBytes          func(bytes uintptr) uintptr
	glyLoaderSetAcceptedFormats   func(loader uintptr, formats uint32)
	glyLoaderSetApplyTransforms   func(loader uintptr, apply bool)
	glyLoaderSetColorConvertICC   func(loader uintptr, convert bool) // since glycin 2.2
	glyLoaderLoad                 func(loader uintptr, err *uintptr) uintptr
	glyLoaderGetMimeTypesAsync    func(cancellable, callback, data uintptr)
	glyLoaderGetMimeTypesFinish   func(res uintptr, err *uintptr) uintptr
	glyImageGetWidth              func(image uintptr) uint32
	glyImageGetHeight             func(image uintptr) uint32
	glyImageGetSpecificFrame      func(image, request uintptr, err *uintptr) uintptr
	glyFrameRequestNew            func() uintptr
	glyFrameRequestSetScale       func(request uintptr, width, height uint32)
	glyFrameRequestSetLoop        func(request uintptr, loop bool) // since glycin 2.0.1
	glyFrameGetDelay              func(frame uintptr) int64
	glyLoaderErrorQuark           func() uint32
	glyFrameGetWidth              func(frame uintptr) uint32
	glyFrameGetHeight             func(frame uintptr) uint32
	glyFrameGetStride             func(frame uintptr) uint32
	glyFrameGetMemoryFormat       func(frame uintptr) int32
	glyFrameGetBufBytes           func(frame uintptr) uintptr
	glyCreatorNew                 func(mime string, err *uintptr) uintptr
	glyCreatorAddFrameWithStride  func(creator uintptr, width, height, stride uint32, format int32, texture uintptr, err *uintptr) uintptr
	glyCreatorSetEncodingQuality  func(creator uintptr, quality uint8) bool
	glyCreatorCreate              func(creator uintptr, err *uintptr) uintptr
	glyEncodedImageGetData        func(encoded uintptr) uintptr
	gBytesNew                     func(data unsafe.Pointer, size uintptr) uintptr
	gBytesUnref                   func(bytes uintptr)
	gBytesGetData                 func(bytes uintptr, size *uintptr) uintptr
	gErrorFree                    func(err uintptr)
	gStrfreev                     func(strv uintptr)
	gMainContextNew               func() uintptr
	gMainContextUnref             func(ctx uintptr)
	gMainContextPushThreadDefault func(ctx uintptr)
	gMainContextPopThreadDefault  func(ctx uintptr)
	gMainContextIteration         func(ctx uintptr, mayBlock bool) bool
	gObjectUnref                  func(object uintptr)
	gFileNewForPath               func(path string) uintptr
)

// GlyMemoryFormat values and their GlyMemoryFormatSelection bits.
const (
	memoryRGBAPremultiplied          = 2
	memoryRGBAPremultipliedSelection = 1 << memoryRGBAPremultiplied
	memoryRGBA                       = 5
	memoryRGB                        = 7
)

// state is what loading the library found: the media types its loaders
// read, or why it is off.
var state = sync.OnceValues(func() (map[string]bool, error) {
	if err := bind(); err != nil {
		return nil, err
	}
	mimes := listMimeTypes()
	if len(mimes) == 0 {
		return nil, errors.New("glycin: no loaders found (they are looked up through XDG_DATA_DIRS)")
	}
	return mimes, nil
})

// bind opens the libraries and binds every function, or says what is
// missing.
func bind() (err error) {
	open := func(names ...string) (uintptr, error) {
		var last error
		for _, n := range names {
			h, err := purego.Dlopen(n, purego.RTLD_NOW|purego.RTLD_GLOBAL)
			if err == nil {
				return h, nil
			}
			last = err
		}
		return 0, fmt.Errorf("glycin: %w", last)
	}
	lib, err := open("libglycin-2.so.0", "libglycin-2.so")
	if err != nil {
		return err
	}
	glib, err := open("libglib-2.0.so.0")
	if err != nil {
		return err
	}
	gobject, err := open("libgobject-2.0.so.0")
	if err != nil {
		return err
	}
	gio, err := open("libgio-2.0.so.0")
	if err != nil {
		return err
	}
	var missing []string
	fn := func(h uintptr, fptr any, name string) {
		addr, err := purego.Dlsym(h, name)
		if err != nil {
			missing = append(missing, name)
			return
		}
		purego.RegisterFunc(fptr, addr)
	}
	fn(lib, &glyLoaderNew, "gly_loader_new")
	fn(lib, &glyLoaderNewForBytes, "gly_loader_new_for_bytes")
	fn(lib, &glyLoaderSetAcceptedFormats, "gly_loader_set_accepted_memory_formats")
	fn(lib, &glyLoaderSetApplyTransforms, "gly_loader_set_apply_transformations")
	fn(lib, &glyLoaderLoad, "gly_loader_load")
	fn(lib, &glyLoaderGetMimeTypesAsync, "gly_loader_get_mime_types_async")
	fn(lib, &glyLoaderGetMimeTypesFinish, "gly_loader_get_mime_types_finish")
	fn(lib, &glyImageGetWidth, "gly_image_get_width")
	fn(lib, &glyImageGetHeight, "gly_image_get_height")
	fn(lib, &glyImageGetSpecificFrame, "gly_image_get_specific_frame")
	fn(lib, &glyFrameRequestNew, "gly_frame_request_new")
	fn(lib, &glyFrameRequestSetScale, "gly_frame_request_set_scale")
	fn(lib, &glyFrameGetWidth, "gly_frame_get_width")
	fn(lib, &glyFrameGetHeight, "gly_frame_get_height")
	fn(lib, &glyFrameGetStride, "gly_frame_get_stride")
	fn(lib, &glyFrameGetMemoryFormat, "gly_frame_get_memory_format")
	fn(lib, &glyFrameGetBufBytes, "gly_frame_get_buf_bytes")
	fn(lib, &glyCreatorNew, "gly_creator_new")
	fn(lib, &glyCreatorAddFrameWithStride, "gly_creator_add_frame_with_stride")
	fn(lib, &glyCreatorSetEncodingQuality, "gly_creator_set_encoding_quality")
	fn(lib, &glyCreatorCreate, "gly_creator_create")
	fn(lib, &glyEncodedImageGetData, "gly_encoded_image_get_data")
	fn(glib, &gBytesNew, "g_bytes_new")
	fn(glib, &gBytesUnref, "g_bytes_unref")
	fn(glib, &gBytesGetData, "g_bytes_get_data")
	fn(glib, &gErrorFree, "g_error_free")
	fn(glib, &gStrfreev, "g_strfreev")
	fn(glib, &gMainContextNew, "g_main_context_new")
	fn(glib, &gMainContextUnref, "g_main_context_unref")
	fn(glib, &gMainContextPushThreadDefault, "g_main_context_push_thread_default")
	fn(glib, &gMainContextPopThreadDefault, "g_main_context_pop_thread_default")
	fn(glib, &gMainContextIteration, "g_main_context_iteration")
	fn(gobject, &gObjectUnref, "g_object_unref")
	fn(gio, &gFileNewForPath, "g_file_new_for_path")
	if len(missing) > 0 {
		return errors.New("glycin: libglycin-2 lacks " + strings.Join(missing, ", "))
	}
	optional := func(fptr any, name string) {
		if addr, err := purego.Dlsym(lib, name); err == nil {
			purego.RegisterFunc(fptr, addr)
		}
	}
	optional(&glyLoaderSetColorConvertICC, "gly_loader_set_color_convert_icc_srgb")
	optional(&glyFrameRequestSetLoop, "gly_frame_request_set_loop_animation")
	optional(&glyFrameGetDelay, "gly_frame_get_delay")
	optional(&glyLoaderErrorQuark, "gly_loader_error_quark")
	return nil
}

// mimeTypesCall holds the callback of gly_loader_get_mime_types_async and
// what it gave. listMimeTypes reads it on the thread that iterates the
// context the callback runs on.
var mimeTypesCall struct {
	once sync.Once
	fn   uintptr
	done bool
	strv uintptr
}

func mimeTypesReady(_, res, _ uintptr) {
	var gerr uintptr
	mimeTypesCall.strv = glyLoaderGetMimeTypesFinish(res, &gerr)
	if gerr != 0 {
		gErrorFree(gerr)
	}
	mimeTypesCall.done = true
}

// listMimeTypes returns the formats glycin's loaders read. It asks
// asynchronously and waits on a main context of its own, pushed as this
// thread's default: gly_loader_get_mime_types blocks on GLib's global
// default context instead, which a GTK program iterates on its own
// thread, where glib-rs aborts the process for a value accessed from
// another thread.
func listMimeTypes() map[string]bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ctx := gMainContextNew()
	defer gMainContextUnref(ctx)
	gMainContextPushThreadDefault(ctx)
	defer gMainContextPopThreadDefault(ctx)
	mimeTypesCall.once.Do(func() { mimeTypesCall.fn = purego.NewCallback(mimeTypesReady) })
	mimeTypesCall.done, mimeTypesCall.strv = false, 0
	glyLoaderGetMimeTypesAsync(0, mimeTypesCall.fn, 0)
	for !mimeTypesCall.done {
		gMainContextIteration(ctx, true)
	}
	mimes := map[string]bool{}
	if strv := mimeTypesCall.strv; strv != 0 {
		for p := strv; ; p += unsafe.Sizeof(uintptr(0)) {
			s := *(*uintptr)(cPointer(p))
			if s == 0 {
				break
			}
			mimes[core.Canonical(goString(s))] = true
		}
		gStrfreev(strv)
	}
	return mimes
}

// cPointer turns an address C returned into a pointer.
func cPointer(p uintptr) unsafe.Pointer { return unsafe.Add(nil, p) }

func goString(p uintptr) string {
	if p == 0 {
		return ""
	}
	n := 0
	for *(*byte)(cPointer(p + uintptr(n))) != 0 {
		n++
	}
	return string(unsafe.Slice((*byte)(cPointer(p)), n))
}

// gErrorFields is the layout of a GError.
type gErrorFields struct {
	domain  uint32
	code    int32
	message uintptr
}

// gError returns the GError err as a Go error and frees it.
func gError(op string, err uintptr) error {
	if err == 0 {
		return fmt.Errorf("glycin: %s failed", op)
	}
	ge := (*gErrorFields)(cPointer(err))
	e := fmt.Errorf("glycin: %s: %s", op, goString(ge.message))
	gErrorFree(err)
	return e
}

// Backend is the glycin backend.
type Backend struct{}

// Name implements core.Backend.
func (Backend) Name() string { return Name }

var info = core.Info{Name: Name}

// Reads implements core.Backend.
func (Backend) Reads(mime string) (core.Info, bool) {
	mimes, err := state()
	if err != nil {
		return core.Info{}, false
	}
	return info, mime == "" || mimes[mime]
}

// Writes implements core.Backend: glycin writes the formats one of its
// loaders has an editor that creates them for.
func (Backend) Writes(mime string) (core.Info, bool) {
	if _, err := state(); err != nil || (mime != core.JPEG && mime != core.PNG) {
		return core.Info{}, false
	}
	return info, creates(mime)
}

var creatable sync.Map // media type -> bool

func creates(mime string) bool {
	if v, ok := creatable.Load(mime); ok {
		return v.(bool)
	}
	var gerr uintptr
	c := glyCreatorNew(mime, &gerr)
	if c != 0 {
		gObjectUnref(c)
	} else if gerr != 0 {
		gErrorFree(gerr)
	}
	creatable.Store(mime, c != 0)
	return c != 0
}

// loader returns a loader for src that hands out upright premultiplied
// RGBA in sRGB, and the function that frees it.
func loader(src *core.Source) (uintptr, func(), error) {
	if _, err := state(); err != nil {
		return 0, nil, err
	}
	var l uintptr
	free := func() {}
	if src.Path != "" {
		file := gFileNewForPath(src.Path)
		if file == 0 {
			return 0, nil, errors.New("glycin: cannot open the file")
		}
		defer gObjectUnref(file)
		l = glyLoaderNew(file)
	} else {
		data, _ := src.Bytes()
		if len(data) == 0 {
			return 0, nil, fmt.Errorf("glycin: no data: %w", image.ErrFormat)
		}
		// g_bytes_new copies the data, which the loader process reads
		// from GLib's memory.
		in := gBytesNew(unsafe.Pointer(&data[0]), uintptr(len(data)))
		defer gBytesUnref(in)
		l = glyLoaderNewForBytes(in)
	}
	if l == 0 {
		return 0, nil, errors.New("glycin: cannot make a loader")
	}
	free = func() { gObjectUnref(l) }
	glyLoaderSetAcceptedFormats(l, memoryRGBAPremultipliedSelection)
	glyLoaderSetApplyTransforms(l, true)
	if glyLoaderSetColorConvertICC != nil {
		glyLoaderSetColorConvertICC(l, true)
	}
	return l, free, nil
}

// load opens src and reads its header in a loader process.
func load(ctx context.Context, src *core.Source) (img uintptr, free func(), err error) {
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	l, freeLoader, err := loader(src)
	if err != nil {
		return 0, nil, err
	}
	defer freeLoader()
	var gerr uintptr
	img = glyLoaderLoad(l, &gerr)
	if img == 0 {
		return 0, nil, gError("load", gerr)
	}
	return img, func() { gObjectUnref(img) }, nil
}

// Probe implements core.Backend.
func (Backend) Probe(ctx context.Context, src *core.Source) (int, int, error) {
	img, free, err := load(ctx, src)
	if err != nil {
		return 0, 0, err
	}
	defer free()
	w, h := int(glyImageGetWidth(img)), int(glyImageGetHeight(img))
	if w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("glycin: the picture has no pixels: %w", image.ErrFormat)
	}
	return w, h, nil
}

// Decode implements core.Backend. The loader process decodes the whole
// frame (loaders other than SVG's ignore a requested size) into shared
// memory; only the copy into Go's heap is bounded here.
func (Backend) Decode(ctx context.Context, src *core.Source, r core.Request) (*image.RGBA, error) {
	img, free, err := load(ctx, src)
	if err != nil {
		return nil, err
	}
	defer free()
	w, h := int(glyImageGetWidth(img)), int(glyImageGetHeight(img))
	if err := r.Check(w, h); err != nil {
		return nil, err
	}
	req := glyFrameRequestNew()
	defer gObjectUnref(req)
	if tw, th := r.Size(w, h); tw != w || th != h {
		glyFrameRequestSetScale(req, uint32(tw), uint32(th))
	}
	var gerr uintptr
	frame := glyImageGetSpecificFrame(img, req, &gerr)
	if frame == 0 {
		return nil, gError("decode", gerr)
	}
	defer gObjectUnref(frame)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pix, fw, fh, stride, err := framePixels(frame, r)
	if err != nil {
		return nil, err
	}
	out := image.NewRGBA(image.Rect(0, 0, fw, fh))
	copyRows(out, pix, stride)
	return out, nil
}

// framePixels returns the premultiplied RGBA pixels of frame, which it
// holds, after checking its size against r.
func framePixels(frame uintptr, r core.Request) (pix []byte, w, h, stride int, err error) {
	if f := glyFrameGetMemoryFormat(frame); f != memoryRGBAPremultiplied {
		return nil, 0, 0, 0, fmt.Errorf("glycin: the frame has memory format %d", f)
	}
	w, h, stride = int(glyFrameGetWidth(frame)), int(glyFrameGetHeight(frame)), int(glyFrameGetStride(frame))
	if err := r.Check(w, h); err != nil {
		return nil, 0, 0, 0, err
	}
	buf := glyFrameGetBufBytes(frame)
	var n uintptr
	var data uintptr
	if buf != 0 {
		data = gBytesGetData(buf, &n)
	}
	if data == 0 || stride < 4*w || uint64(n) < uint64(stride)*uint64(h-1)+uint64(4*w) {
		return nil, 0, 0, 0, errors.New("glycin: the frame is short")
	}
	return unsafe.Slice((*byte)(cPointer(data)), n), w, h, stride, nil
}

// copyRows copies rows of stride bytes from pix into dst.
func copyRows(dst *image.RGBA, pix []byte, stride int) {
	w := dst.Rect.Dx()
	for y := range dst.Rect.Dy() {
		copy(dst.Pix[y*dst.Stride:y*dst.Stride+4*w], pix[y*stride:])
	}
}

// Encode implements core.Backend. JPEG takes RGB, which is img's colour
// over black; PNG takes straight alpha.
func (Backend) Encode(ctx context.Context, img *image.RGBA, mime string, quality int) ([]byte, error) {
	if _, err := state(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	var pix []byte
	var format int32
	stride := 4 * w
	switch {
	case mime == core.JPEG || (mime == core.PNG && img.Opaque()):
		format, stride = memoryRGB, 3*w
		pix = make([]byte, 3*w*h)
		for y := range h {
			row := img.Pix[img.PixOffset(img.Rect.Min.X, img.Rect.Min.Y+y):]
			for x := range w {
				copy(pix[3*(y*w+x):3*(y*w+x)+3], row[4*x:4*x+3])
			}
		}
	case mime == core.PNG:
		format, pix = memoryRGBA, core.Unpremultiplied(img)
	default:
		return nil, fmt.Errorf("glycin: cannot write %s", mime)
	}
	var gerr uintptr
	creator := glyCreatorNew(mime, &gerr)
	if creator == 0 {
		return nil, gError("create a "+mime+" encoder", gerr)
	}
	defer gObjectUnref(creator)
	texture := gBytesNew(unsafe.Pointer(&pix[0]), uintptr(len(pix)))
	defer gBytesUnref(texture)
	frame := glyCreatorAddFrameWithStride(creator, uint32(w), uint32(h), uint32(stride), format, texture, &gerr)
	if frame == 0 {
		return nil, gError("add a frame", gerr)
	}
	gObjectUnref(frame)
	if mime == core.JPEG {
		glyCreatorSetEncodingQuality(creator, uint8(quality))
	}
	encoded := glyCreatorCreate(creator, &gerr)
	if encoded == 0 {
		return nil, gError("encode", gerr)
	}
	defer gObjectUnref(encoded)
	out := glyEncodedImageGetData(encoded)
	if out == 0 {
		return nil, errors.New("glycin: the encoder returned no data")
	}
	defer gBytesUnref(out)
	var n uintptr
	data := gBytesGetData(out, &n)
	if data == 0 || n == 0 {
		return nil, errors.New("glycin: the encoder returned no data")
	}
	return append([]byte(nil), unsafe.Slice((*byte)(cPointer(data)), n)...), nil
}
