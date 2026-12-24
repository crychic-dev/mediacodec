//go:build windows && (amd64 || arm64)

package mediafoundation

import (
	"image"
	"sync"

	"golang.org/x/sys/windows"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/platform/mediafoundation/sys"
)

// sharedKey is the key of the keyed mutex of a shared texture, both for
// acquiring and releasing, in the decoder and in the reader: the frame's
// lifetime, not the key, orders their access.
const sharedKey = 0

// acquireTimeout bounds the wait for a reader to give a shared texture's
// mutex back, in milliseconds.
const acquireTimeout = 1000

// sharedTexture is a texture of the native frame pool.
type sharedTexture struct {
	tex   *sys.ID3D11Texture2D
	mutex *sys.IDXGIKeyedMutex
	desc  sys.D3D11_TEXTURE2D_DESC
}

func (s *sharedTexture) release() {
	s.mutex.Release()
	s.tex.Release()
}

// texturePool holds the shareable textures decoded pictures are copied
// into for Native frames. Frames give their texture back from any
// goroutine, after Close too, so it has its own lock.
type texturePool struct {
	mu     sync.Mutex
	free   []*sharedTexture
	closed bool
}

// get returns a free texture of desc's size and format, creating one when
// none is left.
func (p *texturePool) get(dev *sys.ID3D11Device, desc sys.D3D11_TEXTURE2D_DESC) (*sharedTexture, error) {
	p.mu.Lock()
	for i, s := range p.free {
		if s.desc.Width == desc.Width && s.desc.Height == desc.Height && s.desc.Format == desc.Format {
			p.free = append(p.free[:i], p.free[i+1:]...)
			p.mu.Unlock()
			return s, nil
		}
	}
	// Textures of an older size are not used again.
	for _, s := range p.free {
		s.release()
	}
	p.free = p.free[:0]
	p.mu.Unlock()

	sd := sys.D3D11_TEXTURE2D_DESC{
		Width:       desc.Width,
		Height:      desc.Height,
		MipLevels:   1,
		ArraySize:   1,
		Format:      desc.Format,
		SampleCount: 1,
		Usage:       sys.D3D11_USAGE_DEFAULT,
		BindFlags:   sys.D3D11_BIND_SHADER_RESOURCE,
		MiscFlags:   sys.D3D11_RESOURCE_MISC_SHARED_NTHANDLE | sys.D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX,
	}
	s := &sharedTexture{desc: sd}
	if hr := dev.CreateTexture2D(&sd, &s.tex); hr.Failed() || s.tex == nil {
		return nil, backendErr("ID3D11Device::CreateTexture2D(shared)", hr)
	}
	m, hr := sys.KeyedMutex(s.tex)
	if hr.Failed() || m == nil {
		s.tex.Release()
		return nil, backendErr("QueryInterface(IDXGIKeyedMutex)", hr)
	}
	s.mutex = m
	return s, nil
}

// put gives a texture back, or releases it once the pool is closed.
func (p *texturePool) put(s *sharedTexture) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		s.release()
		return
	}
	p.free = append(p.free, s)
}

// close releases the free textures; those still lent go when their frames
// are released.
func (p *texturePool) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, s := range p.free {
		s.release()
	}
	p.free = nil
}

// nativeFrame copies subresource sub of the decoder texture tex into a
// shared texture on the GPU and returns that as a Native frame.
func (d *decoder) nativeFrame(tex *sys.ID3D11Texture2D, sub uint32, desc sys.D3D11_TEXTURE2D_DESC, pts int64) (*codec.Frame, error) {
	format := codec.SurfaceNV12
	if desc.Format == sys.DXGI_FORMAT_P010 {
		format = codec.SurfaceP010
	}
	crop := d.crop
	if crop.empty() {
		crop = rect{0, 0, int(desc.Width), int(desc.Height)}
	}
	crop = crop.clampTo(int(desc.Width), int(desc.Height))
	if crop.empty() {
		return nil, &codec.BackendError{Backend: Name, Op: "read frame", Message: "empty picture area"}
	}
	s, err := d.textures.get(d.dev.device, desc)
	if err != nil {
		return nil, err
	}
	if hr := s.mutex.AcquireSync(sharedKey, acquireTimeout); hr != sys.S_OK {
		d.textures.put(s)
		return nil, backendErr("IDXGIKeyedMutex::AcquireSync", hr)
	}
	d.dev.context.CopySubresource(s.tex, 0, tex, sub)
	if hr := s.mutex.ReleaseSync(sharedKey); hr.Failed() {
		d.textures.put(s)
		return nil, backendErr("IDXGIKeyedMutex::ReleaseSync", hr)
	}
	handle, hr := sys.CreateSharedHandle(s.tex)
	if hr.Failed() {
		d.textures.put(s)
		return nil, backendErr("IDXGIResource1::CreateSharedHandle", hr)
	}
	native := &codec.D3D11Frame{
		Format:     format,
		Visible:    image.Rect(crop.x, crop.y, crop.x+crop.w, crop.y+crop.h),
		Handle:     uintptr(handle),
		Width:      desc.Width,
		Height:     desc.Height,
		AcquireKey: sharedKey,
		ReleaseKey: sharedKey,
	}
	f := &codec.Frame{Width: crop.w, Height: crop.h, Format: codec.Native, PTS: pts}
	codec.SetNative(f, native)
	pool := d.textures
	codec.SetRelease(f, func() {
		windows.CloseHandle(handle)
		pool.put(s)
	})
	return f, nil
}
