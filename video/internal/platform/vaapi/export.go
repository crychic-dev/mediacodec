//go:build linux && !android

package vaapi

import (
	"fmt"
	"image"
	"syscall"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/platform/vaapi/sys"
)

// exportFlags asks for one layer per plane, each in a single-plane DRM
// format, which is how a DMA-BUF texture import takes them.
const exportFlags = sys.ExportSurfaceReadOnly | sys.ExportSurfaceSeparateLayers

// canExport reports whether the driver exports NV12 surfaces as DMA-BUFs in
// the layout of codec.DMABufFrame. It exports a small surface created the
// way the decode surfaces are.
func (d *display) canExport() bool {
	if sys.ExportSurfaceHandle == nil {
		return false
	}
	var id uint32
	pixfmt := sys.IntegerAttrib(sys.SurfaceAttribPixelFormat, int32(sys.FourccNV12))
	if st := sys.CreateSurfaces(d.dpy, sys.RTFormatYUV420, 64, 64, &id, 1, &pixfmt, 1); st != sys.StatusSuccess {
		return false
	}
	defer sys.DestroySurfaces(d.dpy, &id, 1)
	var desc sys.DRMPRIMESurfaceDescriptor
	if st := sys.ExportSurfaceHandle(d.dpy, id, sys.SurfaceAttribMemTypeDRMPrime2, exportFlags, &desc); st != sys.StatusSuccess {
		return false
	}
	defer closeObjects(&desc)
	_, err := dmabufPlanes(&desc)
	return err == nil
}

// dmabufPlanes maps an exported NV12 surface onto the planes of a
// codec.DMABufFrame.
func dmabufPlanes(desc *sys.DRMPRIMESurfaceDescriptor) ([]codec.DMABufPlane, error) {
	formats := [2]uint32{codec.DRMFormatR8, codec.DRMFormatGR88}
	if desc.NumLayers != 2 || desc.NumObjects == 0 || desc.NumObjects > 4 {
		return nil, fmt.Errorf("%d layers in %d objects, want 2 layers", desc.NumLayers, desc.NumObjects)
	}
	planes := make([]codec.DMABufPlane, 2)
	for i := range planes {
		l := &desc.Layers[i]
		if l.NumPlanes != 1 || l.DRMFormat != formats[i] || l.ObjectIndex[0] >= desc.NumObjects {
			return nil, fmt.Errorf("layer %d: %d planes of DRM format %#x in object %d", i, l.NumPlanes, l.DRMFormat, l.ObjectIndex[0])
		}
		obj := &desc.Objects[l.ObjectIndex[0]]
		w, h := codec.SurfaceNV12.PlaneSize(i, desc.Width, desc.Height)
		planes[i] = codec.DMABufPlane{
			Width: w, Height: h,
			FourCC:   l.DRMFormat,
			Modifier: obj.Modifier,
			FD:       int(obj.FD),
			Offset:   l.Offset[0],
			Pitch:    l.Pitch[0],
		}
	}
	return planes, nil
}

// closeObjects closes the file descriptors of an exported surface.
func closeObjects(desc *sys.DRMPRIMESurfaceDescriptor) {
	for i := 0; i < int(min(desc.NumObjects, 4)); i++ {
		syscall.Close(int(desc.Objects[i].FD))
	}
}

// lentSurfaces is the number of surfaces a sequence needs beyond the
// references, the picture being decoded and the output slack: those the
// caller holds as Native frames, and for H.264 and HEVC those the reorder
// layer holds (reorder, num_reorder_frames).
func (d *decoder) lentSurfaces(reorder int) int {
	if !d.native {
		return 0
	}
	if !d.cfg.DisplayOrder {
		reorder = 0
	}
	return codec.NativeFramesLent + reorder
}

// outputFull reports whether Send must wait before it decodes the next
// AV1, VP8 or VP9 picture: for Receive to take the frames already output,
// or for the caller to release Native frames, which keep their surfaces.
func (d *decoder) outputFull() bool {
	return len(d.frames) >= outputSlack || int(d.lent.Load()) >= outputSlack+codec.NativeFramesLent
}

// outputFrame waits for the picture in s and returns it as a frame: a
// Native frame of its DMA-BUFs, or a copy in CPU memory.
func (d *decoder) outputFrame(s *surface) (*codec.Frame, error) {
	if !d.native {
		return d.copySurface(s)
	}
	dpy := d.dpy.dpy
	if st := sys.SyncSurface(dpy, s.id); st != sys.StatusSuccess {
		return nil, vaError("vaSyncSurface", st)
	}
	var desc sys.DRMPRIMESurfaceDescriptor
	if st := sys.ExportSurfaceHandle(dpy, s.id, sys.SurfaceAttribMemTypeDRMPrime2, exportFlags, &desc); st != sys.StatusSuccess {
		return nil, vaError("vaExportSurfaceHandle", st)
	}
	planes, err := dmabufPlanes(&desc)
	if err != nil {
		closeObjects(&desc)
		return nil, &codec.BackendError{Backend: Name, Op: "vaExportSurfaceHandle", Message: err.Error()}
	}
	native := &codec.DMABufFrame{
		Format:  codec.SurfaceNV12,
		Visible: image.Rect(s.cropX, s.cropY, s.cropX+s.width, s.cropY+s.height),
		Planes:  planes,
	}
	f := &codec.Frame{Width: s.width, Height: s.height, Format: codec.Native, PTS: s.pts}
	codec.SetFrameOrder(f, s.order)
	codec.SetNative(f, native)
	s.exported.Add(1)
	d.lent.Add(1)
	codec.SetRelease(f, func() {
		closeObjects(&desc)
		s.exported.Add(-1)
		d.lent.Add(-1)
	})
	return f, nil
}
