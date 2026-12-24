// Package frame decodes a still frame of a video file, the picture a
// chat client shows for a video before it is played.
//
// ExtractFrame asks the platform's own media stack first: AVFoundation's
// image generator on macOS and iOS, the NDK media extractor on Android,
// the Media Foundation source reader on Windows and GStreamer on Linux.
// These read whatever containers and codecs the system reads. When the
// platform has no stack or the stack fails, the file is demuxed in Go
// (MP4 and MOV with H.264, HEVC or AV1; WebM and Matroska with VP8, VP9,
// AV1, H.264 or HEVC) and its keyframe decoded with the codecs of
// github.com/crychic-dev/mediacodec/video: platform hardware, then platform
// software, then Go. Set MEDIACODEC_FRAME_BACKENDS to a comma-separated
// list of backend names to restrict and reorder them.
//
// The frame is the keyframe at or before a tenth of the video's length
// (the first one for a video of unknown length), which skips the black
// or faded first frames many recordings start with.
package frame

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/crychic-dev/mediacodec/video/frame/internal/backend/gocodec"
	"github.com/crychic-dev/mediacodec/video/frame/internal/core"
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
type BackendInfo = core.BackendInfo

var (
	// ErrNoVideo is matched by errors.Is when a file has no video track a
	// backend could decode.
	ErrNoVideo = core.ErrNoVideo
	// ErrTooLarge is matched by errors.Is when a video's picture is
	// larger than MaxPixels.
	ErrTooLarge = core.ErrTooLarge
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

// backends lists the backends in the order ExtractFrame tries them,
// honouring backendsEnv.
func backends() []core.Backend {
	all := append(platformBackends(), gocodec.Backend)
	list := os.Getenv(backendsEnv)
	if strings.TrimSpace(list) == "" {
		return all
	}
	var out []core.Backend
	seen := map[string]bool{}
	for _, name := range strings.Split(list, ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		if seen[name] {
			continue
		}
		seen[name] = true
		for _, b := range all {
			if b.Name == name {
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
	return f, p.Info, err
}

func extract(ctx context.Context, path string, opts Options) (Frame, core.Picture, error) {
	if err := ctx.Err(); err != nil {
		return Frame{}, core.Picture{}, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return Frame{}, core.Picture{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Frame{}, core.Picture{}, err
	}
	if info.IsDir() {
		return Frame{}, core.Picture{}, fmt.Errorf("videoframe: %s is a directory", abs)
	}
	req := core.Request{MaxEdge: max(opts.MaxEdge, 0), MaxPixels: MaxPixels}
	var causes []error
	for _, b := range backends() {
		p, err := b.Extract(ctx, abs, req)
		if err == nil && (p.Img == nil || p.Img.Rect.Empty()) {
			err = ErrNoVideo
		}
		if err != nil {
			if ctx.Err() != nil {
				return Frame{}, core.Picture{}, ctx.Err()
			}
			causes = append(causes, fmt.Errorf("%s: %w", b.Name, err))
			continue
		}
		upright := core.Orient(p.Img, p.Rotation, p.Mirror)
		w, h := p.Width, p.Height
		if w <= 0 || h <= 0 {
			w, h = upright.Rect.Dx(), upright.Rect.Dy()
		}
		return Frame{Image: core.Fit(upright, req.MaxEdge), Width: w, Height: h, Duration: max(p.Duration, 0)}, p, nil
	}
	if len(causes) == 0 {
		return Frame{}, core.Picture{}, fmt.Errorf("videoframe: no backend (%s=%q)", backendsEnv, os.Getenv(backendsEnv))
	}
	return Frame{}, core.Picture{}, fmt.Errorf("videoframe: %s: %w", abs, errors.Join(causes...))
}
