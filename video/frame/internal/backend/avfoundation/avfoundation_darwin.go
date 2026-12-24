//go:build darwin

package avfoundation

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/crychic-dev/mediacodec/video/frame/internal/core"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const Name = "avfoundation"

// Backend lists AVFoundation's image generator, which reads what AVFoundation plays.
var Backend = core.Backend{Name: Name, Extract: Extract}

type cgSize struct{ Width, Height float64 }

type cgRect struct {
	X, Y float64
	Size cgSize
}

type cgAffineTransform struct{ A, B, C, D, TX, TY float64 }

// cmTime is CMTime: value / timescale seconds.
type cmTime struct {
	Value     int64
	Timescale int32
	Flags     uint32
	Epoch     int64
}

const cmTimeValid = 1

func cmTimeOf(d time.Duration) cmTime {
	return cmTime{Value: int64(d), Timescale: int32(time.Second), Flags: cmTimeValid}
}

func (t cmTime) duration() time.Duration {
	if t.Flags&cmTimeValid == 0 || t.Timescale <= 0 || t.Value < 0 {
		return 0
	}
	return time.Duration(float64(t.Value) / float64(t.Timescale) * float64(time.Second))
}

var av struct {
	once sync.Once
	err  error

	mediaTypeVideo objc.ID // AVMediaTypeVideo
	srgb           uintptr // the CGColorSpace for kCGColorSpaceSRGB

	poolPush            func() uintptr
	poolPop             func(pool uintptr)
	release             func(cf uintptr)
	imageGetWidth       func(img uintptr) uintptr
	imageGetHeight      func(img uintptr) uintptr
	bitmapContextCreate func(data unsafe.Pointer, width, height, bitsPerComponent, bytesPerRow, space uintptr, info uint32) uintptr
	bitmapContextData   func(ctx uintptr) unsafe.Pointer
	contextDrawImage    func(ctx uintptr, rect cgRect, img uintptr)
	colorSpaceWithName  func(name uintptr) uintptr

	sel map[string]objc.SEL
}

// loadAVFoundation opens AVFoundation and the CoreGraphics functions that
// read its pictures, once.
func loadAVFoundation() error {
	av.once.Do(func() {
		open := func(path string) uintptr {
			h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
			if err != nil && av.err == nil {
				av.err = err
			}
			return h
		}
		avf := open("/System/Library/Frameworks/AVFoundation.framework/AVFoundation")
		cg := open("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics")
		cf := open("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
		lobjc := open("/usr/lib/libobjc.A.dylib")
		if av.err != nil {
			return
		}
		constant := func(lib uintptr, name string) uintptr {
			addr, err := purego.Dlsym(lib, name)
			if err != nil {
				av.err = fmt.Errorf("%s is missing: %w", name, err)
				return 0
			}
			return *(*uintptr)(unsafe.Add(unsafe.Pointer(nil), addr))
		}
		av.mediaTypeVideo = objc.ID(constant(avf, "AVMediaTypeVideo"))
		srgbName := constant(cg, "kCGColorSpaceSRGB")
		if av.err != nil {
			return
		}
		purego.RegisterLibFunc(&av.poolPush, lobjc, "objc_autoreleasePoolPush")
		purego.RegisterLibFunc(&av.poolPop, lobjc, "objc_autoreleasePoolPop")
		purego.RegisterLibFunc(&av.release, cf, "CFRelease")
		purego.RegisterLibFunc(&av.imageGetWidth, cg, "CGImageGetWidth")
		purego.RegisterLibFunc(&av.imageGetHeight, cg, "CGImageGetHeight")
		purego.RegisterLibFunc(&av.bitmapContextCreate, cg, "CGBitmapContextCreate")
		purego.RegisterLibFunc(&av.bitmapContextData, cg, "CGBitmapContextGetData")
		purego.RegisterLibFunc(&av.contextDrawImage, cg, "CGContextDrawImage")
		purego.RegisterLibFunc(&av.colorSpaceWithName, cg, "CGColorSpaceCreateWithName")
		av.srgb = av.colorSpaceWithName(srgbName)
		if av.srgb == 0 {
			av.err = errors.New("CoreGraphics has no sRGB colour space")
		}
		av.sel = map[string]objc.SEL{}
		for _, name := range []string{
			"fileURLWithPath:", "stringWithUTF8String:", "URLAssetWithURL:options:", "tracksWithMediaType:",
			"count", "objectAtIndex:", "naturalSize", "preferredTransform", "duration",
			"assetImageGeneratorWithAsset:", "setAppliesPreferredTrackTransform:", "setMaximumSize:",
			"copyCGImageAtTime:actualTime:error:", "localizedDescription", "UTF8String",
		} {
			av.sel[name] = objc.RegisterName(name)
		}
	})
	return av.err
}

// extractAVFoundation decodes on a thread of its own, in an autorelease
// pool, and waits for it or ctx.
func Extract(ctx context.Context, path string, req core.Request) (core.Picture, error) {
	if err := loadAVFoundation(); err != nil {
		return core.Picture{}, err
	}
	type result struct {
		p   core.Picture
		err error
	}
	done := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		pool := av.poolPush()
		defer av.poolPop(pool)
		p, err := generateFrame(path, req)
		done <- result{p, err}
	}()
	select {
	case r := <-done:
		return r.p, r.err
	case <-ctx.Done():
		return core.Picture{}, ctx.Err()
	}
}

