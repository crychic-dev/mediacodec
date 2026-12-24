//go:build linux && !android

package mediacodec_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/internal/testutil"
	"github.com/crychic-dev/mediacodec/internal/vaapi/sys"
)

// heldNativeFrames is the number of Native frames the tests hold while
// they decode on: as many as a decoder lends.
const heldNativeFrames = 4

// TestNativeDMABuf decodes with VA-API into DMA-BUFs and compares every
// exported picture with the decoder's copy to CPU memory. It reads a linear
// picture through a mapping of its DMA-BUFs, and a tiled one by importing
// the planes as described into a new VA surface and reading that back, so
// that the FD, offset, pitch and modifier of every plane are checked. It holds four frames while it decodes on,
// and reads each one again when it releases it: a surface the decoder
// decoded into while the caller still held it would differ then.
func TestNativeDMABuf(t *testing.T) { testNativeDMABuf(t) }

// TestFakeVAAPINativeDMABuf is TestNativeDMABuf against the fake VA driver,
// whose surfaces export as linear memfds.
func TestFakeVAAPINativeDMABuf(t *testing.T) {
	requireFakeVAAPI(t)
	testNativeDMABuf(t)
}

func testNativeDMABuf(t *testing.T) {
	t.Setenv("MEDIACODEC_BACKENDS", "vaapi")
	type stream struct {
		name  string
		codec mediacodec.Codec
		gen   func(t *testing.T) string
	}
	annexB := func(c mediacodec.Codec, w, h, bframes int) func(*testing.T) string {
		return func(t *testing.T) string { return testutil.GenerateStreamBFrames(t, c, w, h, 30, bframes).Path }
	}
	streams := []stream{
		{"h264/bframes", mediacodec.H264, annexB(mediacodec.H264, 320, 240, 3)},
		{"h264/cropped", mediacodec.H264, annexB(mediacodec.H264, 322, 182, 2)},
		{"hevc/bframes", mediacodec.HEVC, annexB(mediacodec.HEVC, 320, 240, 3)},
		{"hevc/cropped", mediacodec.HEVC, annexB(mediacodec.HEVC, 322, 182, 2)},
		{"vp9", mediacodec.VP9, func(t *testing.T) string { return testutil.GenerateVPX(t, mediacodec.VP9, 322, 182, 30) }},
		{"av1", mediacodec.AV1, func(t *testing.T) string { return testutil.GenerateStream(t, mediacodec.AV1, 320, 240, 30).Path }},
	}
	for _, s := range streams {
		t.Run(s.name, func(t *testing.T) {
			ctx := context.Background()
			dec, err := mediacodec.NewDecoder(ctx, s.codec, mediacodec.WithNativeOutput(mediacodec.NativeDMABuf))
			if errors.Is(err, mediacodec.ErrUnsupported) {
				t.Skipf("no VA-API %s decoder: %v", s.codec, err)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer dec.Close()
			if k := dec.Backend().Native; k != mediacodec.NativeDMABuf {
				t.Skipf("%s exports no DMA-BUFs (native kind %s)", dec.Backend().Device, k)
			}
			units := splitStream(t, s.codec, testutil.ReadFile(t, s.gen(t)))
			cpu, err := mediacodec.NewDecoder(ctx, s.codec)
			if err != nil {
				t.Fatal(err)
			}
			want := decodePackets(t, cpu, units, mediacodec.NV12)
			cpu.Close()
			read := func(t *testing.T, d *mediacodec.DMABufFrame, w, h int) []byte {
				if pix := readDMABuf(t, d, w, h); pix != nil {
					return pix
				}
				return importDMABuf(t, dec.Backend().Device, d, w, h)
			}
			got := decodeDMABuf(t, dec, units, read)
			if len(got) != len(want) {
				t.Fatalf("%d native frames, %d CPU frames", len(got), len(want))
			}
			for i := range got {
				if got[i].width != want[i].width || got[i].height != want[i].height || got[i].pts != want[i].pts {
					t.Fatalf("frame %d: native %dx%d PTS %d, CPU %dx%d PTS %d", i, got[i].width, got[i].height, got[i].pts, want[i].width, want[i].height, want[i].pts)
				}
				if !bytes.Equal(got[i].pix, want[i].pix) {
					t.Fatalf("frame %d: the DMA-BUFs hold another picture than the CPU copy", i)
				}
			}
			t.Logf("%d frames from %s, modifier %#x", len(got), dec.Backend().Device, dmabufModifier)
		})
	}
}

// dmabufModifier is the modifier of the last plane checkDMABufLayout saw,
// for the log.
var dmabufModifier uint64

// decodeDMABuf decodes packets (PTS 3000*i) into Native DMA-BUF frames,
// holding heldNativeFrames of them while it goes on, and returns them read
// back with read.
func decodeDMABuf(t *testing.T, dec mediacodec.Decoder, packets [][]byte, read func(t *testing.T, d *mediacodec.DMABufFrame, w, h int) []byte) []decodedFrame {
	t.Helper()
	ctx := context.Background()
	var out []decodedFrame
	var held []int // indexes into out
	frames := map[int]*mediacodec.Frame{}
	release := func(i int) {
		f := frames[i]
		desc := f.Native().(*mediacodec.DMABufFrame)
		if pix := read(t, desc, f.Width, f.Height); !bytes.Equal(pix, out[i].pix) {
			t.Fatalf("frame %d changed while the caller held it", i)
		}
		fds := []int{desc.Planes[0].FD, desc.Planes[1].FD}
		f.Release()
		for _, fd := range fds {
			if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0); errno != syscall.EBADF {
				t.Fatalf("frame %d: DMA-BUF %d is still open after Release", i, fd)
			}
		}
		delete(frames, i)
	}
	drain := func(final bool) {
		for {
			f, err := dec.Receive(ctx)
			if errors.Is(err, mediacodec.ErrAgain) || err == io.EOF {
				if errors.Is(err, mediacodec.ErrAgain) && final {
					t.Fatal("Receive returned ErrAgain after Flush")
				}
				return
			}
			if err != nil {
				t.Fatalf("Receive: %v", err)
			}
			desc, ok := f.Native().(*mediacodec.DMABufFrame)
			if f.Format != mediacodec.Native || !ok || len(f.Planes) != 0 {
				t.Fatalf("frame %d: format %s, native %T, %d planes", len(out), f.Format, f.Native(), len(f.Planes))
			}
			checkDMABufLayout(t, len(out), desc, f.Width, f.Height)
			out = append(out, decodedFrame{pix: read(t, desc, f.Width, f.Height), width: f.Width, height: f.Height, pts: f.PTS})
			frames[len(out)-1] = f
			held = append(held, len(out)-1)
			if len(held) > heldNativeFrames {
				release(held[0])
				held = held[1:]
			}
		}
	}
	var pts int64
	for _, p := range packets {
		if err := dec.Send(ctx, mediacodec.Packet{Data: p, PTS: pts}); err != nil {
			t.Fatalf("Send with %d frames held: %v", len(held), err)
		}
		pts += 3000
		drain(false)
	}
	if err := dec.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	drain(true)
	for _, i := range held {
		release(i)
	}
	return out
}

