// Package videoframe decodes a still frame of a video file, the picture a
// chat client shows for a video before it is played.
//
// ExtractFrame asks the platform's own media stack first: AVFoundation's
// image generator on macOS and iOS, the NDK media extractor on Android,
// the Media Foundation source reader on Windows and GStreamer on Linux.
// These read whatever containers and codecs the system reads. When the
// platform has no stack or the stack fails, the file is demuxed in Go
// (MP4 and MOV with H.264, HEVC or AV1; WebM and Matroska with VP8, VP9,
// AV1, H.264 or HEVC) and its keyframe decoded with the codecs of
// github.com/crychic-dev/mediacodec: platform hardware, then platform
// software, then Go. Set MEDIACODEC_FRAME_BACKENDS to a comma-separated
// list of backend names to restrict and reorder them.
//
// The frame is the keyframe at or before a tenth of the video's length
// (the first one for a video of unknown length), which skips the black
// or faded first frames many recordings start with.
package videoframe

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/crychic-dev/mediacodec"
)

// Options say how large a frame ExtractFrame returns.
type Options struct {
	// MaxEdge bounds the longer side of Frame.Image in pixels; 0 keeps
	// the video's size.
	MaxEdge int
}

// Frame is a decoded frame of a video.
type Frame struct {
	// Image is the frame turned upright as the file says it is shown,
	// averaged down to fit Options.MaxEdge.
	Image *image.RGBA
	// Width and Height are the video's display size, upright, before
	// MaxEdge scaled it.
	Width, Height int
	// Duration is the video's length, 0 when the file does not say.
	Duration time.Duration
}

// BackendInfo names the backend that decoded a frame: for the platform
// stacks their name (Hardware false, as none of them says which decoder it
// picked, except GStreamer), for the Go demuxers "mediacodec" with
// Hardware and Device from the video decoder that took the keyframe.
type BackendInfo = mediacodec.BackendInfo

var (
	// ErrNoVideo is matched by errors.Is when a file has no video track a
	// backend could decode.
	ErrNoVideo = errors.New("videoframe: no decodable video")
	// ErrTooLarge is matched by errors.Is when a video's picture is
	// larger than MaxPixels.
	ErrTooLarge = errors.New("videoframe: the picture is larger than MaxPixels")
)

// MaxPixels bounds the picture size, width times height, of the videos
// ExtractFrame decodes. The size a file or bitstream declares is checked
// before a decoder or an image is allocated for it. The default is
// 8192x8192, which holds 8K video.
var MaxPixels = 8192 * 8192

// backendsEnv restricts and orders the backends ExtractFrame tries: a
// comma-separated list of backend names ("gstreamer", "mediafoundation",
// "avfoundation", "mediaextractor", "mediacodec"). Unknown names are
// ignored; unset or empty means every backend in its built-in order.
const backendsEnv = "MEDIACODEC_FRAME_BACKENDS"

// picture is what a backend decoded.
type picture struct {
	img *image.RGBA
	// rotation (clockwise degrees) and mirror (left to right, before the
	// rotation) are still to be applied to img.
	rotation int
	mirror   bool
	// width and height are the display size, upright; 0 means img's
	// size after the rotation.
	width, height int
	duration      time.Duration
	// at is the frame's presentation time.
	at   time.Duration
	info BackendInfo
}

type backend struct {
	name    string
	extract func(ctx context.Context, path string, maxEdge int) (picture, error)
}

// backends lists the backends in the order ExtractFrame tries them,
// honouring backendsEnv.
func backends() []backend {
	all := append(platformBackends(), backend{goName, extractGo})
	list := os.Getenv(backendsEnv)
	if strings.TrimSpace(list) == "" {
		return all
	}
	var out []backend
	seen := map[string]bool{}
	for _, name := range strings.Split(list, ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		if seen[name] {
			continue
		}
		seen[name] = true
		for _, b := range all {
			if b.name == name {
				out = append(out, b)
			}
		}
	}
	return out
}

// ExtractFrame decodes a frame of the local video file at path (see the
// package documentation for which one) and reports the backend that
// decoded it. A backend that fails passes the file on to the next one,
// unless ctx is done; when none succeeds, the error lists every
// backend's failure and matches ErrNoVideo or ErrTooLarge when a backend
// failed for that reason. It may be called from any goroutine.
func ExtractFrame(ctx context.Context, path string, opts Options) (Frame, BackendInfo, error) {
	f, p, err := extract(ctx, path, opts)
	return f, p.info, err
}

func extract(ctx context.Context, path string, opts Options) (Frame, picture, error) {
	if err := ctx.Err(); err != nil {
		return Frame{}, picture{}, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return Frame{}, picture{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Frame{}, picture{}, err
	}
	if info.IsDir() {
		return Frame{}, picture{}, fmt.Errorf("videoframe: %s is a directory", abs)
	}
	maxEdge := max(opts.MaxEdge, 0)
	var causes []error
	for _, b := range backends() {
		p, err := b.extract(ctx, abs, maxEdge)
		if err == nil && (p.img == nil || p.img.Rect.Empty()) {
			err = ErrNoVideo
		}
		if err != nil {
			if ctx.Err() != nil {
				return Frame{}, picture{}, ctx.Err()
			}
			causes = append(causes, fmt.Errorf("%s: %w", b.name, err))
			continue
		}
		upright := orient(p.img, p.rotation, p.mirror)
		w, h := p.width, p.height
		if w <= 0 || h <= 0 {
			w, h = upright.Rect.Dx(), upright.Rect.Dy()
		}
		return Frame{Image: fit(upright, maxEdge), Width: w, Height: h, Duration: max(p.duration, 0)}, p, nil
	}
	if len(causes) == 0 {
		return Frame{}, picture{}, fmt.Errorf("videoframe: no backend (%s=%q)", backendsEnv, os.Getenv(backendsEnv))
	}
	return Frame{}, picture{}, fmt.Errorf("videoframe: %s: %w", abs, errors.Join(causes...))
}

// checkSize refuses a picture larger than MaxPixels, or without a size.
func checkSize(w, h int) error {
	if w <= 0 || h <= 0 {
		return fmt.Errorf("%w: picture of %dx%d", ErrNoVideo, w, h)
	}
	if int64(w)*int64(h) > int64(max(MaxPixels, 0)) || w > math.MaxInt32 || h > math.MaxInt32 {
		return fmt.Errorf("%w: %dx%d", ErrTooLarge, w, h)
	}
	return nil
}

// target is where the frame is taken from in a video of the given length.
func target(length time.Duration) time.Duration { return max(length/10, 0) }
