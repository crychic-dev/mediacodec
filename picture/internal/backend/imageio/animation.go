//go:build darwin

package imageio

import (
	"context"
	"fmt"
	"image"
	"io"
	"time"

	"github.com/crychic-dev/mediacodec/picture/internal/backend/gocodec"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// Animates implements core.Animator: CGImageSource hands out the frames
// of GIF, APNG and WebP pictures composited onto the canvas.
func (Backend) Animates(mime string) (core.Info, bool) {
	mimes, err := readable()
	if err != nil {
		return core.Info{}, false
	}
	switch mime {
	case core.GIF, core.PNG:
		return info, mimes[mime]
	case core.APNG:
		return info, mimes[core.PNG]
	case core.WebP:
		return info, mimes[mime] && keyWebP != 0
	}
	return core.Info{}, false
}

// Animate implements core.Animator. The loop count is read from the
// file's header, whose meaning is the same for every format.
func (Backend) Animate(ctx context.Context, src *core.Source, r core.Request) (core.Animation, error) {
	if _, ok := (Backend{}).Animates(src.MIME); !ok {
		return nil, fmt.Errorf("imageio: cannot animate %s: %w", src.MIME, image.ErrFormat)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s, err := source(src)
	if err != nil {
		return nil, err
	}
	w, h, err := size(s)
	if err == nil {
		err = r.Check(w, h)
	}
	n := int(cgImageSourceGetCount(s))
	if err == nil && n == 0 {
		err = fmt.Errorf("imageio: the picture has no frames: %w", image.ErrFormat)
	}
	if err != nil {
		release(s)
		return nil, err
	}
	a := &animation{s: s, w: w, h: h, r: r, frames: n, props: framesKeys(src.MIME)}
	a.loops, _ = gocodec.Describe(src)
	a.tw, a.th = r.Size(w, h)
	return a, nil
}

// frameKeys are the keys of a format's frame properties: its dictionary
// and the delays in it, the unclamped one first.
type frameKeys struct{ dict, unclamped, delay uintptr }

func framesKeys(mime string) frameKeys {
	switch mime {
	case core.GIF:
		return frameKeys{keyGIF, keyGIFUnclampedDelay, keyGIFDelay}
	case core.PNG, core.APNG:
		return frameKeys{keyPNG, keyAPNGUnclampedDelay, keyAPNGDelay}
	}
	return frameKeys{keyWebP, keyWebPUnclampedDelay, keyWebPDelay}
}

type animation struct {
	s             uintptr
	w, h, tw, th  int
	r             core.Request
	frames, loops int
	props         frameKeys
	next          int
}

func (a *animation) Size() (int, int) { return a.tw, a.th }
func (a *animation) Frames() int      { return a.frames }
func (a *animation) Loops() int       { return a.loops }

func (a *animation) Rewind() error {
	a.next = 0
	return nil
}

func (a *animation) Close() error {
	release(a.s)
	a.s = 0
	return nil
}

func (a *animation) Next(ctx context.Context, dst *image.RGBA) (time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if a.next >= a.frames {
		return 0, io.EOF
	}
	img, err := thumbnail(a.s, a.next, a.w, a.h, a.r, false)
	if err != nil {
		return 0, fmt.Errorf("frame %d: %w", a.next, err)
	}
	defer release(img)
	clear(dst.Pix)
	if err := drawImage(dst, img); err != nil {
		return 0, err
	}
	d := a.delay(a.next)
	a.next++
	return d, nil
}

// delay reads the delay of frame i from its properties.
func (a *animation) delay(i int) time.Duration {
	props := cgImageSourceCopyPropertiesAtIndex(a.s, i, 0)
	if props == 0 {
		return 0
	}
	defer release(props)
	dict := cfDictionaryGetValue(props, a.props.dict)
	if dict == 0 {
		return 0
	}
	sec := numberAt(dict, a.props.unclamped)
	if sec <= 0 {
		sec = numberAt(dict, a.props.delay)
	}
	return time.Duration(sec * float64(time.Second)).Round(time.Millisecond)
}