// checkDMABufLayout checks that the planes describe an NV12 picture of
// width x height as two single-plane imports.
func checkDMABufLayout(t *testing.T, i int, d *mediacodec.DMABufFrame, width, height int) {
	t.Helper()
	if d.Format != mediacodec.SurfaceNV12 || len(d.Planes) != 2 || d.Visible.Dx() != width || d.Visible.Dy() != height {
		t.Fatalf("frame %d: %s, %d planes, visible %v for %dx%d", i, d.Format, len(d.Planes), d.Visible, width, height)
	}
	for p, want := range []uint32{mediacodec.DRMFormatR8, mediacodec.DRMFormatGR88} {
		pl := d.Planes[p]
		w, h := d.Format.PlaneSize(p, d.Planes[0].Width, d.Planes[0].Height)
		if pl.FourCC != want || pl.FD < 0 || pl.Width != w || pl.Height != h || pl.Pitch < pl.Width*uint32(p+1) {
			t.Fatalf("frame %d plane %d: %+v", i, p, pl)
		}
		dmabufModifier = pl.Modifier
		if p == 0 && (uint32(d.Visible.Max.X) > pl.Width || uint32(d.Visible.Max.Y) > pl.Height) {
			t.Fatalf("frame %d: visible %v outside the %dx%d plane", i, d.Visible, pl.Width, pl.Height)
		}
	}
}

