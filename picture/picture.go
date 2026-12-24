// Package picture decodes and encodes still pictures with the image codecs
// of the platform, falling back to Go's own:
//
//	img, backend, err := picture.Decode(ctx, data, picture.DecodeOptions{MaxEdge: 512})
//	out, _, err := picture.Encode(ctx, img, picture.EncodeOptions{Format: picture.JPEG, Quality: 85})
//
// Decode returns the first frame of a picture upright (with its EXIF or
// HEIF orientation applied), in sRGB, as an *image.RGBA (premultiplied
// alpha) scaled down to fit DecodeOptions.MaxEdge. It refuses a picture
// over DecodeOptions.MaxPixels with an error wrapping ErrTooLarge before
// decoding its pixels. Probe returns the upright size without decoding.
//
// Each call tries the platform's backend for the format first and the Go
// backend after it, moving on when one fails; a refusal for size and a
// cancelled context end the call. The backends are:
//
//   - imageio (macOS, iOS): ImageIO.
//   - wic (Windows): the Windows Imaging Component and its installed
//     codecs (HEIF, WebP and AVIF come from Microsoft Store extensions).
//   - aimagedecoder (Android 11 and later): the NDK's AImageDecoder and
//     AndroidBitmap_compress; on Android 9 and 10 the Go backend serves.
//   - glycin (Linux): GNOME's sandboxed image loaders through
//     libglycin-2, found at run time; its loaders are found through
//     XDG_DATA_DIRS.
//   - webcodecs (browsers): WebCodecs' ImageDecoder, and an
//     OffscreenCanvas to encode.
//   - go (everywhere): JPEG, PNG (an APNG's default image), GIF, WebP,
//     BMP, and AVIF and HEIF through the packages image/avif and
//     image/heif, which use the video decoders of package mediacodec.
//
// OpenAnimation plays an animated GIF, APNG or WebP picture one
// composited frame at a time through the backends that animate it, in
// the same order; Animators lists them.
//
// Decode and Encode report the backend that served the call. Decoders and
// Encoders list the backends for a format in the order they are tried.
// Set MEDIACODEC_IMAGE_BACKENDS to a comma-separated list of backend
// names (for example "go" or "glycin,go") to restrict and reorder them.
package picture

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"strings"

	"github.com/crychic-dev/mediacodec/picture/internal/backend/gocodec"
	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// BackendInfo describes a backend: its Name as MEDIACODEC_IMAGE_BACKENDS
// names it, whether it uses a hardware engine for the format, and that
// engine's Device when the backend says. It is mediacodec.BackendInfo.
type BackendInfo = core.Info

// ErrTooLarge is wrapped by the error for a picture over
// DecodeOptions.MaxPixels.
var ErrTooLarge = core.ErrTooLarge

// DefaultMaxPixels is the limit a zero DecodeOptions.MaxPixels stands for:
// 12032 x 9024, the largest picture a 108-megapixel phone camera takes.
const DefaultMaxPixels = 12032 * 9024

// DecodeOptions control Decode and DecodeFile.
type DecodeOptions struct {
	// MaxEdge bounds the longer edge of the result, which keeps the
	// picture's aspect ratio; 0 keeps the full size.
	MaxEdge int
	// MaxPixels bounds the width times the height of the stored picture;
	// 0 means DefaultMaxPixels.
	MaxPixels int64
}

func (o DecodeOptions) request() core.Request {
	r := core.Request{MaxEdge: o.MaxEdge, MaxPixels: o.MaxPixels}
	if r.MaxPixels <= 0 {
		r.MaxPixels = DefaultMaxPixels
	}
	return r
}

// Format is an encoded picture format.
type Format int

const (
	// PNG is lossless and keeps transparency.
	PNG Format = iota
	// JPEG is lossy and opaque.
	JPEG
)

// MIME returns the format's media type.
func (f Format) MIME() string {
	if f == JPEG {
		return core.JPEG
	}
	return core.PNG
}

// EncodeOptions control Encode.
type EncodeOptions struct {
	Format Format
	// Quality is JPEG's, from 1 to 100; 0 means 75, as image/jpeg's
	// default.
	Quality int
}

