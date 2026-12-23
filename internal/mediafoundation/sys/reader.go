//go:build windows && (amd64 || arm64)

package sys

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The source reader (mfreadwrite.h), which demuxes and decodes a file in
// one object. Nothing else in this package needs it, so it loads on its
// own: LoadSourceReader after Load.

var (
	modMfreadwrite = windows.NewLazySystemDLL("mfreadwrite.dll")
	modOle32       = windows.NewLazySystemDLL("ole32.dll")

	procMFCreateSourceReaderFromURL = modMfreadwrite.NewProc("MFCreateSourceReaderFromURL")
	procMFCreateAttributes          = modMfplat.NewProc("MFCreateAttributes")
	procPropVariantClear            = modOle32.NewProc("PropVariantClear")
)

var (
	readerOnce sync.Once
	readerErr  error
)

// LoadSourceReader resolves the entry points of the source reader. It is
// safe to call repeatedly; the result is cached.
func LoadSourceReader() error {
	readerOnce.Do(func() {
		var missing []string
		for _, p := range []*windows.LazyProc{procMFCreateSourceReaderFromURL, procMFCreateAttributes, procPropVariantClear} {
			if err := p.Find(); err != nil {
				missing = append(missing, p.Name)
			}
		}
		if len(missing) > 0 {
			readerErr = errors.New("mediafoundation: missing symbols: " + strings.Join(missing, ", "))
		}
	})
	return readerErr
}

// Source reader stream indexes and ReadSample flags.
const (
	MF_SOURCE_READER_FIRST_VIDEO_STREAM uint32 = 0xFFFFFFFC
	MF_SOURCE_READER_ALL_STREAMS        uint32 = 0xFFFFFFFE
	MF_SOURCE_READER_MEDIASOURCE        uint32 = 0xFFFFFFFF

	MF_SOURCE_READERF_ERROR       uint32 = 0x1
	MF_SOURCE_READERF_ENDOFSTREAM uint32 = 0x2
)

// VT_I8 tags a signed 64-bit PROPVARIANT (VT_UI8 is beside VARIANT).
const VT_I8 uint16 = 20

var (
	MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING = guid(0xfb394f3d, 0xccf1, 0x42ee, 0xbb, 0xb3, 0xf9, 0xb8, 0x45, 0xd5, 0x68, 0x1d)
	MF_MT_VIDEO_ROTATION                     = guid(0xc380465d, 0x2271, 0x428c, 0x9b, 0x83, 0xec, 0xea, 0x3b, 0x4a, 0x85, 0xc1)
	MF_PD_DURATION                           = guid(0x6c990d33, 0xbb8e, 0x477a, 0x85, 0x98, 0x0d, 0x5d, 0x96, 0xfc, 0xd8, 0x8a)
	MFVideoFormat_RGB32                      = mfSubtype(0x16) // D3DFMT_X8R8G8B8
	IID_IMF2DBuffer                          = guid(0x7dc9d5f9, 0x9ed9, 0x44ec, 0x9b, 0xbf, 0x06, 0x00, 0xbb, 0x58, 0x9f, 0xbb)
)

// PROPVARIANT holds the 64-bit integers the source reader takes and
// gives (VT_I8, VT_UI8), padded to the size of the C union.
type PROPVARIANT struct {
	Vt       uint16
	reserved [3]uint16
	Val      int64
	_        uintptr
}

var (
	_ [16 + unsafe.Sizeof(uintptr(0)) - unsafe.Sizeof(PROPVARIANT{})]byte
	_ [unsafe.Sizeof(PROPVARIANT{}) - 16 - unsafe.Sizeof(uintptr(0))]byte
)

// PropVariantClear frees what v holds and empties it.
func PropVariantClear(v *PROPVARIANT) {
	procPropVariantClear.Call(uintptr(unsafe.Pointer(v)))
}

// MFCreateAttributes creates an empty attribute store.
func MFCreateAttributes(out **IMFAttributes, initialSize uint32) HRESULT {
	r, _, _ := procMFCreateAttributes.Call(uintptr(unsafe.Pointer(out)), uintptr(initialSize))
	return hres(r)
}

// MFCreateSourceReaderFromURL opens a source reader for the file at path.
func MFCreateSourceReaderFromURL(path string, attributes *IMFAttributes, out **IMFSourceReader) (HRESULT, error) {
	url, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, fmt.Errorf("mediafoundation: path %q: %w", path, err)
	}
	r, _, _ := procMFCreateSourceReaderFromURL.Call(uintptr(unsafe.Pointer(url)), uintptr(unsafe.Pointer(attributes)), uintptr(unsafe.Pointer(out)))
	return hres(r), nil
}

// IMFSourceReader reads the samples of a media source (mfreadwrite.h).
type IMFSourceReader struct{ vtbl *iMFSourceReaderVtbl }

