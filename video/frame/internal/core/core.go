// Package core holds the shared types and helpers for video/frame backends.
package core

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"time"

	"github.com/crychic-dev/mediacodec/video"
)

// BackendInfo describes the backend that decoded a frame.
type BackendInfo = video.BackendInfo

var (
	// ErrNoVideo is matched by errors.Is when a file has no video track a
	// backend could decode.
	ErrNoVideo = errors.New("videoframe: no decodable video")
	// ErrTooLarge is matched by errors.Is when a video's picture is
	// larger than MaxPixels.
	ErrTooLarge = errors.New("videoframe: the picture is larger than MaxPixels")
)

// Request carries per-call frame extraction limits.
type Request struct {
	MaxEdge   int
	MaxPixels int
}

// CheckSize refuses a picture larger than r.MaxPixels, or without a size.
func (r Request) CheckSize(w, h int) error {
	if w <= 0 || h <= 0 {
		return fmt.Errorf("%w: picture of %dx%d", ErrNoVideo, w, h)
	}
	if int64(w)*int64(h) > int64(max(r.MaxPixels, 0)) || w > math.MaxInt32 || h > math.MaxInt32 {
		return fmt.Errorf("%w: %dx%d", ErrTooLarge, w, h)
	}
	return nil
}

// Picture is what a backend decoded.
type Picture struct {
	Img *image.RGBA
	// Rotation (clockwise degrees) and Mirror (left to right, before the
	// rotation) are still to be applied to Img.
	Rotation int
	Mirror   bool
	// Width and Height are the display size, upright; 0 means Img's
	// size after the rotation.
	Width, Height int
	Duration      time.Duration
	// At is the frame's presentation time.
	At   time.Duration
	Info BackendInfo
}

// Backend extracts one frame from a video file.
type Backend struct {
	Name    string
	Extract func(ctx context.Context, path string, req Request) (Picture, error)
}

// Target is where the frame is taken from in a video of the given length.
func Target(length time.Duration) time.Duration { return max(length/10, 0) }
