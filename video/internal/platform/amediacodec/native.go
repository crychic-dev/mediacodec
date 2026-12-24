//go:build android || mediacodec_typecheck

package amediacodec

import (
	"image"
	"sync"
	"time"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/platform/amediacodec/sys"
)

const (
	// nativePending bounds the Native frames held for Receive, each one an
	// image the codec cannot decode into.
	nativePending = 4
	// reorderHeld is the most frames the public API's reorder layer holds
	// for H.264 and HEVC (num_reorder_frames is at most 16).
	reorderHeld = 16
	// imageTimeout bounds the wait for a rendered output buffer to reach
	// the image reader.
	imageTimeout = time.Second
)

// imageReader is the AImageReader a native decoder renders into. Frames
// delete their images from any goroutine, after Close too: the reader,
// whose deletion would take the images back, goes when the last image
// does.
type imageReader struct {
	mu      sync.Mutex
	reader  uintptr
	window  uintptr // owned by the reader
	out     int
	retired bool
}

func newImageReader(width, height int) (*imageReader, error) {
	r := &imageReader{}
	maxImages := int32(nativePending + codec.NativeFramesLent + reorderHeld)
	if st := sys.AImageReader_newWithUsage(int32(width), int32(height), sys.ImageFormatPrivate, sys.HardwareBufferUsageGPUSampledImage, maxImages, &r.reader); st != sys.OK {
		return nil, backendErr("AImageReader_newWithUsage", st)
	}
	if st := sys.AImageReader_getWindow(r.reader, &r.window); st != sys.OK || r.window == 0 {
		sys.AImageReader_delete(r.reader)
		return nil, backendErr("AImageReader_getWindow", st)
	}
	return r, nil
}

// acquire waits for the next rendered image.
func (r *imageReader) acquire() (uintptr, error) {
	deadline := time.Now().Add(imageTimeout)
	for {
		var img uintptr
		st := sys.AImageReader_acquireNextImage(r.reader, &img)
		switch {
		case st == sys.OK:
			r.mu.Lock()
			r.out++
			r.mu.Unlock()
			return img, nil
		case st != sys.ImageReaderNoBufferAvailable:
			return 0, backendErr("AImageReader_acquireNextImage", st)
		case time.Now().After(deadline):
			return 0, &codec.BackendError{Backend: Name, Op: "AImageReader_acquireNextImage", Message: "a rendered output buffer did not reach the image reader"}
		}
		time.Sleep(time.Millisecond)
	}
}

// release deletes an image.
func (r *imageReader) release(img uintptr) {
	sys.AImage_delete(img)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.out--
	if r.retired && r.out == 0 {
		sys.AImageReader_delete(r.reader)
	}
}

// retire deletes the reader now, or once the last image is released.
func (r *imageReader) retire() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.retired = true
	if r.out == 0 {
		sys.AImageReader_delete(r.reader)
	}
}

// renderOutput renders output buffer idx into the image reader and returns
// the image as a Native frame.
func (d *decoder) renderOutput(idx int, info *sys.BufferInfo) error {
	if st := sys.AMediaCodec_releaseOutputBuffer(d.codec, uintptr(idx), true); st != sys.OK {
		return backendErr("AMediaCodec_releaseOutputBuffer(render)", st)
	}
	img, err := d.images.acquire()
	if err != nil {
		return err
	}
	var buf uintptr
	var desc sys.HardwareBufferDesc
	var crop sys.ImageCropRect
	var ns int64
	if st := sys.AImage_getHardwareBuffer(img, &buf); st != sys.OK || buf == 0 {
		d.images.release(img)
		return backendErr("AImage_getHardwareBuffer", st)
	}
	sys.AHardwareBuffer_describe(buf, &desc)
	visible := image.Rect(0, 0, int(desc.Width), int(desc.Height))
	if sys.AImage_getCropRect(img, &crop) == sys.OK {
		if r := image.Rect(int(crop.Left), int(crop.Top), int(crop.Right), int(crop.Bottom)); !r.Empty() && r.In(visible) {
			visible = r
		}
	}
	// Never larger than the stream's own picture, as for CPU frames.
	if d.dispW > 0 && visible.Dx() > d.dispW {
		visible.Max.X = visible.Min.X + d.dispW
	}
	if d.dispH > 0 && visible.Dy() > d.dispH {
		visible.Max.Y = visible.Min.Y + d.dispH
	}
	// The image carries the presentation time of the buffer rendered into
	// it, in nanoseconds.
	us := info.PresentationTimeUs
	if sys.AImage_getTimestamp(img, &ns) == sys.OK {
		us = ns / 1000
	}
	in, ok := d.inflight[us]
	if ok {
		delete(d.inflight, us)
	} else {
		in.pts = fromMicros(us, d.cfg.TimeScale)
	}
	native := &codec.HardwareBufferFrame{
		Buffer:  buf,
		Visible: visible,
		Width:   desc.Width,
		Height:  desc.Height,
		Format:  desc.Format,
		Usage:   desc.Usage,
	}
	f := &codec.Frame{Width: visible.Dx(), Height: visible.Dy(), Format: codec.Native, PTS: in.pts}
	codec.SetFrameOrder(f, in.order)
	codec.SetNative(f, native)
	images := d.images
	codec.SetRelease(f, func() { images.release(img) })
	d.pending = append(d.pending, f)
	return nil
}
