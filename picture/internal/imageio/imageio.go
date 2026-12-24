//go:build darwin

// Package imageio is the macOS and iOS picture backend: ImageIO, through
// purego. A CGImageSource's thumbnail, asked for always and with its
// transform, is the upright picture, which ImageIO decodes no larger than
// the size asked for (a JPEG at a reduced scale); drawing it into an sRGB
// bitmap context converts its colours. CGImageDestination encodes.
//
// The decoding follows nsgo's internal/platform/apple/image.go
// (Apache-2.0, see NOTICE).
package imageio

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
const Name = "imageio"

type cgRect struct{ X, Y, W, H float64 }

var (
	cfRelease                    func(cf uintptr)
	cfDataCreate                 func(alloc uintptr, bytes *byte, length int) uintptr
	cfDataCreateMutable          func(alloc uintptr, capacity int) uintptr
	cfDataGetLength              func(data uintptr) int
	cfDataGetBytePtr             func(data uintptr) uintptr
	cfDictionaryCreate           func(alloc uintptr, keys, values *uintptr, n int, keyCB, valueCB uintptr) uintptr
	cfDictionaryGetValue         func(dict, key uintptr) uintptr
	cfNumberCreate               func(alloc uintptr, kind int, value unsafe.Pointer) uintptr
	cfNumberGetValue             func(num uintptr, kind int, value unsafe.Pointer) bool
	cfStringCreateWithCString    func(alloc uintptr, s string, encoding uint32) uintptr
	cfStringGetCString           func(str uintptr, buf *byte, size int, encoding uint32) bool
	cfArrayGetCount              func(array uintptr) int
	cfArrayGetValueAtIndex       func(array uintptr, i int) uintptr
	cfURLCreateFromFileSystemRep func(alloc uintptr, path string, length int, isDirectory bool) uintptr

	cgImageGetWidth                func(img uintptr) uintptr
	cgImageGetHeight               func(img uintptr) uintptr
	cgColorSpaceCreateWithName     func(name uintptr) uintptr
	cgBitmapContextCreate          func(data unsafe.Pointer, w, h, bitsPerComponent, bytesPerRow uintptr, space uintptr, info uint32) uintptr
	cgContextDrawImage             func(ctx uintptr, rect cgRect, img uintptr)
	cgImageCreate                  func(w, h, bitsPerComponent, bitsPerPixel, bytesPerRow uintptr, space uintptr, info uint32, provider, decode uintptr, interpolate bool, intent int32) uintptr
	cgDataProviderCreateWithCFData func(data uintptr) uintptr

	cgImageSourceCreateWithData        func(data, options uintptr) uintptr
	cgImageSourceCreateWithURL         func(url, options uintptr) uintptr
	cgImageSourceCopyPropertiesAtIndex func(src uintptr, i int, options uintptr) uintptr
	cgImageSourceCreateThumbnail       func(src uintptr, i int, options uintptr) uintptr
	cgImageSourceCopyTypeIdentifiers   func() uintptr
	cgImageSourceGetCount              func(src uintptr) uintptr
	cgImageDestinationCreateWithData   func(data, uti uintptr, count int, options uintptr) uintptr
	cgImageDestinationAddImage         func(dest, img, properties uintptr)
	cgImageDestinationFinalize         func(dest uintptr) bool

	kCFBooleanTrue, kCFBooleanFalse, kCFTypeDictionaryKeyCallBacks, kCFTypeDictionaryValueCallBacks uintptr
	kCGColorSpaceSRGB                                                                               uintptr
	keyWidth, keyHeight, keyOrientation                                                             uintptr
	keyAlways, keyTransform, keyMaxPixelSize, keyCacheNow, keyQuality                               uintptr
	keyShouldCache                                                                                  uintptr
	// The frame properties of animations, by format; the WebP ones are 0
	// before macOS 11 and iOS 14.
	keyGIF, keyGIFDelay, keyGIFUnclampedDelay    uintptr
	keyPNG, keyAPNGDelay, keyAPNGUnclampedDelay  uintptr
	keyWebP, keyWebPDelay, keyWebPUnclampedDelay uintptr

	srgb uintptr
)

