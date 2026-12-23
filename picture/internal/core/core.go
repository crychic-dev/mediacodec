// Package core holds what the picture backends share: the backend
// interface, the source of a picture, format sniffing, size arithmetic
// and pixel helpers.
package core

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"sync"

	"github.com/crychic-dev/mediacodec/internal/codec"
)

// Info describes a backend as the public package reports it, with the
// type the video and audio coders report theirs in.
type Info = codec.BackendInfo

// Backend decodes and encodes still pictures through one platform API.
type Backend interface {
	Name() string
	// Reads reports whether the backend decodes pictures of the canonical
	// media type mime ("" for an unknown format: the backend may still
	// try) and the Info it decodes them with.
	Reads(mime string) (Info, bool)
	// Writes is Reads for encoding; mime is image/jpeg or image/png.
	Writes(mime string) (Info, bool)
	// Probe returns the upright size of the picture without decoding
	// its pixels.
	Probe(ctx context.Context, src *Source) (width, height int, err error)
	// Decode returns the first frame upright, premultiplied and in sRGB,
	// no larger than r.MaxEdge allows (the caller shrinks a bigger
	// result). It returns an error wrapping ErrTooLarge, before
	// allocating the pixels, for a picture over r.MaxPixels.
	Decode(ctx context.Context, src *Source, r Request) (*image.RGBA, error)
	// Encode writes img as mime at quality (1 to 100, JPEG only).
	Encode(ctx context.Context, img *image.RGBA, mime string, quality int) ([]byte, error)
}

// Request bounds a decode.
type Request struct {
	// MaxEdge is the longest edge of the result; 0 keeps the full size.
	MaxEdge int
	// MaxPixels bounds the stored picture (width times height).
	MaxPixels int64
}

// ErrTooLarge is wrapped by the error for a picture over Request.MaxPixels.
var ErrTooLarge = errors.New("picture: the picture exceeds the pixel limit")

// Check refuses a w x h picture without pixels or over r.MaxPixels.
func (r Request) Check(w, h int) error {
	if w <= 0 || h <= 0 {
		return fmt.Errorf("picture: %dx%d picture has no pixels: %w", w, h, image.ErrFormat)
	}
	if int64(w) > r.MaxPixels/int64(h) {
		return fmt.Errorf("%w: %dx%d is over %d pixels", ErrTooLarge, w, h, r.MaxPixels)
	}
	return nil
}

// Size returns the size a w x h upright picture decodes to under r.
func (r Request) Size(w, h int) (int, int) { return Fit(w, h, r.MaxEdge) }

// Fit returns the size of a w x h picture scaled down so that neither
// edge exceeds maxEdge, keeping the aspect ratio; maxEdge 0 keeps it.
func Fit(w, h, maxEdge int) (int, int) {
	if maxEdge <= 0 || (w <= maxEdge && h <= maxEdge) {
		return w, h
	}
	if w >= h {
		return maxEdge, max(1, int(math.Round(float64(h)*float64(maxEdge)/float64(w))))
	}
	return max(1, int(math.Round(float64(w)*float64(maxEdge)/float64(h)))), maxEdge
}

// headerSize is how much of a file Source reads to sniff its format and
// find a JPEG's orientation: the Exif segment is at most 64 KiB and comes
// first or after the JFIF one.
const headerSize = 80 << 10

// Source is the picture a call decodes: bytes in memory or a file. A
// backend that reads files itself uses Path; Bytes reads the file once
// for the others.
type Source struct {
	Path string
	// MIME is the canonical media type Sniff found, or "".
	MIME   string
	Header []byte

	once sync.Once
	data []byte
	err  error
}

// FromBytes returns the source for data.
func FromBytes(data []byte) *Source {
	s := &Source{Header: data[:min(len(data), headerSize)], MIME: Sniff(data)}
	s.once.Do(func() { s.data = data })
	return s
}

// FromFile returns the source for the file at path, reading its header.
func FromFile(path string) (*Source, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	header := make([]byte, headerSize)
	n, err := io.ReadFull(f, header)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, err
	}
	return &Source{Path: path, Header: header[:n], MIME: Sniff(header[:n])}, nil
}

// Bytes returns the encoded picture.
func (s *Source) Bytes() ([]byte, error) {
	s.once.Do(func() { s.data, s.err = os.ReadFile(s.Path) })
	return s.data, s.err
}