func nsString(s string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(av.sel["stringWithUTF8String:"], s)
}

// generateFrame asks an AVAssetImageGenerator for the frame near a tenth
// of the video. The generator applies the track's transform and scales
// within maxEdge itself; its default tolerance lets it take the nearest
// frame it can decode quickly, a keyframe. copyCGImageAtTime is
// deprecated from macOS 15 and iOS 18 but still works; its asynchronous
// replacement needs a block that takes a CMTime by value.
func generateFrame(path string, req core.Request) (core.Picture, error) {
	var p core.Picture
	location := objc.ID(objc.GetClass("NSURL")).Send(av.sel["fileURLWithPath:"], nsString(path))
	asset := objc.ID(objc.GetClass("AVURLAsset")).Send(av.sel["URLAssetWithURL:options:"], location, objc.ID(0))
	if asset == 0 {
		return p, core.ErrNoVideo
	}
	tracks := asset.Send(av.sel["tracksWithMediaType:"], av.mediaTypeVideo)
	if tracks == 0 || objc.Send[uint](tracks, av.sel["count"]) == 0 {
		return p, core.ErrNoVideo
	}
	track := tracks.Send(av.sel["objectAtIndex:"], uint(0))
	natural := objc.Send[cgSize](track, av.sel["naturalSize"])
	transform := objc.Send[cgAffineTransform](track, av.sel["preferredTransform"])
	p.Duration = objc.Send[cmTime](asset, av.sel["duration"]).duration()
	if err := req.CheckSize(int(math.Round(natural.Width)), int(math.Round(natural.Height))); err != nil {
		return p, err
	}
	// The display size is the natural size turned by the transform,
	// whatever maxEdge makes of the picture.
	p.Width = int(math.Round(math.Abs(natural.Width*transform.A + natural.Height*transform.C)))
	p.Height = int(math.Round(math.Abs(natural.Width*transform.B + natural.Height*transform.D)))

	generator := objc.ID(objc.GetClass("AVAssetImageGenerator")).Send(av.sel["assetImageGeneratorWithAsset:"], asset)
	if generator == 0 {
		return p, errors.New("AVFoundation made no image generator")
	}
	generator.Send(av.sel["setAppliesPreferredTrackTransform:"], true)
	if req.MaxEdge > 0 {
		generator.Send(av.sel["setMaximumSize:"], cgSize{Width: float64(req.MaxEdge), Height: float64(req.MaxEdge)})
	}
	var img uintptr
	var actual cmTime
	var failure objc.ID
	for _, at := range []time.Duration{core.Target(p.Duration), 0} {
		failure = 0
		img = objc.Send[uintptr](generator, av.sel["copyCGImageAtTime:actualTime:error:"], cmTimeOf(at), unsafe.Pointer(&actual), unsafe.Pointer(&failure))
		if img != 0 || at == 0 {
			break
		}
	}
	if img == 0 {
		if failure != 0 {
			desc := failure.Send(av.sel["localizedDescription"])
			return p, errors.New(goCString(objc.Send[*byte](desc, av.sel["UTF8String"])))
		}
		return p, core.ErrNoVideo
	}
	defer av.release(img)
	p.At = actual.duration()
	w, h := int(av.imageGetWidth(img)), int(av.imageGetHeight(img))
	if err := req.CheckSize(w, h); err != nil {
		return p, err
	}
	const premultipliedLast = 1 // kCGImageAlphaPremultipliedLast
	ctx := av.bitmapContextCreate(nil, uintptr(w), uintptr(h), 8, uintptr(w*4), av.srgb, premultipliedLast)
	if ctx == 0 {
		return p, errors.New("CoreGraphics cannot make an sRGB bitmap")
	}
	defer av.release(ctx)
	av.contextDrawImage(ctx, cgRect{Size: cgSize{Width: float64(w), Height: float64(h)}}, img)
	data := av.bitmapContextData(ctx)
	if data == nil {
		return p, errors.New("CoreGraphics gave no bitmap")
	}
	p.Img = image.NewRGBA(image.Rect(0, 0, w, h))
	copy(p.Img.Pix, unsafe.Slice((*byte)(data), w*h*4))
	if p.Width <= 0 || p.Height <= 0 {
		p.Width, p.Height = 0, 0
	}
	p.Info = core.BackendInfo{Name: Name}
	return p, nil
}

func goCString(p *byte) string {
	if p == nil {
		return "AVFoundation failed without saying why"
	}
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return string(unsafe.Slice(p, n))
}
