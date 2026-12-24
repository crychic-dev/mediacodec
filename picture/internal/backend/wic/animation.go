//go:build windows && (amd64 || arm64)

package wic

import (
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"runtime"
	"time"
	"unsafe"

	"github.com/crychic-dev/mediacodec/picture/internal/backend/gocodec"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// Animates implements core.Animator. Only WIC's GIF decoder hands out
// the frames of an animation; they come as stored and are composited in
// Go. Its PNG decoder reads an APNG's default image only.
func (Backend) Animates(mime string) (core.Info, bool) {
	mimes, err := readable()
	return info, err == nil && mime == core.GIF && mimes[core.GIF]
}

// Animate implements core.Animator. The decoder lives on a thread of its
// own in COM's multithreaded apartment until Close, because the
// apartment, and the objects in it, end when no thread is left in it.
func (Backend) Animate(ctx context.Context, src *core.Source, r core.Request) (core.Animation, error) {
	if src.MIME != core.GIF || len(src.Header) < 10 {
		return nil, fmt.Errorf("wic: cannot animate %s: %w", src.MIME, image.ErrFormat)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w, h := int(binary.LittleEndian.Uint16(src.Header[6:])), int(binary.LittleEndian.Uint16(src.Header[8:]))
	if err := r.Check(w, h); err != nil {
		return nil, err
	}
	a := &animation{calls: make(chan func()), done: make(chan struct{}), r: r, w: w, h: h}
	started := make(chan error, 1)
	go a.run(src, started)
	if err := <-started; err != nil {
		return nil, err
	}
	a.loops, _ = gocodec.Describe(src)
	a.c = core.NewCompositor(w, h)
	return a, nil
}

type animation struct {
	calls chan func()
	done  chan struct{}

	// Used on the thread only.
	decoder object

	r             core.Request
	w, h          int
	frames, loops int
	c             *core.Compositor
	next          int
}

// run opens the decoder on a locked thread and runs calls on it until
// Close. The thread is not unlocked, so that it ends with the goroutine.
func (a *animation) run(src *core.Source, started chan<- error) {
	defer close(a.done)
	runtime.LockOSThread()
	leave, err := joinMTA()
	if err != nil {
		started <- err
		return
	}
	defer leave()
	factory, err := newFactory()
	if err != nil {
		started <- err
		return
	}
	defer factory.release()
	decoder, free, err := openDecoder(factory, src)
	if err != nil {
		started <- err
		return
	}
	defer free()
	var n uint32
	if hr := decoder.call(decoderGetFrameCount, uintptr(unsafe.Pointer(&n))); hr.failed() || n == 0 {
		started <- fmt.Errorf("%w: %w", hrError("count the frames", hr), image.ErrFormat)
		return
	}
	a.decoder, a.frames = decoder, int(n)
	started <- nil
	for fn := range a.calls {
		fn()
	}
}

// do runs fn on the animation's thread.
func (a *animation) do(fn func() error) error {
	errc := make(chan error, 1)
	a.calls <- func() { errc <- fn() }
	return <-errc
}

func (a *animation) Size() (int, int) { return a.w, a.h }
func (a *animation) Frames() int      { return a.frames }
func (a *animation) Loops() int       { return a.loops }

func (a *animation) Rewind() error {
	a.next = 0
	a.c.Reset()
	return nil
}

func (a *animation) Close() error {
	close(a.calls)
	<-a.done
	return nil
}

func (a *animation) Next(ctx context.Context, dst *image.RGBA) (time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if a.next >= a.frames {
		return 0, io.EOF
	}
	var f gifFrame
	if err := a.do(func() (err error) { f, err = a.frame(a.next); return err }); err != nil {
		return 0, fmt.Errorf("wic: frame %d: %w", a.next, err)
	}
	a.c.Draw(f.img, f.at, true, f.dispose)
	a.next++
	core.ShrinkInto(dst, a.c.Canvas())
	return f.delay, nil
}

// gifFrame is a GIF frame as stored.
type gifFrame struct {
	img     *image.RGBA
	at      image.Point
	delay   time.Duration
	dispose core.Disposal
}

// frame decodes frame i and reads its placement, delay and disposal from
// its metadata.
func (a *animation) frame(i int) (gifFrame, error) {
	var frame object
	if hr := a.decoder.call(decoderGetFrame, uintptr(i), uintptr(unsafe.Pointer(&frame))); hr.failed() || frame == 0 {
		return gifFrame{}, hrError("read the frame", hr)
	}
	defer frame.release()
	var w, h uint32
	if hr := frame.call(sourceGetSize, uintptr(unsafe.Pointer(&w)), uintptr(unsafe.Pointer(&h))); hr.failed() {
		return gifFrame{}, hrError("read the size", hr)
	}
	if err := a.r.Check(int(w), int(h)); err != nil {
		return gifFrame{}, err
	}
	var f gifFrame
	left, _ := metadata(frame, "/imgdesc/Left")
	top, _ := metadata(frame, "/imgdesc/Top")
	f.at = image.Pt(left, top)
	if d, ok := metadata(frame, "/grctlext/Delay"); ok {
		f.delay = time.Duration(d) * 10 * time.Millisecond
	}
	switch d, _ := metadata(frame, "/grctlext/Disposal"); d {
	case 2:
		f.dispose = core.DisposeBackground
	case 3:
		f.dispose = core.DisposePrevious
	}
	var source object
	if r, _, _ := procWICConvertBitmapSource.Call(uintptr(unsafe.Pointer(&formatPRGBA)), uintptr(frame), uintptr(unsafe.Pointer(&source))); hresult(uint32(r)).failed() || source == 0 {
		return gifFrame{}, hrError("convert the pixels", hresult(uint32(r)))
	}
	defer source.release()
	f.img = image.NewRGBA(image.Rect(0, 0, int(w), int(h)))
	if hr := source.call(sourceCopyPixels, 0, uintptr(f.img.Stride), uintptr(len(f.img.Pix)), uintptr(unsafe.Pointer(&f.img.Pix[0]))); hr.failed() {
		return gifFrame{}, hrError("decode the pixels", hr)
	}
	return f, nil
}
