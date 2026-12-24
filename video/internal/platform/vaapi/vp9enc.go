//go:build linux && !android

package vaapi

import (
	"unsafe"

	"github.com/crychic-dev/mediacodec/internal/bitstream"
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/parse/vpx"
	"github.com/crychic-dev/mediacodec/video/internal/platform/vaapi/sys"
)

func (e *encoder) vp9Picture(key bool) sys.EncPictureParameterBufferVP9 {
	w, h := uint32(e.cfg.Width), uint32(e.cfg.Height)
	p := sys.EncPictureParameterBufferVP9{SourceWidth: w, SourceHeight: h, Width: w, Height: h, Recon: e.recon[e.reconIdx], CodedBuffer: e.codedBuf,
		Fields: 1<<1 | 1<<8 | 1<<11, Refresh: 255, Quant: uint8(4 * e.qp), FilterLevel: uint8(e.qp), RefDelta: [4]int8{1, 0, -1, -1}}
	// Refresh all slots together so that the two reconstruction surfaces
	// alternate without leaving an older slot pointing at the render target.
	for i := range p.References {
		p.References[i] = sys.InvalidSurface
		if !key {
			p.References[i] = e.recon[e.reconIdx^1]
		}
	}
	if key {
		p.RefFlags = 1
	} else {
		p.RefFlags = 1 << 1
		p.Fields |= 1 | 4<<5
	}
	for 64<<p.TileColumns < (w+63)/64 {
		p.TileColumns++
	}
	return p
}

// The driver patches the uncompressed header at these bit offsets after
// rate control and entropy coding, including the compressed header size.
func vp9FrameHeader(p *sys.EncPictureParameterBufferVP9, bt709 bool) []byte {
	w := bitstream.NewWriter()
	key := p.Fields&1 == 0
	w.WriteBits(2, 2)
	w.WriteBits(0, 3)
	w.WriteFlag(!key)
	w.WriteFlag(true)
	w.WriteFlag(false)
	if key {
		w.WriteBits(0x498342, 24)
		if bt709 {
			w.WriteBits(2, 3)
		} else {
			w.WriteBits(1, 3)
		}
		w.WriteFlag(false)
		w.WriteBits(uint64(p.Width-1), 16)
		w.WriteBits(uint64(p.Height-1), 16)
		w.WriteFlag(false)
	} else {
		w.WriteBits(0, 2)
		w.WriteBits(uint64(p.Refresh), 8)
		w.WriteBits(0, 12)
		w.WriteFlag(true) // use last reference dimensions
		w.WriteFlag(false)
		w.WriteFlag(false)
		w.WriteFlag(true) // switchable interpolation
	}
	w.WriteBits(12, 4) // refresh context 0, parallel decoding
	p.FilterOffset = uint16(w.Len())
	w.WriteBits(uint64(p.FilterLevel), 6)
	w.WriteBits(0, 3)
	w.WriteBits(3, 2)
	for i, deltas := range [][]int8{p.RefDelta[:], p.ModeDelta[:]} {
		if i == 0 {
			p.RefOffset = uint16(w.Len())
		} else {
			p.ModeOffset = uint16(w.Len())
		}
		for _, d := range deltas {
			w.WriteFlag(true)
			w.WriteBits(uint64(max(d, -d)), 6)
			w.WriteFlag(d < 0)
		}
	}
	p.QuantOffset = uint16(w.Len())
	w.WriteBits(uint64(p.Quant), 8)
	w.WriteBits(0, 3)
	p.SegmentOffset = uint16(w.Len())
	p.SegmentBits = 1
	w.WriteFlag(false)
	if ((p.Width+63)/64)>>(p.TileColumns+1) >= 4 {
		w.WriteFlag(false)
	}
	w.WriteFlag(false)
	p.PartitionOffset = uint16(w.Len())
	w.WriteBits(0, 16)
	return w.Bytes()
}

func (e *encoder) encodeVP9Picture(surface uint32, key bool) ([]byte, error) {
	defer e.destroyBuffers()
	if key {
		e.framesSinceIDR = 0
		seq := sys.EncSequenceParameterBufferVP9{MaxWidth: uint32(e.cfg.Width), MaxHeight: uint32(e.cfg.Height), KeyMax: uint32(e.gop), IntraPeriod: uint32(e.gop), BitsPerSecond: e.peakBits}
		if err := e.newBuffer(sys.EncSequenceParameterBufferType, int(unsafe.Sizeof(seq)), unsafe.Pointer(&seq)); err != nil {
			return nil, err
		}
	}
	if key || e.rcChanged {
		if err := e.addRateControlBuffers(); err != nil {
			return nil, err
		}
	}
	p := e.vp9Picture(key)
	header := vp9FrameHeader(&p, e.cfg.BT709)
	if err := e.newBuffer(sys.EncPictureParameterBufferType, int(unsafe.Sizeof(p)), unsafe.Pointer(&p)); err != nil {
		return nil, err
	}
	if e.packed != 0 {
		typ := sys.EncPackedHeaderTypePicture
		if e.packed == sys.EncPackedHeaderRawData {
			typ = sys.EncPackedHeaderTypeRawData
		}
		if err := e.addPackedHeader(typ, header, len(header)*8, false); err != nil {
			return nil, err
		}
	}
	var seg sys.EncSegmentParamsVP9
	if err := e.newBuffer(sys.QMatrixBufferType, int(unsafe.Sizeof(seg)), unsafe.Pointer(&seg)); err != nil {
		return nil, err
	}
	return e.submit(surface)
}

func vp9Packet(data []byte, pts int64) (codec.Packet, error) {
	h, err := vpx.ParseVP9(data)
	if err != nil || h.Profile != 0 || !h.Show {
		return codec.Packet{}, &codec.BackendError{Backend: Name, Op: "encode", Message: "expected a shown VP9 profile 0 frame"}
	}
	return codec.Packet{Data: data, PTS: pts, DTS: pts, Keyframe: h.Keyframe}, nil
}
