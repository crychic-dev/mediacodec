//go:build linux && !android

package vaapi

import (
	"unsafe"

	"github.com/crychic-dev/mediacodec/internal/bitstream"
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/parse/vpx"
	"github.com/crychic-dev/mediacodec/video/internal/platform/vaapi/sys"
)

type vp9Decoder struct {
	slots [8]*surface
	state vp9State
}

type vp9State struct {
	refDelta  [4]int
	modeDelta [2]int
	absolute  bool
	segments  [8]vp9Segment
	tree      [7]uint8
	pred      [3]uint8
}

type vp9Segment struct {
	quant, filter       int
	hasQuant, hasFilter bool
	flags               uint16
}

type vp9Reader struct {
	*bitstream.Reader
	failed bool
}

func (r *vp9Reader) bits(n int) int {
	v, err := r.ReadBits(n)
	r.failed = r.failed || err != nil
	return int(v)
}

func (r *vp9Reader) flag() bool { return r.bits(1) != 0 }

func (r *vp9Reader) signed(n int) int {
	v := r.bits(n)
	if r.flag() {
		return -v
	}
	return v
}

func (r *vp9Reader) delta() int {
	if r.flag() {
		return r.signed(4)
	}
	return 0
}

func (r *vp9Reader) prob() uint8 {
	if r.flag() {
		return uint8(r.bits(8))
	}
	return 255
}

type vp9Picture struct {
	param   sys.DecPictureParameterBufferVP9
	slice   sys.SliceParameterBufferVP9
	refresh int
}

// parse reads the rest of the profile 0 uncompressed header (VP9 section
// 6.2). The driver consumes the compressed header and tile data itself.
func (st *vp9Decoder) parse(data []byte, h vpx.Header) (vp9Picture, error) {
	var pic vp9Picture
	p := &pic.param
	p.BitDepth = 8
	p.PredProbs = [3]uint8{255, 255, 255}
	p.Fields = 3 // subsampling_x and subsampling_y
	r := vp9Reader{Reader: bitstream.New(data)}
	r.bits(8)
	resilient := data[0]&1 != 0
	intra := false
	w, height := h.Width, h.Height
	if h.Show {
		p.Fields |= 1 << 3
	}
	if resilient {
		p.Fields |= 1 << 4
	}
	if h.Keyframe {
		if h.ColorSpace == 7 {
			return pic, codec.ErrInvalidData
		}
		r.bits(28)
		r.bits(32)
		pic.refresh = 255
	} else {
		p.Fields |= 1 << 2
		intra = !h.Show && r.flag()
		if !resilient {
			p.Fields |= uint32(r.bits(2)) << 11
		}
		if intra {
			p.Fields |= 1 << 5
			if r.bits(24) != 0x498342 {
				return pic, codec.ErrInvalidData
			}
		}
		pic.refresh = r.bits(8)
		if !intra {
			var refs [3]*surface
			for i := range refs {
				idx := r.bits(3)
				refs[i] = st.slots[idx]
				if refs[i] == nil {
					return pic, codec.ErrInvalidData
				}
				p.Fields |= uint32(idx|r.bits(1)<<3) << (19 + 4*i)
			}
			for _, s := range refs {
				if r.flag() {
					w, height = s.width, s.height
					break
				}
			}
		}
		if w == 0 {
			w, height = r.bits(16)+1, r.bits(16)+1
		}
	}
	if w > 8192 || height > 8192 {
		return pic, unsupported(codec.VP9, "picture exceeds 8192 pixels per dimension")
	}
	p.Width, p.Height = uint16(w), uint16(height)
	if r.flag() { // render size
		r.bits(32)
	}
	if !h.Keyframe && !intra {
		p.Fields |= uint32(r.bits(1)) << 6
		filter := 4
		if !r.flag() {
			filter = [4]int{1, 0, 2, 3}[r.bits(2)]
		}
		p.Fields |= uint32(filter) << 7
	}
	if resilient {
		p.Fields |= 1 << 10
	} else {
		p.Fields |= uint32(r.bits(1)) << 13
		p.Fields |= uint32(r.bits(1)) << 10
	}
	p.Fields |= uint32(r.bits(2)) << 14
	if h.Keyframe || intra || resilient {
		st.state = vp9State{pred: [3]uint8{255, 255, 255}, refDelta: [4]int{1, 0, -1, -1}}
	}
	st.state.readSegments(&r, &pic)
	sbCols := (w + 63) / 64
	for 64<<p.TileColumns < sbCols {
		p.TileColumns++
	}
	for sbCols>>(p.TileColumns+1) >= 4 && r.flag() {
		p.TileColumns++
	}
	if r.flag() {
		p.TileRows = 1 + uint8(r.bits(1))
	}
	p.PartitionSize = uint16(r.bits(16))
	p.HeaderBytes = uint8((r.Pos() + 7) / 8)
	if r.failed || p.PartitionSize == 0 || int(p.HeaderBytes)+int(p.PartitionSize) >= len(data) {
		return pic, codec.ErrInvalidData
	}
	pic.slice.Size = uint32(len(data))
	for i, s := range st.slots {
		p.References[i] = sys.InvalidSurface
		if s != nil {
			p.References[i] = s.id
		}
	}
	return pic, nil
}

