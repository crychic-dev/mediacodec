//go:build js && wasm

// Package webcodecs is the browser picture backend: WebCodecs'
// ImageDecoder decodes the first frame, which an OffscreenCanvas scales
// and reads back, and OffscreenCanvas.convertToBlob encodes. The browser
// decodes a picture whole before it tells its size, so the size a
// picture declares is checked with the Go backend's header reading
// first.
package webcodecs

import (
	"context"
	"errors"
	"fmt"
	"image"
	"sync"
	"syscall/js"
	"time"

	"github.com/crychic-dev/mediacodec/picture/internal/backend/gocodec"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// Name is the backend's name.
const Name = "webcodecs"

// timeout bounds every wait for the browser.
const timeout = 30 * time.Second

var (
	global            = js.Global()
	uint8Array        = global.Get("Uint8Array")
	uint8ClampedArray = global.Get("Uint8ClampedArray")
)

func class(name string) (js.Value, bool) {
	v := global.Get(name)
	return v, v.Type() == js.TypeFunction
}

// jsError turns a thrown or rejected JavaScript value into an error.
func jsError(op string, v js.Value) error {
	msg := v.String()
	if v.Type() == js.TypeObject {
		if m := v.Get("message"); m.Type() == js.TypeString {
			msg = v.Get("name").String() + ": " + m.String()
		}
	}
	return fmt.Errorf("webcodecs: %s: %s", op, msg)
}

// try runs fn and returns the exception it throws as an error.
func try(op string, fn func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(js.Error)
			if !ok {
				panic(r)
			}
			err = jsError(op, e.Value)
		}
	}()
	fn()
	return nil
}

// await blocks until promise settles; the page's event loop runs
// meanwhile. It must not be called from a JavaScript callback.
func await(ctx context.Context, op string, promise js.Value) (js.Value, error) {
	type result struct {
		v   js.Value
		err error
	}
	ch := make(chan result, 1)
	var ok, fail js.Func
	ok = js.FuncOf(func(_ js.Value, args []js.Value) any {
		ch <- result{v: args[0]}
		return nil
	})
	fail = js.FuncOf(func(_ js.Value, args []js.Value) any {
		ch <- result{err: jsError(op, args[0])}
		return nil
	})
	defer ok.Release()
	defer fail.Release()
	promise.Call("then", ok, fail)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.v, r.err
	case <-ctx.Done():
		return js.Undefined(), ctx.Err()
	case <-timer.C:
		return js.Undefined(), fmt.Errorf("webcodecs: %s: the browser made no progress within %s", op, timeout)
	}
}

var typeSupported sync.Map // media type -> bool

// reads asks ImageDecoder.isTypeSupported once per media type.
func reads(mime string) bool {
	if v, ok := typeSupported.Load(mime); ok {
		return v.(bool)
	}
	cls, ok := class("ImageDecoder")
	_, canvas := class("OffscreenCanvas")
	supported := false
	if ok && canvas {
		var promise js.Value
		if try("isTypeSupported", func() { promise = cls.Call("isTypeSupported", mime) }) == nil {
			v, err := await(context.Background(), "isTypeSupported", promise)
			supported = err == nil && v.Truthy()
		}
	}
	typeSupported.Store(mime, supported)
	return supported
}

// Backend is the WebCodecs backend.
type Backend struct{}

// Name implements core.Backend.
func (Backend) Name() string { return Name }

var info = core.Info{Name: Name}

// Reads implements core.Backend. ImageDecoder needs the media type, so
// a format nothing sniffed is not tried.
func (Backend) Reads(mime string) (core.Info, bool) {
	return info, mime != "" && reads(mime)
}

// Writes implements core.Backend: every browser with OffscreenCanvas
// writes PNG and JPEG.
func (Backend) Writes(mime string) (core.Info, bool) {
	_, ok := class("OffscreenCanvas")
	return info, ok && (mime == core.JPEG || mime == core.PNG)
}

