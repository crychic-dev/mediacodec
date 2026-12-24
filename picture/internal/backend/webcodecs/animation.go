//go:build js && wasm

package webcodecs

import (
	"context"
	"fmt"
	"image"
	"io"
	"math"
	"syscall/js"
	"time"

	"github.com/crychic-dev/mediacodec/picture/internal/backend/gocodec"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// animationType returns the type ImageDecoder animates pictures of the
// canonical media type mime as, or "".
func animationType(mime string) string {
	switch mime {
	case core.GIF, core.PNG, core.WebP:
		if reads(mime) {
			return mime
		}
	case core.APNG:
		// Browsers decode APNG with their PNG decoder.
		for _, t := range []string{core.APNG, core.PNG} {
			if reads(t) {
				return t
			}
		}
	}
	return ""
}

// Animates implements core.Animator: ImageDecoder composites the frames
// of GIF, APNG and WebP pictures onto the canvas.
func (Backend) Animates(mime string) (core.Info, bool) {
	return info, animationType(mime) != ""
}

// Animate implements core.Animator.
func (Backend) Animate(ctx context.Context, src *core.Source, r core.Request) (core.Animation, error) {
	typ := animationType(src.MIME)
	cls, ok := class("ImageDecoder")
	canvasClass, canvas := class("OffscreenCanvas")
	if typ == "" || !ok || !canvas {
		return nil, fmt.Errorf("webcodecs: no ImageDecoder animates this picture: %w", image.ErrFormat)
	}
	// The browser decodes a frame whole before it tells its size.
	if w, h, err := (gocodec.Backend{}).Probe(ctx, src); err == nil {
		if err := r.Check(w, h); err != nil {
			return nil, err
		}
	}
	data, err := src.Bytes()
	if err != nil {
		return nil, err
	}
	buf := uint8Array.New(len(data))
	js.CopyBytesToJS(buf, data)
	a := &animation{}
	if err := try("ImageDecoder", func() {
		a.decoder = cls.New(map[string]any{"type": typ, "data": buf, "colorSpaceConversion": "default", "preferAnimation": true})
	}); err != nil {
		return nil, err
	}
	if err := a.open(ctx, r, canvasClass); err != nil {
		a.decoder.Call("close")
		return nil, err
	}
	return a, nil
}

type animation struct {
	decoder       js.Value
	canvas        js.Value // the 2D context of an OffscreenCanvas of the output size
	w, h          int
	frames, loops int
	next          int
}

// open waits for the whole picture, reads its track and decodes the first
// frame for the canvas size.
func (a *animation) open(ctx context.Context, r core.Request, canvasClass js.Value) error {
	if _, err := await(ctx, "tracks", a.decoder.Get("tracks").Get("ready")); err != nil {
		return err
	}
	if _, err := await(ctx, "completed", a.decoder.Get("completed")); err != nil {
		return err
	}
	track := a.decoder.Get("tracks").Get("selectedTrack")
	if track.IsNull() || track.IsUndefined() {
		return fmt.Errorf("webcodecs: the picture has no track: %w", image.ErrFormat)
	}
	a.frames = track.Get("frameCount").Int()
	switch n := track.Get("repetitionCount").Float(); {
	case math.IsInf(n, 1):
		a.loops = 0
	case n >= 0:
		a.loops = int(n) + 1
	default:
		a.loops = 1
	}
	frame, err := a.decode(ctx, 0)
	if err != nil {
		return err
	}
	w, h := frame.Get("displayWidth").Int(), frame.Get("displayHeight").Int()
	frame.Call("close")
	if err := r.Check(w, h); err != nil {
		return err
	}
	a.w, a.h = r.Size(w, h)
	return try("OffscreenCanvas", func() {
		a.canvas = canvasClass.New(a.w, a.h).Call("getContext", "2d", map[string]any{"colorSpace": "srgb", "willReadFrequently": true})
		a.canvas.Set("imageSmoothingQuality", "high")
	})
}

// decode returns frame i, a VideoFrame the caller closes.
func (a *animation) decode(ctx context.Context, i int) (js.Value, error) {
	var promise js.Value
	if err := try("decode", func() { promise = a.decoder.Call("decode", map[string]any{"frameIndex": i}) }); err != nil {
		return js.Undefined(), err
	}
	res, err := await(ctx, "decode", promise)
	if err != nil {
		return js.Undefined(), err
	}
	return res.Get("image"), nil
}

func (a *animation) Size() (int, int) { return a.w, a.h }
func (a *animation) Frames() int      { return a.frames }
func (a *animation) Loops() int       { return a.loops }

func (a *animation) Next(ctx context.Context, dst *image.RGBA) (time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if a.next >= a.frames {
		return 0, io.EOF
	}
	frame, err := a.decode(ctx, a.next)
	if err != nil {
		return 0, fmt.Errorf("frame %d: %w", a.next, err)
	}
	defer frame.Call("close")
	var delay time.Duration
	if d := frame.Get("duration"); d.Type() == js.TypeNumber {
		delay = time.Duration(d.Float() * float64(time.Microsecond))
	}
	if err := try("draw", func() {
		a.canvas.Call("clearRect", 0, 0, a.w, a.h)
		a.canvas.Call("drawImage", frame, 0, 0, a.w, a.h)
		data := a.canvas.Call("getImageData", 0, 0, a.w, a.h).Get("data")
		pix := dst.Pix
		if dst.Stride != 4*a.w {
			pix = make([]byte, 4*a.w*a.h)
		}
		js.CopyBytesToGo(pix, uint8Array.New(data.Get("buffer"), data.Get("byteOffset"), data.Get("byteLength")))
		// getImageData hands out straight alpha.
		core.Premultiply(pix)
		if dst.Stride != 4*a.w {
			for y := range a.h {
				copy(dst.Pix[y*dst.Stride:], pix[4*a.w*y:4*a.w*(y+1)])
			}
		}
	}); err != nil {
		return 0, err
	}
	a.next++
	return delay, nil
}

func (a *animation) Rewind() error {
	a.next = 0
	return nil
}

func (a *animation) Close() error {
	a.decoder.Call("close")
	return nil
}
