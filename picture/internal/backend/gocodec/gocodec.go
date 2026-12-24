// Package gocodec is the picture backend every platform has: the
// standard library's decoders and encoders, golang.org/x/image's WebP
// and BMP decoders, and this module's AVIF and HEIF packages, which
// decode with the video decoders (hardware first, then the platform's
// software ones, then Go's).
package gocodec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif" // registers GIF
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"sync"

	_ "golang.org/x/image/bmp"  // registers BMP
	_ "golang.org/x/image/webp" // registers WebP

	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/image/avif"
	"github.com/crychic-dev/mediacodec/image/heif"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// Name is the backend's name.
const Name = "go"

// Backend is the Go backend.
type Backend struct{}

// Name implements core.Backend.
func (Backend) Name() string { return Name }

var info = core.Info{Name: Name}

// Reads implements core.Backend. AVIF and HEIF count only where a video
// decoder for their pictures exists.
func (Backend) Reads(mime string) (core.Info, bool) {
	switch mime {
	case "", core.JPEG, core.PNG, core.APNG, core.GIF, core.WebP, core.BMP:
		return info, true
	case core.AVIF:
		return videoDecoder(mediacodec.AV1)
	case core.HEIC, core.HEIF:
		return videoDecoder(mediacodec.HEVC)
	}
	return core.Info{}, false
}

// Writes implements core.Backend.
func (Backend) Writes(mime string) (core.Info, bool) {
	return info, mime == core.JPEG || mime == core.PNG
}

var videoDecoders = map[mediacodec.Codec]func() (mediacodec.BackendInfo, bool){
	mediacodec.AV1:  sync.OnceValues(func() (mediacodec.BackendInfo, bool) { return openVideoDecoder(mediacodec.AV1) }),
	mediacodec.HEVC: sync.OnceValues(func() (mediacodec.BackendInfo, bool) { return openVideoDecoder(mediacodec.HEVC) }),
}

// openVideoDecoder opens and closes a decoder for c the way the AVIF and
// HEIF packages do, because only opening tells whether a platform's
// software decoder takes c.
func openVideoDecoder(c mediacodec.Codec) (mediacodec.BackendInfo, bool) {
	d, err := mediacodec.NewDecoder(context.Background(), c, mediacodec.WithOutputFormat(mediacodec.RGBA), mediacodec.WithDecodeOrder())
	if err != nil {
		return mediacodec.BackendInfo{}, false
	}
	defer d.Close()
	return d.Backend(), true
}

// videoDecoder reports the decoder the AVIF or HEIF package would open
// for c, as the Info of the Go backend for that format.
func videoDecoder(c mediacodec.Codec) (core.Info, bool) {
	b, ok := videoDecoders[c]()
	if !ok {
		return core.Info{}, false
	}
	return core.Info{Name: Name, Hardware: b.Hardware, Device: b.Device}, true
}

// Probe implements core.Backend.
func (Backend) Probe(ctx context.Context, src *core.Source) (int, int, error) {
	r, closeFn, err := open(src)
	if err != nil {
		return 0, 0, err
	}
	defer closeFn()
	cfg, _, err := image.DecodeConfig(r)
	if err != nil {
		return 0, 0, err
	}
	if src.MIME == core.JPEG && core.JPEGOrientation(src.Header) >= 5 {
		return cfg.Height, cfg.Width, nil
	}
	return cfg.Width, cfg.Height, nil
}

// open returns a reader of src from its start, reading a file's header
// from memory.
func open(src *core.Source) (io.Reader, func(), error) {
	if src.Path == "" {
		data, _ := src.Bytes()
		return bytes.NewReader(data), func() {}, nil
	}
	f, err := os.Open(src.Path)
	if err != nil {
		return nil, nil, err
	}
	if _, err := f.Seek(int64(len(src.Header)), io.SeekStart); err != nil {
		f.Close()
		return nil, nil, err
	}
	return io.MultiReader(bytes.NewReader(src.Header), f), func() { f.Close() }, nil
}

// Decode implements core.Backend.
func (Backend) Decode(ctx context.Context, src *core.Source, r core.Request) (*image.RGBA, error) {
	data, err := src.Bytes()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch src.MIME {
	case core.AVIF:
		img, _, err := avif.DecodeBytesWithLimits(data, avif.Limits{MaxPixels: maxPixels(r)})
		return img, tooLarge(err, avif.ErrTooLarge)
	case core.HEIC, core.HEIF:
		img, _, err := heif.DecodeBytesWithLimits(data, heif.Limits{MaxPixels: maxPixels(r)})
		return img, tooLarge(err, heif.ErrTooLarge)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if err := r.Check(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if format == "gif" {
		// A GIF's first frame may cover part of the logical screen only.
		canvas := image.NewRGBA(image.Rect(0, 0, cfg.Width, cfg.Height))
		draw.Draw(canvas, canvas.Rect, img, image.Point{}, draw.Src)
		return canvas, nil
	}
	rgba := core.ToRGBA(img)
	if format == "jpeg" {
		rgba = core.Orient(rgba, core.JPEGOrientation(data))
	}
	return rgba, nil
}

// maxPixels converts r's limit to the int the HEIF packages take.
func maxPixels(r core.Request) int {
	return int(min(r.MaxPixels, math.MaxInt))
}

// tooLarge returns err, making a refusal by the HEIF packages' limits
// match core.ErrTooLarge.
func tooLarge(err, theirs error) error {
	if errors.Is(err, theirs) {
		return fmt.Errorf("%w: %w", core.ErrTooLarge, err)
	}
	return err
}

// Encode implements core.Backend.
func (Backend) Encode(ctx context.Context, img *image.RGBA, mime string, quality int) ([]byte, error) {
	var buf bytes.Buffer
	var err error
	switch mime {
	case core.JPEG:
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
	case core.PNG:
		err = png.Encode(&buf, img)
	default:
		return nil, fmt.Errorf("picture: %s cannot write %s", Name, mime)
	}
	return buf.Bytes(), err
}