const (
	utf8                     = 0x08000100 // kCFStringEncodingUTF8
	numberFloat64            = 6          // kCFNumberFloat64Type
	premultipliedRGBA uint32 = 1          // kCGImageAlphaPremultipliedLast, bytes in RGBA order
)

var load = sync.OnceValue(func() error {
	var missing []string
	open := func(path string) uintptr {
		h, err := purego.Dlopen(path, purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			missing = append(missing, path)
		}
		return h
	}
	cf := open("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
	cg := open("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics")
	io := open("/System/Library/Frameworks/ImageIO.framework/ImageIO")
	if len(missing) > 0 {
		return errors.New("imageio: cannot open " + strings.Join(missing, ", "))
	}
	fn := func(h uintptr, fptr any, name string) {
		addr, err := purego.Dlsym(h, name)
		if err != nil {
			missing = append(missing, name)
			return
		}
		purego.RegisterFunc(fptr, addr)
	}
	// value reads a constant such as a CFStringRef; addr takes the
	// address of a structure such as the dictionary callbacks.
	value := func(h uintptr, dst *uintptr, name string) {
		addr, err := purego.Dlsym(h, name)
		if err != nil {
			missing = append(missing, name)
			return
		}
		*dst = *(*uintptr)(unsafe.Add(nil, addr))
	}
	addr := func(h uintptr, dst *uintptr, name string) {
		a, err := purego.Dlsym(h, name)
		if err != nil {
			missing = append(missing, name)
			return
		}
		*dst = a
	}
	fn(cf, &cfRelease, "CFRelease")
	fn(cf, &cfDataCreate, "CFDataCreate")
	fn(cf, &cfDataCreateMutable, "CFDataCreateMutable")
	fn(cf, &cfDataGetLength, "CFDataGetLength")
	fn(cf, &cfDataGetBytePtr, "CFDataGetBytePtr")
	fn(cf, &cfDictionaryCreate, "CFDictionaryCreate")
	fn(cf, &cfDictionaryGetValue, "CFDictionaryGetValue")
	fn(cf, &cfNumberCreate, "CFNumberCreate")
	fn(cf, &cfNumberGetValue, "CFNumberGetValue")
	fn(cf, &cfStringCreateWithCString, "CFStringCreateWithCString")
	fn(cf, &cfStringGetCString, "CFStringGetCString")
	fn(cf, &cfArrayGetCount, "CFArrayGetCount")
	fn(cf, &cfArrayGetValueAtIndex, "CFArrayGetValueAtIndex")
	fn(cf, &cfURLCreateFromFileSystemRep, "CFURLCreateFromFileSystemRepresentation")
	value(cf, &kCFBooleanTrue, "kCFBooleanTrue")
	value(cf, &kCFBooleanFalse, "kCFBooleanFalse")
	addr(cf, &kCFTypeDictionaryKeyCallBacks, "kCFTypeDictionaryKeyCallBacks")
	addr(cf, &kCFTypeDictionaryValueCallBacks, "kCFTypeDictionaryValueCallBacks")
	fn(cg, &cgImageGetWidth, "CGImageGetWidth")
	fn(cg, &cgImageGetHeight, "CGImageGetHeight")
	fn(cg, &cgColorSpaceCreateWithName, "CGColorSpaceCreateWithName")
	fn(cg, &cgBitmapContextCreate, "CGBitmapContextCreate")
	fn(cg, &cgContextDrawImage, "CGContextDrawImage")
	fn(cg, &cgImageCreate, "CGImageCreate")
	fn(cg, &cgDataProviderCreateWithCFData, "CGDataProviderCreateWithCFData")
	value(cg, &kCGColorSpaceSRGB, "kCGColorSpaceSRGB")
	fn(io, &cgImageSourceCreateWithData, "CGImageSourceCreateWithData")
	fn(io, &cgImageSourceCreateWithURL, "CGImageSourceCreateWithURL")
	fn(io, &cgImageSourceCopyPropertiesAtIndex, "CGImageSourceCopyPropertiesAtIndex")
	fn(io, &cgImageSourceCreateThumbnail, "CGImageSourceCreateThumbnailAtIndex")
	fn(io, &cgImageSourceCopyTypeIdentifiers, "CGImageSourceCopyTypeIdentifiers")
	fn(io, &cgImageSourceGetCount, "CGImageSourceGetCount")
	fn(io, &cgImageDestinationCreateWithData, "CGImageDestinationCreateWithData")
	fn(io, &cgImageDestinationAddImage, "CGImageDestinationAddImage")
	fn(io, &cgImageDestinationFinalize, "CGImageDestinationFinalize")
	value(io, &keyWidth, "kCGImagePropertyPixelWidth")
	value(io, &keyHeight, "kCGImagePropertyPixelHeight")
	value(io, &keyOrientation, "kCGImagePropertyOrientation")
	value(io, &keyAlways, "kCGImageSourceCreateThumbnailFromImageAlways")
	value(io, &keyTransform, "kCGImageSourceCreateThumbnailWithTransform")
	value(io, &keyMaxPixelSize, "kCGImageSourceThumbnailMaxPixelSize")
	value(io, &keyCacheNow, "kCGImageSourceShouldCacheImmediately")
	value(io, &keyQuality, "kCGImageDestinationLossyCompressionQuality")
	value(io, &keyShouldCache, "kCGImageSourceShouldCache")
	value(io, &keyGIF, "kCGImagePropertyGIFDictionary")
	value(io, &keyGIFDelay, "kCGImagePropertyGIFDelayTime")
	value(io, &keyGIFUnclampedDelay, "kCGImagePropertyGIFUnclampedDelayTime")
	value(io, &keyPNG, "kCGImagePropertyPNGDictionary")
	value(io, &keyAPNGDelay, "kCGImagePropertyAPNGDelayTime")
	value(io, &keyAPNGUnclampedDelay, "kCGImagePropertyAPNGUnclampedDelayTime")
	if len(missing) > 0 {
		return errors.New("imageio: missing symbols: " + strings.Join(missing, ", "))
	}
	value(io, &keyWebP, "kCGImagePropertyWebPDictionary")
	value(io, &keyWebPDelay, "kCGImagePropertyWebPDelayTime")
	value(io, &keyWebPUnclampedDelay, "kCGImagePropertyWebPUnclampedDelayTime")
	if len(missing) > 0 {
		keyWebP, keyWebPDelay, keyWebPUnclampedDelay = 0, 0, 0
	}
	srgb = cgColorSpaceCreateWithName(kCGColorSpaceSRGB)
	return nil
})

func release(cf uintptr) {
	if cf != 0 {
		cfRelease(cf)
	}
}

func number(v float64) uintptr { return cfNumberCreate(0, numberFloat64, unsafe.Pointer(&v)) }

func dictionary(keys, values []uintptr) uintptr {
	return cfDictionaryCreate(0, &keys[0], &values[0], len(keys), kCFTypeDictionaryKeyCallBacks, kCFTypeDictionaryValueCallBacks)
}

func numberAt(dict, key uintptr) float64 {
	var v float64
	if n := cfDictionaryGetValue(dict, key); n != 0 {
		cfNumberGetValue(n, numberFloat64, unsafe.Pointer(&v))
	}
	return v
}

func goString(str uintptr) string {
	var buf [256]byte
	if !cfStringGetCString(str, &buf[0], len(buf), utf8) {
		return ""
	}
	n := 0
	for n < len(buf) && buf[n] != 0 {
		n++
	}
	return string(buf[:n])
}

// utis maps the type identifiers of the formats ImageIO reads to media
// types.
var utis = map[string]string{
	"public.jpeg":                 core.JPEG,
	"public.png":                  core.PNG,
	"com.compuserve.gif":          core.GIF,
	"org.webmproject.webp":        core.WebP,
	"com.microsoft.bmp":           core.BMP,
	"public.avif":                 core.AVIF,
	"public.heic":                 core.HEIC,
	"public.heif":                 core.HEIF,
	"public.tiff":                 "image/tiff",
	"public.jpeg-2000":            "image/jp2",
	"public.jpeg-xl":              "image/jxl",
	"com.microsoft.ico":           "image/vnd.microsoft.icon",
	"com.truevision.tga-image":    "image/x-tga",
	"com.ilm.openexr-image":       "image/x-exr",
	"public.radiance":             "image/vnd.radiance",
	"com.adobe.photoshop-image":   "image/vnd.adobe.photoshop",
	"public.pbm":                  "image/x-portable-bitmap",
	"com.apple.icns":              "image/x-icns",
	"org.khronos.ktx2":            "image/ktx2",
	"com.adobe.raw-image":         "image/x-adobe-dng",
	"com.apple.atx":               "image/x-apple-atx",
	"public.mpo-image":            "image/mpo",
	"com.compuserve.gif-animated": core.GIF,
}

// readable lists the media types of the type identifiers ImageIO reports.
var readable = sync.OnceValues(func() (map[string]bool, error) {
	if err := load(); err != nil {
		return nil, err
	}
	ids := cgImageSourceCopyTypeIdentifiers()
	if ids == 0 {
		return nil, errors.New("imageio: no image types")
	}
	defer release(ids)
	mimes := map[string]bool{}
	for i := range cfArrayGetCount(ids) {
		if m, ok := utis[goString(cfArrayGetValueAtIndex(ids, i))]; ok {
			mimes[m] = true
		}
	}
	return mimes, nil
})

// Backend is the ImageIO backend.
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
	return info, load() == nil && (mime == core.JPEG || mime == core.PNG)
}

