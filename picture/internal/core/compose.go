package core

import (
	"image"
	"image/draw"
)

// Disposal is what becomes of a frame's area before the next frame of
// an animation is drawn.
type Disposal uint8

const (
	// DisposeNone keeps the frame.
	DisposeNone Disposal = iota
	// DisposeBackground clears the frame's area to transparent, as
	// browsers do for GIF's "restore to background" too.
	DisposeBackground
	// DisposePrevious restores the area to what it was before the frame.
	DisposePrevious
)

// Compositor builds the canvas of an animation from frames that may
// cover part of it, for backends whose native decoder hands out frames
// as stored.
type Compositor struct {
	canvas *image.RGBA
	// last is the area of the frame drawn last, clipped to the canvas,
	// and dispose what becomes of it.
	last    image.Rectangle
	dispose Disposal
	// saved holds the pixels of last as they were before that frame,
	// when dispose is DisposePrevious.
	saved []byte
}

// NewCompositor returns a compositor with a transparent w x h canvas.
func NewCompositor(w, h int) *Compositor {
	return &Compositor{canvas: image.NewRGBA(image.Rect(0, 0, w, h))}
}

// Canvas returns the canvas, which holds the frame drawn last.
func (c *Compositor) Canvas() *image.RGBA { return c.canvas }

// Reset clears the canvas for playing from the first frame.
func (c *Compositor) Reset() {
	clear(c.canvas.Pix)
	c.last, c.dispose = image.Rectangle{}, DisposeNone
}

// Draw disposes of the previous frame and draws frame with its top left
// corner at at, over the canvas (over) or replacing what is under it.
// dispose is what becomes of its area before the next frame. Parts
// outside the canvas are dropped.
func (c *Compositor) Draw(frame image.Image, at image.Point, over bool, dispose Disposal) {
	switch c.dispose {
	case DisposeBackground:
		fill(c.canvas, c.last, nil)
	case DisposePrevious:
		fill(c.canvas, c.last, c.saved)
	}
	b := frame.Bounds()
	r := image.Rectangle{Min: at, Max: at.Add(b.Size())}.Intersect(c.canvas.Rect)
	if dispose == DisposePrevious {
		c.saved = c.saved[:0]
		for y := r.Min.Y; y < r.Max.Y; y++ {
			i := c.canvas.PixOffset(r.Min.X, y)
			c.saved = append(c.saved, c.canvas.Pix[i:i+4*r.Dx()]...)
		}
	}
	op := draw.Src
	if over {
		op = draw.Over
	}
	if !r.Empty() {
		draw.Draw(c.canvas, r, frame, b.Min.Add(r.Min.Sub(at)), op)
	}
	c.last, c.dispose = r, dispose
}

// fill sets the pixels of r to rows of pix, or to transparent for nil.
func fill(img *image.RGBA, r image.Rectangle, pix []byte) {
	n := 4 * r.Dx()
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := img.Pix[img.PixOffset(r.Min.X, y):][:n]
		if pix == nil {
			clear(row)
			continue
		}
		copy(row, pix[:n])
		pix = pix[n:]
	}
}