func (st *vp9State) readSegments(r *vp9Reader, pic *vp9Picture) {
	p := &pic.param
	level := r.bits(6)
	p.FilterLevel = uint8(level)
	p.Sharpness = uint8(r.bits(3))
	deltas := r.flag()
	if deltas && r.flag() {
		for _, values := range [][]int{st.refDelta[:], st.modeDelta[:]} {
			for i := range values {
				if r.flag() {
					values[i] = r.signed(6)
				}
			}
		}
	}
	q := r.bits(8)
	ydc, uvdc, uvac := r.delta(), r.delta(), r.delta()
	if q == 0 && ydc == 0 && uvdc == 0 && uvac == 0 {
		p.Fields |= 1 << 31
	}
	enabled := r.flag()
	if enabled {
		p.Fields |= 1 << 16
		if r.flag() {
			p.Fields |= 1 << 18
			for i := range st.tree {
				st.tree[i] = r.prob()
			}
			temporal := r.flag()
			if temporal {
				p.Fields |= 1 << 17
			}
			for i := range st.pred {
				st.pred[i] = 255
				if temporal {
					st.pred[i] = r.prob()
				}
			}
		}
		if r.flag() {
			st.absolute = r.flag()
			for i := range st.segments {
				var s vp9Segment
				s.hasQuant = r.flag()
				if s.hasQuant {
					s.quant = r.signed(8)
				}
				s.hasFilter = r.flag()
				if s.hasFilter {
					s.filter = r.signed(6)
				}
				if r.flag() {
					s.flags = 1 | uint16(r.bits(2))<<1
				}
				if r.flag() {
					s.flags |= 8
				}
				st.segments[i] = s
			}
		}
		p.TreeProbs, p.PredProbs = st.tree, st.pred
	}
	for i := range pic.slice.Segments {
		if !enabled && i > 0 {
			break
		}
		s := &pic.slice.Segments[i]
		seg := st.segments[i]
		base, lf := q, level
		if enabled {
			s.Flags = seg.flags
			if seg.hasQuant {
				if st.absolute {
					base = 0
				}
				base = min(255, max(0, base+seg.quant))
			}
			if seg.hasFilter {
				if st.absolute {
					lf = 0
				}
				lf = min(63, max(0, lf+seg.filter))
			}
		}
		s.LumaAC = vp9AC[base]
		s.LumaDC = vp9DC[min(255, max(0, base+ydc))]
		s.ChromaAC = vp9AC[min(255, max(0, base+uvac))]
		s.ChromaDC = vp9DC[min(255, max(0, base+uvdc))]
		for ref := range s.FilterLevel {
			for mode := range s.FilterLevel[ref] {
				v := lf
				if deltas {
					v += st.refDelta[ref] << (level >> 5)
					if ref != 0 {
						v += st.modeDelta[mode] << (level >> 5)
					}
				}
				s.FilterLevel[ref][mode] = uint8(min(63, max(0, v)))
			}
		}
	}
}

func (d *decoder) sendVP9(p codec.Packet) error {
	if d.outputFull() {
		return codec.ErrAgain
	}
	err := vpx.DecodeFrames(codec.VP9, p.Data, &d.waitKeyframe, func(data []byte) error { return d.decodeVP9(data, p.PTS) })
	if err != nil {
		d.waitKeyframe = true
	}
	return err
}

func (d *decoder) decodeVP9(data []byte, pts int64) error {
	h, err := vpx.ParseVP9(data)
	if err != nil {
		return codec.ErrInvalidData
	}
	if h.Profile != 0 {
		return unsupported(codec.VP9, "only profile 0 is supported")
	}
	st := d.vp9
	if data[0]&8 != 0 {
		s := st.slots[data[0]&7]
		if s == nil {
			return codec.ErrInvalidData
		}
		return d.outputSurface(s, s.width, s.height, pts)
	}
	pic, err := st.parse(data, h)
	if err != nil {
		return err
	}
	w, height := int(pic.param.Width), int(pic.param.Height)
	if h.Keyframe && (d.seq == nil || d.seq.width != w || d.seq.height != height) {
		st.slots = [8]*surface{}
		if err := d.setupSequence(decodeProfiles(codec.VP9), w, height, 8, 0, "VP9 profile 0"); err != nil {
			return err
		}
	}
	if d.seq == nil || w > d.seq.width || height > d.seq.height {
		return unsupported(codec.VP9, "inter picture exceeds the key frame surface size")
	}
	s := d.freeSurface()
	if s == nil {
		return codec.ErrInvalidData
	}
	defer d.destroyBuffers()
	if err := d.createBuffer(sys.PictureParameterBufferType, int(unsafe.Sizeof(pic.param)), unsafe.Pointer(&pic.param)); err != nil {
		return err
	}
	if err := d.createBuffer(sys.SliceParameterBufferType, int(unsafe.Sizeof(pic.slice)), unsafe.Pointer(&pic.slice)); err != nil {
		return err
	}
	if err := d.createBuffer(sys.SliceDataBufferType, len(data), unsafe.Pointer(&data[0])); err != nil {
		return err
	}
	if err := d.renderBuffers(s); err != nil {
		return err
	}
	s.width, s.height = w, height
	for _, old := range st.slots {
		if old != nil {
			old.inDPB = false
		}
	}
	for i := range st.slots {
		if pic.refresh>>i&1 != 0 {
			st.slots[i] = s
		}
		st.slots[i].inDPB = true
	}
	if h.Show {
		return d.outputSurface(s, w, height, pts)
	}
	return nil
}