// source opens a CGImageSource for src.
func source(src *core.Source) (uintptr, error) {
	if err := load(); err != nil {
		return 0, err
	}
	var s uintptr
	if src.Path != "" {
		url := cfURLCreateFromFileSystemRep(0, src.Path, len(src.Path), false)
		if url == 0 {
			return 0, errors.New("imageio: invalid path")
		}
		s = cgImageSourceCreateWithURL(url, 0)
		release(url)
	} else {
		data, _ := src.Bytes()
		if len(data) == 0 {
			return 0, fmt.Errorf("imageio: no data: %w", image.ErrFormat)
		}
		d := cfDataCreate(0, &data[0], len(data))
		s = cgImageSourceCreateWithData(d, 0)
		release(d)
	}
	if s == 0 {
		return 0, fmt.Errorf("imageio: cannot read the picture: %w", image.ErrFormat)
	}
	return s, nil
}

// size returns the upright size the source's first picture declares.
func size(s uintptr) (int, int, error) {
	props := cgImageSourceCopyPropertiesAtIndex(s, 0, 0)
	if props == 0 {
		return 0, 0, fmt.Errorf("imageio: cannot read the picture: %w", image.ErrFormat)
	}
	defer release(props)
	w, h := numberAt(props, keyWidth), numberAt(props, keyHeight)
	if !(w >= 1 && h >= 1 && w < 1<<31 && h < 1<<31) {
		return 0, 0, fmt.Errorf("imageio: the picture has no pixels: %w", image.ErrFormat)
	}
	// EXIF orientations 5 to 8 turn the picture a quarter.
	if numberAt(props, keyOrientation) >= 5 {
		w, h = h, w
	}
	return int(w), int(h), nil
}

