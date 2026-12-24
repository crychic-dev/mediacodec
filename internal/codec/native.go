package codec

import (
	"fmt"
	"image"
)

// NativeKind names the GPU memory a frame in the Native format lives in,
// and with it the type Frame.Native returns.
type NativeKind uint8

const (
	// NativeVideoFrame is a WebCodecs VideoFrame; Frame.Native returns the
	// syscall/js Value.
	NativeVideoFrame NativeKind = iota + 1
	// NativeDMABuf is a Linux DMA-BUF (VA-API); Frame.Native returns a
	// *DMABufFrame.
	NativeDMABuf
	// NativeIOSurface is an IOSurface-backed CVPixelBuffer (VideoToolbox);
	// Frame.Native returns an *IOSurfaceFrame.
	NativeIOSurface
	// NativeD3D11 is a Direct3D 11 texture shared through an NT handle
	// (Media Foundation); Frame.Native returns a *D3D11Frame.
	NativeD3D11
	// NativeHardwareBuffer is an Android AHardwareBuffer (MediaCodec);
	// Frame.Native returns a *HardwareBufferFrame.
	NativeHardwareBuffer
	// NativeCUDA is CUDA device memory (NVDEC); Frame.Native returns a
	// *CUDAFrame.
	NativeCUDA
)

func (k NativeKind) String() string {
	switch k {
	case 0:
		return "cpu"
	case NativeVideoFrame:
		return "videoframe"
	case NativeDMABuf:
		return "dmabuf"
	case NativeIOSurface:
		return "iosurface"
	case NativeD3D11:
		return "d3d11"
	case NativeHardwareBuffer:
		return "ahardwarebuffer"
	case NativeCUDA:
		return "cuda"
	}
	return fmt.Sprintf("nativekind(%d)", uint8(k))
}

// NativeFramesLent is the number of Native frames the caller may hold while
// a decoder goes on decoding; with more, Send may report ErrAgain until one
// is released.
const NativeFramesLent = 4

// SurfaceFormat is the layout of the picture in a native frame.
type SurfaceFormat uint8

const (
	// SurfaceNV12 is 8-bit 4:2:0: plane 0 holds luma (one byte per texel),
	// plane 1 interleaved CbCr at half width and height (two bytes).
	SurfaceNV12 SurfaceFormat = iota + 1
	// SurfaceP010 is NV12 with 16-bit samples whose top 10 bits are
	// significant.
	SurfaceP010
)

func (s SurfaceFormat) String() string {
	switch s {
	case SurfaceNV12:
		return "nv12"
	case SurfaceP010:
		return "p010"
	}
	return fmt.Sprintf("surfaceformat(%d)", uint8(s))
}

// PlaneSize returns the size in texels of plane i (0 luma, 1 chroma) of a
// surface of width x height luma samples.
func (s SurfaceFormat) PlaneSize(i int, width, height uint32) (w, h uint32) {
	if i == 1 {
		return (width + 1) / 2, (height + 1) / 2
	}
	return width, height
}

// DMABufFrame is a decoded picture in DMA-BUFs, one single-plane DRM format
// per plane, so that each plane imports as one texture (EGL
// EGL_LINUX_DMA_BUF_EXT, Vulkan VK_EXT_image_drm_format_modifier).
// Frame.Release closes the file descriptors.
type DMABufFrame struct {
	Format SurfaceFormat
	// Visible is the displayed rectangle in plane 0 texels; the surface
	// may be larger than the picture.
	Visible image.Rectangle
	// Planes holds luma, then chroma.
	Planes []DMABufPlane
}

// DMABufPlane is one plane of a DMABufFrame as one DMA-BUF import.
type DMABufPlane struct {
	// Width and Height are the plane's size in texels.
	Width, Height uint32
	// FourCC is the plane's single-plane DRM format: DRM_FORMAT_R8 and
	// DRM_FORMAT_GR88 for NV12, DRM_FORMAT_R16 and DRM_FORMAT_GR1616 for
	// P010.
	FourCC uint32
	// Modifier is the DRM format modifier: 0 for DRM_FORMAT_MOD_LINEAR,
	// DRMFormatModInvalid when the driver implies the layout.
	Modifier uint64
	FD       int
	Offset   uint32
	Pitch    uint32
}

