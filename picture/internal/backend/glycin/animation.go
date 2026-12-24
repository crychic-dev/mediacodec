//go:build linux && !android

package glycin

import (
	"context"
	"fmt"
	"image"
	"io"
	"time"

	"github.com/crychic-dev/mediacodec/picture/internal/backend/gocodec"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// glyLoaderErrorNoMoreFrames is GLY_LOADER_ERROR_NO_MORE_FRAMES.
const glyLoaderErrorNoMoreFrames = 2

// Animates implements core.Animator: the loaders composite each frame
// onto the canvas themselves.
func (Backend) Animates(mime string) (core.Info, bool) {
	mimes, err := state()
	if err != nil || glyFrameRequestSetLoop == nil || glyFrameGetDelay == nil || glyLoaderErrorQuark == nil {
		return core.Info{}, false
	}
	switch mime {
	case core.GIF, core.PNG, core.WebP:
		return info, mimes[mime]
	case core.APNG:
		return info, mimes[core.APNG] || mimes[core.PNG]
	}
	return core.Info{}, false
}

// Animate implements core.Animator. glycin reports neither the number
// of frames nor the loop count; they are read from the file's header.
func (Backend) Animate(ctx context.Context, src *core.Source, r core.Request) (core.Animation, error) {
	if _, ok := (Backend{}).Animates(src.MIME); !ok {
		return nil, fmt.Errorf("glycin: cannot animate %s: %w", src.MIME, image.ErrFormat)
	}
	a := &animation{src: src, r: r}
	if err := a.open(ctx); err != nil {
		return nil, err
	}
	a.loops, a.frames = gocodec.Describe(src)
	return a, nil
}

type animation struct {
	src           *core.Source
	r             core.Request
	img, request  uintptr
	free          func()
	srcW, srcH    int
	w, h          int
	loops, frames int
	// played counts the frames since the start; still is set when the
	// first had no delay, which glycin gives a picture that is not
	// animated, and which has no second frame to ask for.
	played int
	still  bool
}

// open loads the picture, which starts it at its first frame.
func (a *animation) open(ctx context.Context) error {
	img, free, err := load(ctx, a.src)
	if err != nil {
		return err
	}
	w, h := int(glyImageGetWidth(img)), int(glyImageGetHeight(img))
	if err := a.r.Check(w, h); err != nil {
		free()
		return err
	}
	if a.request == 0 {
		a.request = glyFrameRequestNew()
		glyFrameRequestSetLoop(a.request, false)
	}
	tw, th := a.r.Size(w, h)
	a.img, a.free, a.srcW, a.srcH, a.w, a.h = img, free, w, h, tw, th
	a.played, a.still = 0, false
	return nil
}

func (a *animation) Size() (int, int) { return a.w, a.h }
func (a *animation) Frames() int      { return a.frames }
func (a *animation) Loops() int       { return a.loops }

func (a *animation) Next(ctx context.Context, dst *image.RGBA) (time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if a.img == 0 || (a.still && a.played > 0) {
		return 0, io.EOF
	}
	var gerr uintptr
	frame := glyImageGetSpecificFrame(a.img, a.request, &gerr)
	if frame == 0 {
		if gerr != 0 {
			if ge := (*gErrorFields)(cPointer(gerr)); ge.domain == glyLoaderErrorQuark() && ge.code == glyLoaderErrorNoMoreFrames {
				gErrorFree(gerr)
				return 0, io.EOF
			}
		}
		return 0, gError("decode a frame", gerr)
	}
	defer gObjectUnref(frame)
	pix, w, h, stride, err := framePixels(frame, a.r)
	if err != nil {
		return 0, err
	}
	if w != a.srcW || h != a.srcH {
		return 0, fmt.Errorf("glycin: a %dx%d frame of a %dx%d animation", w, h, a.srcW, a.srcH)
	}
	core.ShrinkBytesInto(dst, pix, w, h, stride)
	delay := time.Duration(glyFrameGetDelay(frame)) * time.Microsecond
	if a.played == 0 && delay == 0 {
		a.still = true
	}
	a.played++
	return delay, nil
}

// Rewind loads the picture again: glycin plays frames only forward.
func (a *animation) Rewind() error {
	a.release()
	return a.open(context.Background())
}

func (a *animation) release() {
	if a.free != nil {
		a.free()
		a.img, a.free = 0, nil
	}
}

func (a *animation) Close() error {
	a.release()
	if a.request != 0 {
		gObjectUnref(a.request)
		a.request = 0
	}
	return nil
}