type iMFSourceReaderVtbl struct {
	iUnknownVtbl
	GetStreamSelection       uintptr
	SetStreamSelection       uintptr
	GetNativeMediaType       uintptr
	GetCurrentMediaType      uintptr
	SetCurrentMediaType      uintptr
	SetCurrentPosition       uintptr
	ReadSample               uintptr
	Flush                    uintptr
	GetServiceForStream      uintptr
	GetPresentationAttribute uintptr
}

// Release releases the object. It is a no-op on a nil receiver.
func (r *IMFSourceReader) Release() {
	if r != nil {
		(*IUnknown)(unsafe.Pointer(r)).Release()
	}
}

// SetStreamSelection selects or deselects a stream.
func (r *IMFSourceReader) SetStreamSelection(stream uint32, selected bool) HRESULT {
	var s uintptr
	if selected {
		s = 1
	}
	h, _, _ := syscall.SyscallN(r.vtbl.SetStreamSelection, uintptr(unsafe.Pointer(r)), uintptr(stream), s)
	return hres(h)
}

// GetNativeMediaType returns a format the stream offers as stored.
func (r *IMFSourceReader) GetNativeMediaType(stream, index uint32, out **IMFMediaType) HRESULT {
	h, _, _ := syscall.SyscallN(r.vtbl.GetNativeMediaType, uintptr(unsafe.Pointer(r)), uintptr(stream), uintptr(index), uintptr(unsafe.Pointer(out)))
	return hres(h)
}

// GetCurrentMediaType returns the format the stream is read in.
func (r *IMFSourceReader) GetCurrentMediaType(stream uint32, out **IMFMediaType) HRESULT {
	h, _, _ := syscall.SyscallN(r.vtbl.GetCurrentMediaType, uintptr(unsafe.Pointer(r)), uintptr(stream), uintptr(unsafe.Pointer(out)))
	return hres(h)
}

// SetCurrentMediaType sets the format the stream is read in.
func (r *IMFSourceReader) SetCurrentMediaType(stream uint32, mt *IMFMediaType) HRESULT {
	h, _, _ := syscall.SyscallN(r.vtbl.SetCurrentMediaType, uintptr(unsafe.Pointer(r)), uintptr(stream), 0, uintptr(unsafe.Pointer(mt)))
	return hres(h)
}

// SetCurrentPosition seeks to a position in 100 ns units (a VT_I8).
func (r *IMFSourceReader) SetCurrentPosition(position *PROPVARIANT) HRESULT {
	var timeFormat GUID // GUID_NULL: 100 ns units
	h, _, _ := syscall.SyscallN(r.vtbl.SetCurrentPosition, uintptr(unsafe.Pointer(r)), uintptr(unsafe.Pointer(&timeFormat)), uintptr(unsafe.Pointer(position)))
	return hres(h)
}

// ReadSample reads the next sample of a stream synchronously. sample is
// nil when flags report a gap or the end.
func (r *IMFSourceReader) ReadSample(stream uint32, flags *uint32, timestamp *int64, sample **IMFSample) HRESULT {
	h, _, _ := syscall.SyscallN(r.vtbl.ReadSample, uintptr(unsafe.Pointer(r)), uintptr(stream), 0, 0,
		uintptr(unsafe.Pointer(flags)), uintptr(unsafe.Pointer(timestamp)), uintptr(unsafe.Pointer(sample)))
	return hres(h)
}

// GetPresentationAttribute reads an attribute of a stream or, for
// MF_SOURCE_READER_MEDIASOURCE, of the presentation.
func (r *IMFSourceReader) GetPresentationAttribute(stream uint32, key *GUID, v *PROPVARIANT) HRESULT {
	h, _, _ := syscall.SyscallN(r.vtbl.GetPresentationAttribute, uintptr(unsafe.Pointer(r)), uintptr(stream), uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(v)))
	return hres(h)
}

// IMF2DBuffer is a buffer of picture rows (mfobjects.h).
type IMF2DBuffer struct{ vtbl *iMF2DBufferVtbl }

type iMF2DBufferVtbl struct {
	iUnknownVtbl
	Lock2D               uintptr
	Unlock2D             uintptr
	GetScanline0AndPitch uintptr
	IsContiguousFormat   uintptr
	GetContiguousLength  uintptr
	ContiguousCopyTo     uintptr
	ContiguousCopyFrom   uintptr
}

// Release releases the object.
func (b *IMF2DBuffer) Release() { (*IUnknown)(unsafe.Pointer(b)).Release() }

// Lock2D locks the buffer and returns its top row and the bytes from one
// row to the next, negative for a bottom-up picture.
func (b *IMF2DBuffer) Lock2D(scanline0 **byte, pitch *int32) HRESULT {
	h, _, _ := syscall.SyscallN(b.vtbl.Lock2D, uintptr(unsafe.Pointer(b)), uintptr(unsafe.Pointer(scanline0)), uintptr(unsafe.Pointer(pitch)))
	return hres(h)
}

// Unlock2D unlocks the buffer.
func (b *IMF2DBuffer) Unlock2D() HRESULT {
	h, _, _ := syscall.SyscallN(b.vtbl.Unlock2D, uintptr(unsafe.Pointer(b)))
	return hres(h)
}