// DRM formats and modifiers of DMABufPlane.
const (
	DRMFormatR8     uint32 = 0x20203852 // 'R8  '
	DRMFormatGR88   uint32 = 0x38385247 // 'GR88'
	DRMFormatR16    uint32 = 0x20363152 // 'R16 '
	DRMFormatGR1616 uint32 = 0x32335247 // 'GR32'

	DRMFormatModLinear  uint64 = 0
	DRMFormatModInvalid uint64 = 0x00ffffffffffffff
)

// IOSurfaceFrame is a decoded picture in an IOSurface-backed CVPixelBuffer
// (Metal CVMetalTextureCache or IOSurface import, one texture per plane).
// The frame holds one retain on PixelBuffer, which Frame.Release drops.
type IOSurfaceFrame struct {
	Format SurfaceFormat
	// Visible is the displayed rectangle in plane 0 texels.
	Visible image.Rectangle
	// PixelBuffer is the CVPixelBufferRef; CVPixelBufferGetIOSurface
	// returns its IOSurfaceRef.
	PixelBuffer uintptr
	// Width and Height are the size of plane 0 in texels; plane 1's is
	// Format.PlaneSize(1, Width, Height).
	Width, Height uint32
}

// D3D11Frame is a decoded picture in a Direct3D 11 NV12 or P010 texture
// shared through an NT handle (ID3D11Device1::OpenSharedResource1), with a
// keyed mutex; plane 0 is luma, plane 1 chroma.
// The texture comes from a pool of the decoder; Frame.Release returns it
// there and closes Handle.
type D3D11Frame struct {
	Format SurfaceFormat
	// Visible is the displayed rectangle in plane 0 texels.
	Visible image.Rectangle
	// Handle is the NT handle from IDXGIResource1::CreateSharedHandle.
	Handle uintptr
	// Width and Height are the texture's size; plane 1's is
	// Format.PlaneSize(1, Width, Height).
	Width, Height uint32
	// AcquireKey and ReleaseKey are the keys of the texture's
	// IDXGIKeyedMutex a reader acquires and releases. They are equal, so
	// the picture can be read any number of times.
	AcquireKey, ReleaseKey uint64
}

// HardwareBufferFrame is a decoded picture in an Android AHardwareBuffer,
// in a format only the GPU understands (AIMAGE_FORMAT_PRIVATE): import it
// with eglGetNativeClientBufferANDROID or
// VK_ANDROID_external_memory_android_hardware_buffer and sample it through
// an external or Y'CbCr-converted sampler.
// The buffer belongs to an AImage of the decoder that Frame.Release
// deletes.
type HardwareBufferFrame struct {
	// Buffer is the AHardwareBuffer pointer.
	Buffer uintptr
	// Visible is the displayed rectangle in buffer texels.
	Visible image.Rectangle
	// Width, Height, Format and Usage are the buffer's
	// AHardwareBuffer_Desc fields.
	Width, Height uint32
	Format        uint32
	Usage         uint64
}

// CUDAFrame is a decoded picture mapped into CUDA device memory
// (cuvidMapVideoFrame): plane 0 at Planes[0].Ptr, plane 1 at Planes[1].Ptr,
// each Pitch bytes per row. Use it in Context, for example to copy it into
// a graphics resource registered with cuGraphicsGLRegisterImage or
// cuGraphicsD3D11RegisterResource.
// Frame.Release unmaps the picture (cuvidUnmapVideoFrame).
type CUDAFrame struct {
	Format SurfaceFormat
	// Visible is the displayed rectangle in plane 0 texels.
	Visible image.Rectangle
	// Context is the CUcontext that owns the memory.
	Context uintptr
	// Planes holds luma, then chroma.
	Planes []CUDAPlane
}

// CUDAPlane is one plane of a CUDAFrame.
type CUDAPlane struct {
	// Ptr is the CUdeviceptr of the plane's first row.
	Ptr uintptr
	// Pitch is the number of bytes from one row to the next.
	Pitch uint32
	// Width and Height are the plane's size in texels.
	Width, Height uint32
}
