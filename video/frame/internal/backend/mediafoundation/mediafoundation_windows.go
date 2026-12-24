//go:build windows && (amd64 || arm64)

package mediafoundation

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"
	"time"
	"unsafe"

	"github.com/crychic-dev/mediacodec/video/frame/internal/core"
	"github.com/crychic-dev/mediacodec/video/internal/platform/mediafoundation/sys"
)

// platformBackends lists Media Foundation's source reader, which reads
// the containers and codecs Windows and its extensions read.
const Name = "mediafoundation"

// Backend uses Windows Media Foundation.
var Backend = core.Backend{Name: Name, Extract: Extract}

// extractMediaFoundation decodes on a thread of its own in the
// multithreaded apartment and waits for it or ctx.
func Extract(ctx context.Context, path string, req core.Request) (core.Picture, error) {
	type result struct {
		p   core.Picture
		err error
	}
	done := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		p, err := readMediaFoundation(ctx, path, req)
		done <- result{p, err}
	}()
	select {
	case r := <-done:
		return r.p, r.err
	case <-ctx.Done():
		return core.Picture{}, ctx.Err()
	}
}

func hresultError(what string, hr sys.HRESULT) error {
	return fmt.Errorf("%s: %s", what, hr)
}

// readMediaFoundation reads the first RGB32 sample after a seek to a
// tenth of the video, which the reader's video processor converts to and
// the seek puts at the keyframe before that point, and crops it to the
// display aperture. The stream's rotation is left to orient.
func readMediaFoundation(ctx context.Context, path string, req core.Request) (core.Picture, error) {
	if err := sys.CoInitializeMTA(); err != nil {
		return core.Picture{}, err
	}
	if err := sys.Load(); err != nil {
		return core.Picture{}, err
	}
	if err := sys.LoadSourceReader(); err != nil {
		return core.Picture{}, err
	}
	var attributes *sys.IMFAttributes
	if hr := sys.MFCreateAttributes(&attributes, 1); hr.Failed() || attributes == nil {
		return core.Picture{}, hresultError("MFCreateAttributes", hr)
	}
	defer attributes.Release()
	attributes.SetUINT32(&sys.MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING, 1)
	var reader *sys.IMFSourceReader
	hr, err := sys.MFCreateSourceReaderFromURL(path, attributes, &reader)
	if err != nil {
		return core.Picture{}, err
	}
	if hr.Failed() || reader == nil {
		return core.Picture{}, hresultError("the file cannot be opened", hr)
	}
	defer reader.Release()
	const video = sys.MF_SOURCE_READER_FIRST_VIDEO_STREAM
	reader.SetStreamSelection(sys.MF_SOURCE_READER_ALL_STREAMS, false)
	if hr := reader.SetStreamSelection(video, true); hr.Failed() {
		return core.Picture{}, fmt.Errorf("%w: %s", core.ErrNoVideo, hr)
	}

	var p core.Picture
	var length sys.PROPVARIANT
	if !reader.GetPresentationAttribute(sys.MF_SOURCE_READER_MEDIASOURCE, &sys.MF_PD_DURATION, &length).Failed() {
		if length.Vt == sys.VT_UI8 && length.Val > 0 {
			p.Duration = time.Duration(length.Val) * 100
		}
		sys.PropVariantClear(&length)
	}
	var native *sys.IMFMediaType
	if !reader.GetNativeMediaType(video, 0, &native).Failed() && native != nil {
		// Degrees counterclockwise the picture is stored turned by,
		// which is the clockwise turn it needs for display.
		if r, ok := native.Attributes().UINT32(&sys.MF_MT_VIDEO_ROTATION); ok {
			p.Rotation = int(r)
		}
		native.Release()
	}

	var want *sys.IMFMediaType
	if hr := sys.MFCreateMediaType(&want); hr.Failed() || want == nil {
		return core.Picture{}, hresultError("MFCreateMediaType", hr)
	}
	defer want.Release()
	want.Attributes().SetGUID(&sys.MF_MT_MAJOR_TYPE, &sys.MFMediaType_Video)
	want.Attributes().SetGUID(&sys.MF_MT_SUBTYPE, &sys.MFVideoFormat_RGB32)
	if hr := reader.SetCurrentMediaType(video, want); hr.Failed() {
		return core.Picture{}, hresultError("the video cannot be converted to RGB", hr)
	}
	// Refuse a picture beyond MaxPixels before anything is decoded.
	before, err := currentSize(reader, req)
	if err != nil {
		return core.Picture{}, err
	}
	before.mediaType.Release()
	if at := core.Target(p.Duration); at > 0 {
		position := sys.PROPVARIANT{Vt: sys.VT_I8, Val: int64(at / 100)}
		reader.SetCurrentPosition(&position)
	}

	var sample *sys.IMFSample
	var ts int64
	for sample == nil {
		if err := ctx.Err(); err != nil {
			return core.Picture{}, err
		}
		var flags uint32
		hr := reader.ReadSample(video, &flags, &ts, &sample)
		if hr.Failed() || flags&sys.MF_SOURCE_READERF_ERROR != 0 {
			if sample != nil {
				sample.Release()
			}
			return core.Picture{}, hresultError("the video cannot be decoded", hr)
		}
		if sample == nil && flags&sys.MF_SOURCE_READERF_ENDOFSTREAM != 0 {
			return core.Picture{}, core.ErrNoVideo
		}
	}
	defer sample.Release()
	p.At = time.Duration(ts) * 100

	// The type may have changed with the first sample.
	current, err := currentSize(reader, req)
	if err != nil {
		return core.Picture{}, err
	}
	defer current.mediaType.Release()
	var buffer *sys.IMFMediaBuffer
	if hr := sample.ConvertToContiguousBuffer(&buffer); hr.Failed() || buffer == nil {
		return core.Picture{}, hresultError("the frame has no buffer", hr)
	}
	defer buffer.Release()
	scan0, pitch, unlock, err := lockFrame(buffer, current)
	if err != nil {
		return core.Picture{}, err
	}
	defer unlock()
	pic := current.picture
	w, h := pic.Dx(), pic.Dy()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		row := unsafe.Slice((*byte)(unsafe.Add(scan0, (pic.Min.Y+y)*pitch+pic.Min.X*4)), w*4)
		out := img.Pix[y*img.Stride:]
		for x := 0; x < w*4; x += 4 {
			out[x], out[x+1], out[x+2], out[x+3] = row[x+2], row[x+1], row[x], 0xff
		}
	}
	p.Img = img
	p.Info = core.BackendInfo{Name: Name}
	return p, nil
}

