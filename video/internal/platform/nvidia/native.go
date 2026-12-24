//go:build (linux && !android) || (windows && amd64)

package nvidia

import (
	"image"
	"sync"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/platform/nvidia/sys"
)

// mappings counts the Native frames that keep output surfaces of one NVDEC
// decoder mapped. A decoder retired while some are (the stream changed
// size, or the codec was closed) is destroyed when the last one goes.
type mappings struct {
	mu      sync.Mutex
	dev     *device // retained
	dec     uintptr
	n       int
	retired bool
}

// retire destroys the decoder now, or leaves that to the last unmap. The
// context must be current.
func (m *mappings) retire() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.retired = true
	if m.n == 0 {
		sys.CuvidDestroyDecoder(m.dec)
		m.dev.close()
	}
}

// count returns the number of mapped output surfaces.
func (m *mappings) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.n
}

// unmap gives an output surface back to the decoder, from any goroutine.
func (m *mappings) unmap(ptr uint64) {
	destroyed := false
	m.dev.run(func() error { //nolint:errcheck // nothing to report from Release
		m.mu.Lock()
		defer m.mu.Unlock()
		sys.CuvidUnmapVideoFrame(m.dec, ptr)
		m.n--
		if m.retired && m.n == 0 {
			sys.CuvidDestroyDecoder(m.dec)
			destroyed = true
		}
		return nil
	})
	if destroyed {
		m.dev.close()
	}
}

// outputSurfaces is the number of pictures a native decoder can have mapped
// at once: those waiting for Receive, those the caller holds, and those a
// Flush emits at once (no more than the decode surfaces), within NVDEC's
// limit of 64.
func outputSurfaces(decodeSurfaces uint32) uint32 {
	return min(64, maxPendingFrames+codec.NativeFramesLent+decodeSurfaces)
}

// nativeFrame maps a picture and hands it out as a Native frame, which
// keeps it mapped until Release. The context must be current.
func (d *decoder) nativeFrame(idx int32, pts int64) (*codec.Frame, error) {
	var devPtr uint64
	var pitch uint32
	proc := sys.ProcParams{ProgressiveFrame: 1}
	if st := sys.CuvidMapVideoFrame(d.dec, idx, &devPtr, &pitch, &proc); st != sys.CUDASuccess {
		return nil, cuError("cuvidMapVideoFrame", st)
	}
	m := d.mappings
	m.mu.Lock()
	m.n++
	m.mu.Unlock()

	codedW, codedH := uint32(d.format.CodedWidth), uint32(d.format.CodedHeight)
	area := d.format.DisplayArea
	visible := image.Rect(int(area.Left), int(area.Top), int(area.Right), int(area.Bottom))
	if visible.Empty() || !visible.In(image.Rect(0, 0, int(codedW), int(codedH))) {
		visible = image.Rect(0, 0, int(codedW), int(codedH))
	}
	cw, ch := codec.SurfaceNV12.PlaneSize(1, codedW, codedH)
	native := &codec.CUDAFrame{
		Format:  codec.SurfaceNV12,
		Visible: visible,
		Context: d.dev.ctx,
		Planes: []codec.CUDAPlane{
			{Ptr: uintptr(devPtr), Pitch: pitch, Width: codedW, Height: codedH},
			// The interleaved chroma plane follows the luma plane at pitch
			// * target height.
			{Ptr: uintptr(devPtr + uint64(pitch)*uint64(codedH)), Pitch: pitch, Width: cw, Height: ch},
		},
	}
	f := &codec.Frame{Width: visible.Dx(), Height: visible.Dy(), Format: codec.Native, PTS: pts}
	codec.SetFrameOrder(f, d.curOrder)
	codec.SetNative(f, native)
	codec.SetRelease(f, func() { m.unmap(devPtr) })
	return f, nil
}