// backendsEnv names the environment variable that restricts the backends
// and sets their order, as MEDIACODEC_BACKENDS does for video.
const backendsEnv = "MEDIACODEC_IMAGE_BACKENDS"

// backends returns the backends to try, honouring backendsEnv.
func backends() []core.Backend {
	all := append(platform[:len(platform):len(platform)], gocodec.Backend{})
	return selectBackends(all, os.Getenv(backendsEnv))
}

// selectBackends picks the backends named in list, in its order. Names
// that match no backend are ignored; an empty list keeps all.
func selectBackends(all []core.Backend, list string) []core.Backend {
	if strings.TrimSpace(list) == "" {
		return all
	}
	var out []core.Backend
	seen := map[string]bool{}
	for name := range strings.SplitSeq(list, ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		if seen[name] {
			continue
		}
		seen[name] = true
		for _, b := range all {
			if b.Name() == name {
				out = append(out, b)
			}
		}
	}
	return out
}

// candidate is a backend and the Info it serves a format with.
type candidate struct {
	backend core.Backend
	info    core.Info
}

// readers returns the backends that decode the canonical media type mime,
// in the order they are tried.
func readers(bs []core.Backend, mime string) []candidate {
	var out []candidate
	for _, b := range bs {
		for _, t := range core.Readers(mime) {
			if info, ok := b.Reads(t); ok {
				out = append(out, candidate{b, info})
				break
			}
		}
	}
	return out
}

// Decoders returns the backends on this machine that decode pictures of
// mimeType, in the order Decode tries them. It may load libraries and
// probe the video decoders on its first call.
func Decoders(mimeType string) []BackendInfo {
	return infos(readers(backends(), core.Canonical(mimeType)))
}

// Encoders returns the backends that encode pictures of mimeType
// (image/jpeg or image/png), in the order Encode tries them.
func Encoders(mimeType string) []BackendInfo {
	return infos(writers(backends(), core.Canonical(mimeType)))
}

func writers(bs []core.Backend, mime string) []candidate {
	var out []candidate
	for _, b := range bs {
		if info, ok := b.Writes(mime); ok {
			out = append(out, candidate{b, info})
		}
	}
	return out
}

func infos(cs []candidate) []BackendInfo {
	out := make([]BackendInfo, len(cs))
	for i, c := range cs {
		out[i] = c.info
	}
	return out
}

// Probe returns the upright size in pixels of the picture data holds
// without decoding its pixels.
func Probe(ctx context.Context, data []byte) (width, height int, err error) {
	if len(data) == 0 {
		return 0, 0, errEmpty
	}
	return probe(ctx, backends(), core.FromBytes(data))
}

// ProbeFile is Probe for the picture in the file at path. Backends that
// open files themselves read only what they need of it.
func ProbeFile(ctx context.Context, path string) (width, height int, err error) {
	src, err := core.FromFile(path)
	if err != nil {
		return 0, 0, err
	}
	if len(src.Header) == 0 {
		return 0, 0, errEmpty
	}
	return probe(ctx, backends(), src)
}

var errEmpty = fmt.Errorf("picture: no data: %w", image.ErrFormat)

// probeHeaderFirst reports formats whose dimensions gocodec.Probe reads
// directly from header bytes without decoding pixels or crossing a process
// boundary.
func probeHeaderFirst(mime string) bool {
	switch mime {
	case core.JPEG, core.PNG, core.APNG, core.GIF, core.WebP, core.BMP:
		return true
	}
	return false
}

func probe(ctx context.Context, bs []core.Backend, src *core.Source) (int, int, error) {
	cs := readers(bs, src.MIME)
	if probeHeaderFirst(src.MIME) {
		for i, c := range cs {
			if c.backend.Name() == gocodec.Name {
				if i > 0 {
					reordered := make([]candidate, 0, len(cs))
					reordered = append(reordered, c)
					reordered = append(reordered, cs[:i]...)
					reordered = append(reordered, cs[i+1:]...)
					cs = reordered
				}
				break
			}
		}
	}
	var errs []error
	for _, c := range cs {
		w, h, err := c.backend.Probe(ctx, src)
		if err == nil {
			return w, h, nil
		}
		if ctx.Err() != nil {
			return 0, 0, ctx.Err()
		}
		errs = append(errs, fmt.Errorf("%s: %w", c.backend.Name(), err))
	}
	return 0, 0, failed(src.MIME, errs)
}

