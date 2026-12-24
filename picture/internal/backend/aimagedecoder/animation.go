//go:build android || mediacodec_typecheck

package aimagedecoder

import (
	"context"
	"fmt"
	"image"
	"io"
	"math"
	"runtime"
	"time"
	"unsafe"

	"github.com/crychic-dev/mediacodec/picture/internal/backend/gocodec"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

const (
	decoderFinished = -10           // ANDROID_IMAGE_DECODER_FINISHED
	repeatForever   = math.MaxInt32 // ANDROID_IMAGE_DECODER_INFINITE
)

// Animates implements core.Animator. AImageDecoder plays GIF and WebP
// animations from Android 12 (API 31), blending each frame onto the
// previous one in the caller's buffer; its PNG decoder shows an APNG's
// default image only.
func (Backend) Animates(mime string) (core.Info, bool) {
	if load() != nil || !animates {
		return core.Info{}, false
	}
	return info, mime == core.GIF || mime == core.WebP || mime == core.PNG
}

// Animate implements core.Animator.
func (Backend) Animate(ctx context.Context, src *core.Source, r core.Request) (core.Animation, error) {
	if _, ok := (Backend{}).Animates(src.MIME); !ok {
		return nil, fmt.Errorf("aimagedecoder: cannot animate %s: %w", src.MIME, image.ErrFormat)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	decoder, w, h, free, err := openDecoder(src)
	if err != nil {
		return nil, err
	}
	a := &animation{decoder: decoder, free: free, animated: isAnimated(decoder)}
	err = r.Check(w, h)
	if err == nil {
		a.w, a.h, err = configure(decoder, w, h, r)
	}
	if err != nil {
		free()
		return nil, err
	}
	a.stride = max(int(getMinimumStride(decoder)), 4*a.w)
	a.buf = make([]byte, a.stride*a.h)
	a.info = frameInfoCreate()
	switch n := getRepeatCount(decoder); {
	case n == repeatForever:
		a.loops = 0
	case n >= 0:
		a.loops = int(n) + 1
	default:
		a.loops = 1
	}
	_, a.frames = gocodec.Describe(src)
	return a, nil
}

type animation struct {
	decoder, info uintptr
	free          func()
	animated      bool
	w, h, stride  int
	// buf holds the frame decoded last, which the next one is blended
	// onto.
	buf           []byte
	loops, frames int
	started       bool
}

func (a *animation) Size() (int, int) { return a.w, a.h }
func (a *animation) Frames() int      { return a.frames }
func (a *animation) Loops() int       { return a.loops }

func (a *animation) Next(ctx context.Context, dst *image.RGBA) (time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if a.started {
		if !a.animated {
			return 0, io.EOF
		}
		switch code := advanceFrame(a.decoder); code {
		case decoderSuccess:
		case decoderFinished:
			return 0, io.EOF
		default:
			return 0, decoderError("advance", code)
		}
	}
	a.started = true
	var delay time.Duration
	if getFrameInfo(a.decoder, a.info) == decoderSuccess {
		delay = time.Duration(frameInfoDuration(a.info))
	}
	var pin runtime.Pinner
	pin.Pin(&a.buf[0])
	code := decodeImage(a.decoder, unsafe.Pointer(&a.buf[0]), uintptr(a.stride), uintptr(len(a.buf)))
	pin.Unpin()
	if code != decoderSuccess {
		return 0, decoderError("decode", code)
	}
	for y := range a.h {
		copy(dst.Pix[y*dst.Stride:y*dst.Stride+4*a.w], a.buf[y*a.stride:])
	}
	return delay, nil
}

func (a *animation) Rewind() error {
	if a.animated {
		if code := rewind(a.decoder); code != decoderSuccess {
			return decoderError("rewind", code)
		}
	}
	clear(a.buf)
	a.started = false
	return nil
}

func (a *animation) Close() error {
	frameInfoDelete(a.info)
	a.free()
	return nil
}
