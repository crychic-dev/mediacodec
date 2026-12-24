//go:build windows && (amd64 || arm64)

package sys

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Textures shared with another device through an NT handle and guarded by
// a keyed mutex (d3d11.h, dxgi1_2.h).
const (
	D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX uint32 = 0x100
	D3D11_RESOURCE_MISC_SHARED_NTHANDLE   uint32 = 0x800

	DXGI_SHARED_RESOURCE_READ  uint32 = 0x80000000
	DXGI_SHARED_RESOURCE_WRITE uint32 = 1
)

var (
	IID_IDXGIResource1  = guid(0x30961379, 0x4609, 0x4a41, 0x99, 0x8e, 0x54, 0xfe, 0x56, 0x7e, 0xe0, 0xc1)
	IID_IDXGIKeyedMutex = guid(0x9d8e1289, 0xd7b3, 0x465f, 0x81, 0x26, 0x25, 0x0e, 0x34, 0x9a, 0xf8, 0x5d)
)

// vtable slots after IUnknown, IDXGIObject's four entries and
// IDXGIDeviceSubObject::GetDevice.
const (
	slotCreateSharedHandle = 13 // IDXGIResource1, after IDXGIResource's four and CreateSubresourceSurface
	slotAcquireSync        = 8  // IDXGIKeyedMutex
	slotReleaseSync        = 9
)

// CreateSharedHandle returns a new NT handle to tex, which must have been
// created with D3D11_RESOURCE_MISC_SHARED_NTHANDLE. The caller closes it.
func CreateSharedHandle(tex *ID3D11Texture2D) (windows.Handle, HRESULT) {
	var res *IUnknown
	if hr := tex.Unknown().QueryInterface(&IID_IDXGIResource1, unsafe.Pointer(&res)); hr.Failed() || res == nil {
		return 0, hr
	}
	defer res.Release()
	var h windows.Handle
	r, _, _ := syscall.SyscallN(slot(res, slotCreateSharedHandle), uintptr(unsafe.Pointer(res)), 0,
		uintptr(DXGI_SHARED_RESOURCE_READ|DXGI_SHARED_RESOURCE_WRITE), 0, uintptr(unsafe.Pointer(&h)))
	return h, hres(r)
}

// IDXGIKeyedMutex guards a texture created with
// D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX.
type IDXGIKeyedMutex struct{ IUnknown }

// KeyedMutex returns the keyed mutex of tex (AddRef'd).
func KeyedMutex(tex *ID3D11Texture2D) (*IDXGIKeyedMutex, HRESULT) {
	var m *IDXGIKeyedMutex
	hr := tex.Unknown().QueryInterface(&IID_IDXGIKeyedMutex, unsafe.Pointer(&m))
	return m, hr
}

// AcquireSync waits up to ms milliseconds for the mutex to be released
// with key and takes it. It returns S_OK once taken; WAIT_TIMEOUT and
// WAIT_ABANDONED are success codes that do not take it.
func (m *IDXGIKeyedMutex) AcquireSync(key uint64, ms uint32) HRESULT {
	r, _, _ := syscall.SyscallN(slot(&m.IUnknown, slotAcquireSync), uintptr(unsafe.Pointer(m)), uintptr(key), uintptr(ms))
	return hres(r)
}

// ReleaseSync releases the mutex with key, making the device's work on the
// texture visible to the next holder.
func (m *IDXGIKeyedMutex) ReleaseSync(key uint64) HRESULT {
	r, _, _ := syscall.SyscallN(slot(&m.IUnknown, slotReleaseSync), uintptr(unsafe.Pointer(m)), uintptr(key))
	return hres(r)
}