// failed is the error of a call no backend served.
func failed(mime string, errs []error) error {
	if len(errs) == 0 {
		if mime == "" {
			mime = "this format"
		}
		return fmt.Errorf("picture: no backend reads %s: %w", mime, image.ErrFormat)
	}
	return fmt.Errorf("picture: %w", errors.Join(errs...))
}

// Decode decodes the first frame of the picture data holds, upright, in
// sRGB and scaled to fit o.MaxEdge, and reports the backend that did.
func Decode(ctx context.Context, data []byte, o DecodeOptions) (*image.RGBA, BackendInfo, error) {
	if len(data) == 0 {
		return nil, BackendInfo{}, errEmpty
	}
	return decode(ctx, backends(), core.FromBytes(data), o.request())
}

// DecodeFile is Decode for the picture in the file at path. Backends that
// open files themselves keep its bytes out of Go's heap.
func DecodeFile(ctx context.Context, path string, o DecodeOptions) (*image.RGBA, BackendInfo, error) {
	src, err := core.FromFile(path)
	if err != nil {
		return nil, BackendInfo{}, err
	}
	if len(src.Header) == 0 {
		return nil, BackendInfo{}, errEmpty
	}
	return decode(ctx, backends(), src, o.request())
}

func decode(ctx context.Context, bs []core.Backend, src *core.Source, r core.Request) (*image.RGBA, BackendInfo, error) {
	var errs []error
	for _, c := range readers(bs, src.MIME) {
		img, err := c.backend.Decode(ctx, src, r)
		if err == nil && img == nil {
			err = errors.New("no picture")
		}
		if err == nil {
			img = core.ToRGBA(img)
			w, h := img.Rect.Dx(), img.Rect.Dy()
			if fw, fh := r.Size(w, h); fw != w || fh != h {
				img = core.Shrink(img, fw, fh)
			}
			return img, c.info, nil
		}
		if ctx.Err() != nil {
			return nil, BackendInfo{}, ctx.Err()
		}
		if errors.Is(err, ErrTooLarge) {
			return nil, BackendInfo{}, err
		}
		errs = append(errs, fmt.Errorf("%s: %w", c.backend.Name(), err))
	}
	return nil, BackendInfo{}, failed(src.MIME, errs)
}

// Encode encodes img as o.Format and reports the backend that did.
func Encode(ctx context.Context, img image.Image, o EncodeOptions) ([]byte, BackendInfo, error) {
	return encode(ctx, backends(), img, o)
}

func encode(ctx context.Context, bs []core.Backend, img image.Image, o EncodeOptions) ([]byte, BackendInfo, error) {
	if img == nil || img.Bounds().Empty() {
		return nil, BackendInfo{}, errors.New("picture: no picture to encode")
	}
	quality := o.Quality
	if quality == 0 {
		quality = jpeg.DefaultQuality
	}
	quality = min(max(quality, 1), 100)
	mime := o.Format.MIME()
	rgba := core.ToRGBA(img)
	var errs []error
	for _, c := range writers(bs, mime) {
		data, err := c.backend.Encode(ctx, rgba, mime, quality)
		if err == nil {
			return data, c.info, nil
		}
		if ctx.Err() != nil {
			return nil, BackendInfo{}, ctx.Err()
		}
		errs = append(errs, fmt.Errorf("%s: %w", c.backend.Name(), err))
	}
	if len(errs) == 0 {
		return nil, BackendInfo{}, fmt.Errorf("picture: no backend writes %s", mime)
	}
	return nil, BackendInfo{}, fmt.Errorf("picture: %w", errors.Join(errs...))
}