// Probe implements core.Backend.
func (Backend) Probe(ctx context.Context, src *core.Source) (int, int, error) {
	s, err := source(src)
	if err != nil {
		return 0, 0, err
	}
	defer release(s)
	return size(s)
}

// Decode implements core.Backend.
func (Backend) Decode(ctx context.Context, src *core.Source, r core.Request) (*image.RGBA, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s, err := source(src)
	if err != nil {
		return nil, err
	}
	defer release(s)
	w, h, err := size(s)
	if err != nil {
		return nil, err
	}
	if err := r.Check(w, h); err != nil {
		return nil, err
	}
	img, err := thumbnail(s, 0, w, h, r, true)
	if err != nil {
		return nil, err
	}
	defer release(img)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	iw, ih := int(cgImageGetWidth(img)), int(cgImageGetHeight(img))
	if err := r.Check(iw, ih); err != nil {
		return nil, err
	}
	out := image.NewRGBA(image.Rect(0, 0, iw, ih))
	if err := drawImage(out, img); err != nil {
		return nil, err
	}
	return out, nil
}

// thumbnail returns picture i of s, upright and no larger than r allows
// for a w x h picture. cache keeps it in the source.
func thumbnail(s uintptr, i, w, h int, r core.Request, cache bool) (uintptr, error) {
	keys := []uintptr{keyAlways, keyTransform, keyCacheNow}
	values := []uintptr{kCFBooleanTrue, kCFBooleanTrue, kCFBooleanTrue}
	if !cache {
		keys, values = append(keys, keyShouldCache), append(values, kCFBooleanFalse)
	}
	if tw, th := r.Size(w, h); tw != w || th != h {
		n := number(float64(max(tw, th)))
		defer release(n)
		keys, values = append(keys, keyMaxPixelSize), append(values, n)
	}
	opts := dictionary(keys, values)
	defer release(opts)
	img := cgImageSourceCreateThumbnail(s, i, opts)
	if img == 0 {
		return 0, errors.New("imageio: cannot decode the picture")
	}
	return img, nil
}

