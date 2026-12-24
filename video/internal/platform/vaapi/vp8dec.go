//go:build linux && !android

package vaapi

import (
	"unsafe"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/parse/vpx"
	"github.com/crychic-dev/mediacodec/video/internal/platform/vaapi/sys"
)

type vp8Decoder struct {
	state             vpx.VP8State
	last, golden, alt *surface
}

func (st *vp8Decoder) update(f *vpx.VP8Frame, s *surface) {
	if st.last != nil {
		st.last.inDPB = false
		st.golden.inDPB = false
		st.alt.inDPB = false
	}
	last, golden, alt := st.last, st.golden, st.alt
	if f.RefreshAlt {
		st.alt = s
	} else if f.CopyAlt != 0 {
		st.alt = [3]*surface{nil, last, golden}[f.CopyAlt]
	}
	if f.RefreshGolden {
		st.golden = s
	} else if f.CopyGolden != 0 {
		st.golden = [3]*surface{nil, last, alt}[f.CopyGolden]
	}
	if f.RefreshLast {
		st.last = s
	}
	st.last.inDPB = true
	st.golden.inDPB = true
	st.alt.inDPB = true
}

func (st *vp8Decoder) picture(f *vpx.VP8Frame, w, h int) sys.PictureParameterBufferVP8 {
	p := sys.PictureParameterBufferVP8{Width: uint32(w), Height: uint32(h), Last: sys.InvalidSurface, Golden: sys.InvalidSurface, Alt: sys.InvalidSurface, OutOfLoop: sys.InvalidSurface,
		Tree: st.state.Tree, Levels: f.Levels, RefDelta: st.state.RefDelta, ModeDelta: st.state.ModeDelta,
		SkipProb: f.SkipProb, IntraProb: f.Intra, LastProb: f.Last, GoldenProb: f.Golden,
		Y: f.Probs.Y, UV: f.Probs.UV, MV: f.Probs.MV, Range: f.Range, Value: f.Value, Count: f.Count}
	if st.last != nil {
		p.Last, p.Golden, p.Alt = st.last.id, st.golden.id, st.alt.id
	}
	if f.Keyframe {
		p.Y = [4]uint8{145, 156, 163, 128}
		p.UV = [3]uint8{142, 114, 183}
	}
	p.Fields = uint32(f.Profile)<<1 | uint32(f.Sharpness)<<8
	p.Fields |= uint32(b2u8(!f.Keyframe)) | uint32(b2u8(f.Segmented))<<4 | uint32(b2u8(f.UpdateMap))<<5 |
		uint32(b2u8(f.UpdateData))<<6 | uint32(b2u8(f.Simple))<<7 | uint32(b2u8(f.Adjust))<<11 |
		uint32(b2u8(f.UpdateDelta))<<12 | uint32(b2u8(f.BiasGolden))<<13 | uint32(b2u8(f.BiasAlt))<<14 |
		uint32(b2u8(f.Skip))<<15 | uint32(b2u8(f.Level == 0))<<16
	return p
}

func (d *decoder) sendVP8(packet codec.Packet) error {
	if d.outputFull() {
		return codec.ErrAgain
	}
	st := d.vp8
	if d.waitKeyframe && len(packet.Data) >= 3 && packet.Data[0]&1 != 0 {
		return nil
	}
	f, err := st.state.Parse(packet.Data)
	d.waitKeyframe = true
	if err != nil {
		return codec.ErrInvalidData
	}
	if f.Keyframe && (d.seq == nil || d.seq.width != f.Width || d.seq.height != f.Height) {
		if f.Width > 8192 || f.Height > 8192 {
			return unsupported(codec.VP8, "picture exceeds 8192 pixels per dimension")
		}
		st.last, st.golden, st.alt = nil, nil, nil
		if err := d.setupSequence(decodeProfiles(codec.VP8), f.Width, f.Height, 3, 0, "VP8"); err != nil {
			return err
		}
	}
	s := d.freeSurface()
	if s == nil {
		return codec.ErrInvalidData
	}
	p := st.picture(&f, d.seq.width, d.seq.height)
	prob := sys.ProbabilityDataBufferVP8{Coef: f.Probs.Coef}
	iq := sys.IQMatrixBufferVP8{Quant: f.Quant}
	data := packet.Data[f.Offset:]
	sl := sys.SliceParameterBufferVP8{Size: uint32(len(data)), MacroblockBits: f.MacroblockBits, Partitions: f.Partitions, Sizes: f.Sizes}
	defer d.destroyBuffers()
	if err := d.createBuffer(sys.PictureParameterBufferType, int(unsafe.Sizeof(p)), unsafe.Pointer(&p)); err != nil {
		return err
	}
	if err := d.createBuffer(sys.ProbabilityBufferType, int(unsafe.Sizeof(prob)), unsafe.Pointer(&prob)); err != nil {
		return err
	}
	if err := d.createBuffer(sys.IQMatrixBufferType, int(unsafe.Sizeof(iq)), unsafe.Pointer(&iq)); err != nil {
		return err
	}
	if err := d.createBuffer(sys.SliceParameterBufferType, int(unsafe.Sizeof(sl)), unsafe.Pointer(&sl)); err != nil {
		return err
	}
	if err := d.createBuffer(sys.SliceDataBufferType, len(data), unsafe.Pointer(&data[0])); err != nil {
		return err
	}
	if err := d.renderBuffers(s); err != nil {
		return err
	}
	st.update(&f, s)
	d.waitKeyframe = false
	if f.Show {
		return d.outputSurface(s, d.seq.width, d.seq.height, packet.PTS)
	}
	return nil
}
