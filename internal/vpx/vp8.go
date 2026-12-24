package vpx

// vp8Bool keeps just the high byte of the arithmetic decoder and reads
// one bit per normalization shift. This leaves the exact macroblock bit
// offset available for hardware decoders (RFC 6386 section 7).
type vp8Bool struct {
	data             []byte
	span, value, pos int
	failed           bool
}

func (r *vp8Bool) read(prob uint8) bool {
	split := 1 + ((r.span - 1) * int(prob) >> 8)
	bit := r.value >= split
	if bit {
		r.value -= split
		r.span -= split
	} else {
		r.span = split
	}
	for r.span < 128 {
		r.span *= 2
		r.value *= 2
		i := 1 + r.pos/8
		if i < len(r.data) {
			r.value += int(r.data[i] >> (7 - r.pos%8) & 1)
		} else {
			r.failed = true
		}
		r.pos++
	}
	return bit
}

func (r *vp8Bool) flag() bool { return r.read(128) }

func (r *vp8Bool) bits(n int) int {
	v := 0
	for range n {
		v *= 2
		if r.flag() {
			v++
		}
	}
	return v
}

func (r *vp8Bool) signed(n int) int {
	v := r.bits(n)
	if r.flag() {
		return -v
	}
	return v
}

type VP8Probs struct {
	Coef CoefficientProbs
	Y    [4]uint8
	UV   [3]uint8
	MV   [2][19]uint8
}

// VP8State is carried between first partitions, including when a hidden
// picture updates the probabilities or the segmentation map.
type VP8State struct {
	Probs               VP8Probs
	Tree                [3]uint8
	RefDelta, ModeDelta [4]int8
	absolute            bool
	quant, filter       [4]int
}

type VP8Frame struct {
	Header
	Segmented, UpdateMap, UpdateData       bool
	Simple, Adjust, UpdateDelta            bool
	Level, Sharpness                       int
	Levels                                 [4]uint8
	Quant                                  [4][6]uint16
	RefreshLast, RefreshGolden, RefreshAlt bool
	CopyGolden, CopyAlt                    int
	BiasGolden, BiasAlt, Skip              bool
	SkipProb, Intra, Last, Golden          uint8
	Probs                                  VP8Probs
	Range, Value, Count                    uint8
	Offset, MacroblockBits                 uint32
	Partitions                             uint8
	Sizes                                  [9]uint32
}

func (s *VP8State) segmentation(r *vp8Bool, f *VP8Frame) {
	f.Segmented = r.flag()
	if !f.Segmented {
		return
	}
	f.UpdateMap = r.flag()
	f.UpdateData = r.flag()
	if f.UpdateData {
		s.absolute = r.flag()
		for i := range s.quant {
			s.quant[i] = 0
			if r.flag() {
				s.quant[i] = r.signed(7)
			}
		}
		for i := range s.filter {
			s.filter[i] = 0
			if r.flag() {
				s.filter[i] = r.signed(6)
			}
		}
	}
	if f.UpdateMap {
		for i := range s.Tree {
			s.Tree[i] = 255
			if r.flag() {
				s.Tree[i] = uint8(r.bits(8))
			}
		}
	}
}

func (s *VP8State) filterAndQuant(r *vp8Bool, f *VP8Frame) {
	f.Simple = r.flag()
	f.Level = r.bits(6)
	f.Sharpness = r.bits(3)
	f.Adjust = r.flag()
	f.UpdateDelta = f.Adjust && r.flag()
	if f.UpdateDelta {
		for _, list := range [][]int8{s.RefDelta[:], s.ModeDelta[:]} {
			for i := range list {
				if r.flag() {
					list[i] = int8(r.signed(6))
				}
			}
		}
	}
	f.Partitions = 1 + (1 << r.bits(2))
	q := r.bits(7)
	var delta [6]int
	for i := 1; i < 6; i++ {
		if r.flag() {
			delta[i] = r.signed(4)
		}
	}
	for i := range f.Quant {
		base, level := q, f.Level
		if f.Segmented {
			if s.absolute {
				base, level = 0, 0
			}
			base += s.quant[i]
			level += s.filter[i]
		}
		f.Levels[i] = uint8(min(63, max(0, level)))
		for j, d := range delta {
			f.Quant[i][j] = uint16(min(127, max(0, base+d)))
		}
	}
}

