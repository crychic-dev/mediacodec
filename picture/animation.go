package picture

import (
	"context"
	"errors"
	"fmt"
	"image"
	"time"

	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// minDelay and shortDelay follow browsers, which show a frame whose
// delay is minDelay or less for shortDelay: many GIFs ask for 0 or 10 ms
// and were made to play at the speed browsers gave them.
const (
	minDelay   = 10 * time.Millisecond
	shortDelay = 100 * time.Millisecond
)

// Animation plays an animated GIF, APNG or WebP picture one frame at a
// time, holding one canvas rather than every frame. A still picture of
// these formats plays as one frame. Its methods are for one goroutine at
// a time.
type Animation struct {
	anim core.Animation
	info BackendInfo
	w, h int
	// scratch holds the backend's frame when it is larger than w x h.
	scratch *image.RGBA
	closed  bool
}

var errClosed = errors.New("picture: the animation is closed")

// OpenAnimation opens the animated picture data holds for playing with
// the first backend that animates its format, scaled to fit o.MaxEdge.
// It returns an error wrapping ErrTooLarge for a canvas over o.MaxPixels.
func OpenAnimation(ctx context.Context, data []byte, o DecodeOptions) (*Animation, error) {
	if len(data) == 0 {
		return nil, errEmpty
	}
	return animate(ctx, backends(), core.FromBytes(data), o.request())
}

// OpenAnimationFile is OpenAnimation for the picture in the file at
// path. Backends that open files themselves keep its bytes out of Go's
// heap.
func OpenAnimationFile(ctx context.Context, path string, o DecodeOptions) (*Animation, error) {
	src, err := core.FromFile(path)
	if err != nil {
		return nil, err
	}
	if len(src.Header) == 0 {
		return nil, errEmpty
	}
	return animate(ctx, backends(), src, o.request())
}

// Animators returns the backends on this machine that play animated
// pictures of mimeType, in the order OpenAnimation tries them.
func Animators(mimeType string) []BackendInfo {
	return infos(animators(backends(), core.Canonical(mimeType)))
}

func animators(bs []core.Backend, mime string) []candidate {
	var out []candidate
	for _, b := range bs {
		if a, ok := b.(core.Animator); ok {
			if info, ok := a.Animates(mime); ok {
				out = append(out, candidate{b, info})
			}
		}
	}
	return out
}

func animate(ctx context.Context, bs []core.Backend, src *core.Source, r core.Request) (*Animation, error) {
	var errs []error
	for _, c := range animators(bs, src.MIME) {
		anim, err := c.backend.(core.Animator).Animate(ctx, src, r)
		if err == nil {
			bw, bh := anim.Size()
			w, h := r.Size(bw, bh)
			a := &Animation{anim: anim, info: c.info, w: w, h: h}
			if w != bw || h != bh {
				a.scratch = image.NewRGBA(image.Rect(0, 0, bw, bh))
			}
			return a, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, ErrTooLarge) {
			return nil, err
		}
		errs = append(errs, fmt.Errorf("%s: %w", c.backend.Name(), err))
	}
	if len(errs) == 0 {
		mime := src.MIME
		if mime == "" {
			mime = "this format"
		}
		return nil, fmt.Errorf("picture: no backend animates %s: %w", mime, image.ErrFormat)
	}
	return nil, fmt.Errorf("picture: %w", errors.Join(errs...))
}

// Backend reports the backend that plays the animation.
func (a *Animation) Backend() BackendInfo { return a.info }

// Size returns the size of the frames: the canvas, upright and scaled
// to fit DecodeOptions.MaxEdge.
func (a *Animation) Size() (width, height int) { return a.w, a.h }

// FrameCount returns the number of frames, or 0 when the backend cannot
// tell before playing them.
func (a *Animation) FrameCount() int { return a.anim.Frames() }

// LoopCount returns how many times the animation plays; 0 means forever.
// A still picture plays once.
func (a *Animation) LoopCount() int { return a.anim.Loops() }

// Next returns the next frame, composited onto the canvas (disposal and
// blending applied), as Decode returns pictures, and how long to show
// it. Delays of 10 ms or less show for 100 ms, as in browsers. The frame
// is written into dst when its bounds are the rectangle from the origin
// to Size, so that playback can reuse one buffer; otherwise Next
// allocates one. Next returns io.EOF after the last frame; Rewind starts
// again.
func (a *Animation) Next(ctx context.Context, dst *image.RGBA) (*image.RGBA, time.Duration, error) {
	if a.closed {
		return nil, 0, errClosed
	}
	if dst == nil || dst.Rect != image.Rect(0, 0, a.w, a.h) {
		dst = image.NewRGBA(image.Rect(0, 0, a.w, a.h))
	}
	out := dst
	if a.scratch != nil {
		out = a.scratch
	}
	d, err := a.anim.Next(ctx, out)
	if err != nil {
		return nil, 0, err
	}
	if a.scratch != nil {
		core.ShrinkInto(dst, a.scratch)
	}
	if d <= minDelay {
		d = shortDelay
	}
	return dst, d, nil
}

// Rewind makes the first frame the next one Next returns.
func (a *Animation) Rewind() error {
	if a.closed {
		return errClosed
	}
	return a.anim.Rewind()
}

// Close releases the backend's resources. Calling it again does nothing.
func (a *Animation) Close() error {
	if a.closed {
		return nil
	}
	a.closed = true
	return a.anim.Close()
}