// readDMABuf reads the visible picture of a linear DMABufFrame into a
// tightly packed NV12 copy, through a mapping of its DMA-BUFs. It returns
// nil for tiled layouts, which only the GPU reads.
func readDMABuf(t *testing.T, d *mediacodec.DMABufFrame, width, height int) []byte {
	t.Helper()
	for _, pl := range d.Planes {
		if pl.Modifier != mediacodec.DRMFormatModLinear {
			return nil
		}
	}
	out := make([]byte, 0, mediacodec.NV12.FrameSize(width, height))
	for p, pl := range d.Planes {
		rows, rowBytes := mediacodec.NV12.PlaneLayout(p, width, height)
		x, y := d.Visible.Min.X, d.Visible.Min.Y
		if p == 1 {
			x, y = x/2*2, y/2
		}
		mem := mapDMABuf(t, pl.FD)
		start := int(pl.Offset) + y*int(pl.Pitch) + x
		for r := 0; r < rows; r++ {
			o := start + r*int(pl.Pitch)
			out = append(out, mem[o:o+rowBytes]...)
		}
		unmapDMABuf(t, pl.FD, mem)
	}
	return out
}

// DMA_BUF_IOCTL_SYNC and its flags, from linux/dma-buf.h.
const (
	dmaBufIoctlSync = 0x40086200
	dmaBufSyncRead  = 1
	dmaBufSyncStart = 0
	dmaBufSyncEnd   = 4
)

func dmaBufSync(t *testing.T, fd int, flags uint64) {
	t.Helper()
	// ENOTTY: a memfd of the fake VA driver, which needs no sync.
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), dmaBufIoctlSync, uintptr(unsafe.Pointer(&flags))); errno != 0 && errno != syscall.ENOTTY {
		t.Fatalf("DMA_BUF_IOCTL_SYNC: %v", errno)
	}
}

func mapDMABuf(t *testing.T, fd int) []byte {
	t.Helper()
	size, err := syscall.Seek(fd, 0, io.SeekEnd)
	if err != nil {
		t.Fatalf("DMA-BUF size: %v", err)
	}
	mem, err := syscall.Mmap(fd, 0, int(size), syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		t.Fatalf("mmap DMA-BUF: %v", err)
	}
	dmaBufSync(t, fd, dmaBufSyncStart|dmaBufSyncRead)
	return mem
}

func unmapDMABuf(t *testing.T, fd int, mem []byte) {
	t.Helper()
	dmaBufSync(t, fd, dmaBufSyncEnd|dmaBufSyncRead)
	if err := syscall.Munmap(mem); err != nil {
		t.Fatal(fmt.Errorf("munmap DMA-BUF: %w", err))
	}
}