// drawImage draws img over all of dst, which must be transparent where
// img is.
func drawImage(dst *image.RGBA, img uintptr) error {
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	var pin runtime.Pinner
	pin.Pin(&dst.Pix[0])
	defer pin.Unpin()
	bitmap := cgBitmapContextCreate(unsafe.Pointer(&dst.Pix[0]), uintptr(w), uintptr(h), 8, uintptr(dst.Stride), srgb, premultipliedRGBA)
	if bitmap == 0 {
		return errors.New("imageio: cannot make a bitmap context")
	}
	cgContextDrawImage(bitmap, cgRect{W: float64(w), H: float64(h)}, img)
	release(bitmap)
	return nil
}

// Encode implements core.Backend.
func (Backend) Encode(ctx context.Context, img *image.RGBA, mime string, quality int) ([]byte, error) {
	if err := load(); err != nil {
		return nil, err
	}
	uti := map[string]string{core.JPEG: "public.jpeg", core.PNG: "public.png"}[mime]
	if uti == "" {
		return nil, fmt.Errorf("imageio: cannot write %s", mime)
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	pix := core.Packed(img)
	data := cfDataCreate(0, &pix[0], len(pix))
	defer release(data)
	provider := cgDataProviderCreateWithCFData(data)
	defer release(provider)
	cgImg := cgImageCreate(uintptr(w), uintptr(h), 8, 32, uintptr(4*w), srgb, premultipliedRGBA, provider, 0, false, 0)
	if cgImg == 0 {
		return nil, errors.New("imageio: cannot make an image")
	}
	defer release(cgImg)
	out := cfDataCreateMutable(0, 0)
	defer release(out)
	typ := cfStringCreateWithCString(0, uti, utf8)
	defer release(typ)
	dest := cgImageDestinationCreateWithData(out, typ, 1, 0)
	if dest == 0 {
		return nil, fmt.Errorf("imageio: cannot write %s", mime)
	}
	defer release(dest)
	var props uintptr
	if mime == core.JPEG {
		q := number(float64(quality) / 100)
		defer release(q)
		props = dictionary([]uintptr{keyQuality}, []uintptr{q})
		defer release(props)
	}
	cgImageDestinationAddImage(dest, cgImg, props)
	if !cgImageDestinationFinalize(dest) {
		return nil, errors.New("imageio: cannot encode the picture")
	}
	n := cfDataGetLength(out)
	if n <= 0 {
		return nil, errors.New("imageio: the encoder wrote nothing")
	}
	return append([]byte(nil), unsafe.Slice((*byte)(unsafe.Add(nil, cfDataGetBytePtr(out))), n)...), nil
}
