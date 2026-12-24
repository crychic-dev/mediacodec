package gocodec

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"time"

	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// sequence is an animated picture's frames, indexed without decoding
// them. A still picture is one frame.
type sequence struct {
	w, h int
	// loops is how many times the animation plays, 0 for forever.
	loops  int
	frames []frame
	// complete is whether the index reached the end of the file.
	complete bool
}

// frame is one frame of a sequence as stored: a w x h picture placed at
// at on the canvas.
type frame struct {
	at      image.Point
	w, h    int
	delay   time.Duration
	over    bool
	dispose core.Disposal
	decode  func() (image.Image, error)
}

var errNoFrames = fmt.Errorf("picture: the animation has no frames: %w", image.ErrFormat)

// index parses the frames of data, a picture of the canonical media type
// mime. A truncated file yields the frames it holds whole.
func index(mime string, data []byte) (*sequence, error) {
	switch mime {
	case core.GIF:
		return indexGIF(data)
	case core.PNG, core.APNG:
		return indexPNG(data)
	case core.WebP:
		return indexWebP(data)
	}
	return nil, fmt.Errorf("picture: %s does not animate %q: %w", Name, mime, image.ErrFormat)
}

// Describe returns how many times the animation in src plays (0 for
// forever) and its number of frames, 0 when it cannot tell, for
// backends whose platform does not say. It reads the bytes of a source
// in memory and only the header of a file.
func Describe(src *core.Source) (loops, frames int) {
	data := src.Header
	if src.Path == "" {
		data, _ = src.Bytes()
	}
	s, err := index(src.MIME, data)
	if err != nil {
		return 1, 0
	}
	if s.complete {
		frames = len(s.frames)
	}
	return s.loops, frames
}

// Animates implements core.Animator.
func (Backend) Animates(mime string) (core.Info, bool) {
	switch mime {
	case core.GIF, core.PNG, core.APNG, core.WebP:
		return info, true
	}
	return core.Info{}, false
}

// Animate implements core.Animator. It keeps the encoded picture in
// memory and decodes one frame at a time onto a canvas of its own.
func (Backend) Animate(ctx context.Context, src *core.Source, r core.Request) (core.Animation, error) {
	data, err := src.Bytes()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s, err := index(src.MIME, data)
	if err != nil {
		return nil, err
	}
	if err := r.Check(s.w, s.h); err != nil {
		return nil, err
	}
	if len(s.frames) == 0 {
		return nil, errNoFrames
	}
	for _, f := range s.frames {
		if f.w == 0 || f.h == 0 {
			continue
		}
		if err := r.Check(f.w, f.h); err != nil {
			return nil, err
		}
	}
	return &animation{s: s, c: core.NewCompositor(s.w, s.h)}, nil
}

type animation struct {
	s    *sequence
	c    *core.Compositor
	next int
}

func (a *animation) Size() (int, int) { return a.s.w, a.s.h }
func (a *animation) Frames() int      { return len(a.s.frames) }
func (a *animation) Loops() int       { return a.s.loops }
func (a *animation) Close() error     { return nil }

func (a *animation) Rewind() error {
	a.next = 0
	a.c.Reset()
	return nil
}

func (a *animation) Next(ctx context.Context, dst *image.RGBA) (time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if a.next >= len(a.s.frames) {
		return 0, io.EOF
	}
	f := a.s.frames[a.next]
	img, err := f.decode()
	if err != nil {
		return 0, fmt.Errorf("picture: frame %d: %w", a.next, err)
	}
	if img.Bounds().Dx() != f.w || img.Bounds().Dy() != f.h {
		return 0, fmt.Errorf("picture: frame %d is %v, its header says %dx%d: %w", a.next, img.Bounds().Size(), f.w, f.h, image.ErrFormat)
	}
	a.c.Draw(img, f.at, f.over, f.dispose)
	a.next++
	core.ShrinkInto(dst, a.c.Canvas())
	return f.delay, nil
}

var errTruncated = errors.New("truncated")