func (f *VP8Frame) probabilities(r *vp8Bool) {
	for i, block := range coefUpdateProbs {
		for j, band := range block {
			for k, ctx := range band {
				for l, prob := range ctx {
					if r.read(prob) {
						f.Probs.Coef[i][j][k][l] = uint8(r.bits(8))
					}
				}
			}
		}
	}
	f.Skip = r.flag()
	if f.Skip {
		f.SkipProb = uint8(r.bits(8))
	}
	if f.Keyframe {
		return
	}
	f.Intra, f.Last, f.Golden = uint8(r.bits(8)), uint8(r.bits(8)), uint8(r.bits(8))
	for _, list := range [][]uint8{f.Probs.Y[:], f.Probs.UV[:]} {
		if r.flag() {
			for i := range list {
				list[i] = uint8(r.bits(8))
			}
		}
	}
	for i, list := range mvUpdateProbs {
		for j, prob := range list {
			if r.read(prob) {
				f.Probs.MV[i][j] = uint8(max(1, r.bits(7)*2))
			}
		}
	}
}

func (f *VP8Frame) partitions(data []byte, first int) error {
	n := int(f.Partitions) - 1
	rest := data[int(f.Offset)+first:]
	left := len(rest) - 3*(n-1)
	if left < 0 {
		return ErrInvalid
	}
	for i := 1; i < n; i++ {
		size := int(rest[0]) | int(rest[1])<<8 | int(rest[2])<<16
		rest = rest[3:]
		if size > left {
			return ErrInvalid
		}
		left -= size
		f.Sizes[i] = uint32(size)
	}
	f.Sizes[n] = uint32(left)
	f.Sizes[0] = uint32(first) - (f.MacroblockBits+7)/8
	return nil
}

// Parse reads the first partition through the beginning of macroblock data.
func (s *VP8State) Parse(data []byte) (VP8Frame, error) {
	h, err := ParseVP8(data)
	if err != nil || h.Profile > 3 {
		return VP8Frame{}, ErrInvalid
	}
	f := VP8Frame{Header: h, Offset: 3}
	if h.Keyframe {
		f.Offset = 10
	}
	first := int(data[0])>>5 | int(data[1])<<3 | int(data[2])<<11
	if first == 0 || first > len(data)-int(f.Offset) {
		return f, ErrInvalid
	}
	part := data[f.Offset:][:first]
	r := vp8Bool{data: part, span: 255, value: int(part[0])}
	next := *s
	if h.Keyframe {
		next = VP8State{Probs: VP8Probs{Coef: defaultCoefProbs, MV: defaultMVContext, Y: [4]uint8{112, 86, 140, 37}, UV: [3]uint8{162, 101, 204}}}
		r.bits(2) // color space and clamping
	}
	next.segmentation(&r, &f)
	next.filterAndQuant(&r, &f)
	f.RefreshGolden = h.Keyframe || r.flag()
	f.RefreshAlt = h.Keyframe || r.flag()
	if !f.RefreshGolden {
		f.CopyGolden = r.bits(2)
	}
	if !f.RefreshAlt {
		f.CopyAlt = r.bits(2)
	}
	if !h.Keyframe {
		f.BiasGolden = r.flag()
		f.BiasAlt = r.flag()
	}
	refreshEntropy := r.flag()
	f.RefreshLast = h.Keyframe || r.flag()
	f.Probs = next.Probs
	f.probabilities(&r)
	if r.failed || f.CopyAlt == 3 || f.CopyGolden == 3 {
		return f, ErrInvalid
	}
	f.Range, f.Value, f.Count = uint8(r.span), uint8(r.value), uint8(-r.pos&7)
	f.MacroblockBits = uint32(r.pos)
	if err := f.partitions(data, first); err != nil {
		return f, err
	}
	if refreshEntropy {
		next.Probs = f.Probs
	}
	*s = next
	return f, nil
}