// withFrame decodes src's first frame and runs fn with it and its upright
// size.
func withFrame(ctx context.Context, src *core.Source, fn func(frame js.Value, w, h int) error) error {
	cls, ok := class("ImageDecoder")
	if !ok || src.MIME == "" {
		return fmt.Errorf("webcodecs: no ImageDecoder for this picture: %w", image.ErrFormat)
	}
	data, err := src.Bytes()
	if err != nil {
		return err
	}
	buf := uint8Array.New(len(data))
	js.CopyBytesToJS(buf, data)
	var decoder js.Value
	if err := try("ImageDecoder", func() {
		decoder = cls.New(map[string]any{"type": src.MIME, "data": buf, "colorSpaceConversion": "default", "preferAnimation": false})
	}); err != nil {
		return err
	}
	defer decoder.Call("close")
	var promise js.Value
	if err := try("decode", func() { promise = decoder.Call("decode", map[string]any{"frameIndex": 0}) }); err != nil {
		return err
	}
	res, err := await(ctx, "decode", promise)
	if err != nil {
		return err
	}
	frame := res.Get("image")
	defer frame.Call("close")
	// displayWidth and displayHeight are the picture's upright size; the
	// canvas draws the frame turned as its orientation says.
	return fn(frame, frame.Get("displayWidth").Int(), frame.Get("displayHeight").Int())
}

// Probe implements core.Backend. Only decoding tells the browser's size.
func (Backend) Probe(ctx context.Context, src *core.Source) (w, h int, err error) {
	err = withFrame(ctx, src, func(_ js.Value, fw, fh int) error {
		w, h = fw, fh
		return nil
	})
	return w, h, err
}

// Decode implements core.Backend.
func (Backend) Decode(ctx context.Context, src *core.Source, r core.Request) (out *image.RGBA, err error) {
	if w, h, err := (gocodec.Backend{}).Probe(ctx, src); err == nil {
		if err := r.Check(w, h); err != nil {
			return nil, err
		}
	}
	err = withFrame(ctx, src, func(frame js.Value, w, h int) error {
		if err := r.Check(w, h); err != nil {
			return err
		}
		tw, th := r.Size(w, h)
		return try("draw", func() {
			canvas, _ := class("OffscreenCanvas")
			c := canvas.New(tw, th).Call("getContext", "2d", map[string]any{"colorSpace": "srgb", "willReadFrequently": true})
			c.Set("imageSmoothingQuality", "high")
			c.Call("drawImage", frame, 0, 0, tw, th)
			data := c.Call("getImageData", 0, 0, tw, th).Get("data")
			out = image.NewRGBA(image.Rect(0, 0, tw, th))
			js.CopyBytesToGo(out.Pix, uint8Array.New(data.Get("buffer"), data.Get("byteOffset"), data.Get("byteLength")))
			// getImageData hands out straight alpha.
			core.Premultiply(out.Pix)
		})
	})
	return out, err
}

// Encode implements core.Backend.
func (Backend) Encode(ctx context.Context, img *image.RGBA, mime string, quality int) ([]byte, error) {
	canvasClass, ok := class("OffscreenCanvas")
	if !ok {
		return nil, errors.New("webcodecs: no OffscreenCanvas")
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	pix := core.Unpremultiplied(img)
	var promise js.Value
	if err := try("convertToBlob", func() {
		arr := uint8ClampedArray.New(len(pix))
		js.CopyBytesToJS(arr, pix)
		canvas := canvasClass.New(w, h)
		canvas.Call("getContext", "2d").Call("putImageData", global.Get("ImageData").New(arr, w, h), 0, 0)
		promise = canvas.Call("convertToBlob", map[string]any{"type": mime, "quality": float64(quality) / 100})
	}); err != nil {
		return nil, err
	}
	blob, err := await(ctx, "convertToBlob", promise)
	if err != nil {
		return nil, err
	}
	// A browser writes PNG for a type it does not write.
	if t := blob.Get("type").String(); t != mime {
		return nil, fmt.Errorf("webcodecs: the browser wrote %s for %s", t, mime)
	}
	buf, err := await(ctx, "arrayBuffer", blob.Call("arrayBuffer"))
	if err != nil {
		return nil, err
	}
	u8 := uint8Array.New(buf)
	out := make([]byte, u8.Length())
	js.CopyBytesToGo(out, u8)
	return out, nil
}