// readerType is the current output type of the video stream: its coded
// size and the picture inside it (the display aperture).
type readerType struct {
	mediaType *sys.IMFMediaType
	coded     image.Rectangle
	picture   image.Rectangle
}

// currentSize reads the current output type and checks its size against
// MaxPixels. The caller releases the type.
func currentSize(reader *sys.IMFSourceReader, req core.Request) (readerType, error) {
	var t readerType
	if hr := reader.GetCurrentMediaType(sys.MF_SOURCE_READER_FIRST_VIDEO_STREAM, &t.mediaType); hr.Failed() || t.mediaType == nil {
		return t, hresultError("the output type is unknown", hr)
	}
	attrs := t.mediaType.Attributes()
	size, ok := attrs.UINT64(&sys.MF_MT_FRAME_SIZE)
	if !ok {
		t.mediaType.Release()
		return t, errors.New("the frame size is unknown")
	}
	t.coded = image.Rect(0, 0, int(size>>32), int(uint32(size)))
	if err := req.CheckSize(t.coded.Dx(), t.coded.Dy()); err != nil {
		t.mediaType.Release()
		return t, err
	}
	// Decoders pad frames to whole macroblocks, 1080 rows to 1088; the
	// display aperture is the picture.
	t.picture = t.coded
	if b, ok := attrs.Blob(&sys.MF_MT_MINIMUM_DISPLAY_APERTURE); ok && len(b) == int(unsafe.Sizeof(sys.MFVideoArea{})) {
		a := (*sys.MFVideoArea)(unsafe.Pointer(&b[0]))
		x, y := int(a.OffsetX.Value), int(a.OffsetY.Value)
		if r := image.Rect(x, y, x+int(a.Width), y+int(a.Height)); !r.Empty() && r.In(t.coded) {
			t.picture = r
		}
	}
	return t, nil
}

// lockFrame locks an RGB32 buffer of t's coded size and returns its top
// row, the bytes from one row to the next (negative bottom up) and what
// unlocks it. A 2D buffer says where its top row is; a contiguous one
// follows the type's default stride.
func lockFrame(buffer *sys.IMFMediaBuffer, t readerType) (unsafe.Pointer, int, func(), error) {
	w, h := t.coded.Dx(), t.coded.Dy()
	var b2 *sys.IMF2DBuffer
	if !buffer.Unknown().QueryInterface(&sys.IID_IMF2DBuffer, unsafe.Pointer(&b2)).Failed() && b2 != nil {
		var scan0 *byte
		var pitch int32
		if !b2.Lock2D(&scan0, &pitch).Failed() && scan0 != nil {
			if int(max(pitch, -pitch)) >= w*4 {
				return unsafe.Pointer(scan0), int(pitch), func() { b2.Unlock2D(); b2.Release() }, nil
			}
			b2.Unlock2D()
		}
		b2.Release()
	}
	stride := int32(w * 4)
	if s, ok := t.mediaType.Attributes().UINT32(&sys.MF_MT_DEFAULT_STRIDE); ok && s != 0 {
		stride = int32(s)
	}
	var data *byte
	var maxLen, length uint32
	if hr := buffer.Lock(&data, &maxLen, &length); hr.Failed() || data == nil {
		return nil, 0, nil, hresultError("the frame cannot be read", hr)
	}
	unlock := func() { buffer.Unlock() }
	rowBytes := int(max(stride, -stride))
	if rowBytes < w*4 || int(length) < rowBytes*h {
		unlock()
		return nil, 0, nil, errors.New("the frame buffer is shorter than its size")
	}
	start := unsafe.Pointer(data)
	if stride < 0 {
		start = unsafe.Add(start, (h-1)*rowBytes)
	}
	return start, int(stride), unlock, nil
}