// importDMABuf reads the visible picture of a DMABufFrame by creating a VA
// surface on its DMA-BUFs, described as one NV12 layer of two planes, on
// the render node of device (a BackendInfo.Device "vendor (path)").
func importDMABuf(t *testing.T, device string, d *mediacodec.DMABufFrame, width, height int) []byte {
	t.Helper()
	path := device[strings.LastIndex(device, "(")+1 : len(device)-1]
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(&os.PathError{Op: "open", Path: path, Err: err})
	}
	defer syscall.Close(fd)
	dpy := sys.GetDisplayDRM(int32(fd))
	sys.InstallMessageCallbacks(dpy)
	var major, minor int32
	if dpy == 0 || sys.Initialize(dpy, &major, &minor) != sys.StatusSuccess {
		t.Fatalf("cannot open a VA display on %s", path)
	}
	defer sys.Terminate(dpy)

	desc := sys.DRMPRIMESurfaceDescriptor{Fourcc: sys.FourccNV12, Width: d.Planes[0].Width, Height: d.Planes[0].Height, NumLayers: 1}
	layer := &desc.Layers[0]
	layer.DRMFormat, layer.NumPlanes = sys.FourccNV12, 2 // DRM_FORMAT_NV12 is the same FourCC
	for p, pl := range d.Planes {
		obj := -1
		for i := 0; i < int(desc.NumObjects); i++ {
			if int(desc.Objects[i].FD) == pl.FD {
				obj = i
			}
		}
		if obj < 0 {
			size, err := syscall.Seek(pl.FD, 0, io.SeekEnd)
			if err != nil {
				t.Fatalf("DMA-BUF size: %v", err)
			}
			obj = int(desc.NumObjects)
			desc.Objects[obj] = sys.DRMPRIMEObject{FD: int32(pl.FD), Size: uint32(size), Modifier: pl.Modifier}
			desc.NumObjects++
		}
		layer.ObjectIndex[p], layer.Offset[p], layer.Pitch[p] = uint32(obj), pl.Offset, pl.Pitch
	}
	attribs := []sys.SurfaceAttrib{
		sys.IntegerAttrib(sys.SurfaceAttribPixelFormat, int32(sys.FourccNV12)),
		sys.IntegerAttrib(sys.SurfaceAttribMemoryType, int32(sys.SurfaceAttribMemTypeDRMPrime2)),
		{Type: sys.SurfaceAttribExternalBufferDescriptor, Flags: sys.SurfaceAttribSettable,
			Value: sys.GenericValue{Type: sys.GenericValueTypePointer, Value: uint64(uintptr(unsafe.Pointer(&desc)))}},
	}
	var surface uint32
	st := sys.CreateSurfaces(dpy, sys.RTFormatYUV420, desc.Width, desc.Height, &surface, 1, &attribs[0], uint32(len(attribs)))
	runtime.KeepAlive(&desc)
	if st != sys.StatusSuccess {
		t.Fatalf("importing the DMA-BUFs into a VA surface: %s", sys.StatusString(st))
	}
	defer sys.DestroySurfaces(dpy, &surface, 1)

	var img sys.Image
	format := sys.ImageFormat{Fourcc: sys.FourccNV12, ByteOrder: sys.LSBFirst, BitsPerPixel: 12}
	if st := sys.CreateImage(dpy, &format, int32(desc.Width), int32(desc.Height), &img); st != sys.StatusSuccess {
		t.Fatalf("vaCreateImage: %s", sys.StatusString(st))
	}
	defer sys.DestroyImage(dpy, img.ImageID)
	if st := sys.GetImage(dpy, surface, 0, 0, desc.Width, desc.Height, img.ImageID); st != sys.StatusSuccess {
		t.Fatalf("vaGetImage: %s", sys.StatusString(st))
	}
	var base *byte
	if st := sys.MapBuffer(dpy, img.Buf, &base); st != sys.StatusSuccess {
		t.Fatalf("vaMapBuffer: %s", sys.StatusString(st))
	}
	defer sys.UnmapBuffer(dpy, img.Buf)
	mem := unsafe.Slice(base, int(img.DataSize))
	out := make([]byte, 0, mediacodec.NV12.FrameSize(width, height))
	for p := 0; p < 2; p++ {
		rows, rowBytes := mediacodec.NV12.PlaneLayout(p, width, height)
		x, y := d.Visible.Min.X, d.Visible.Min.Y
		if p == 1 {
			x, y = x/2*2, y/2
		}
		start := int(img.Offsets[p]) + y*int(img.Pitches[p]) + x
		for r := 0; r < rows; r++ {
			o := start + r*int(img.Pitches[p])
			out = append(out, mem[o:o+rowBytes]...)
		}
	}
	return out
}
