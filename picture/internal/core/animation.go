package core

import (
	"context"
	"image"
	"time"
)

// Animator is a Backend that also plays animated pictures frame by frame.
type Animator interface {
	// Animates reports whether the backend plays pictures of the
	// canonical media type mime, and the Info it plays them with.
	Animates(mime string) (Info, bool)
	// Animate opens src for playing. It returns an error wrapping
	// ErrTooLarge, before decoding a frame, for a canvas over
	// r.MaxPixels.
	Animate(ctx context.Context, src *Source, r Request) (Animation, error)
}

// Animation is an animated picture a backend plays.
type Animation interface {
	// Size is the size of the frames Next writes: the upright canvas,
	// scaled down toward the request as far as the backend can (the
	// caller shrinks the rest).
	Size() (width, height int)
	// Frames is the number of frames, or 0 when the backend cannot tell
	// before playing them.
	Frames() int
	// Loops is how many times the animation plays; 0 means forever.
	Loops() int
	// Next writes the next frame, composited onto the canvas, into dst
	// (of Size, at the origin) and returns how long the file says it
	// shows. It returns io.EOF after the last frame.
	Next(ctx context.Context, dst *image.RGBA) (time.Duration, error)
	// Rewind makes the first frame the next.
	Rewind() error
	// Close frees the native resources.
	Close() error
}
