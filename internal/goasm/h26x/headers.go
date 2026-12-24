//go:build (linux || darwin || windows) && (amd64 || arm64)

package h26x

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/h264"
	"github.com/crychic-dev/mediacodec/internal/hevc"
	"github.com/crychic-dev/mediacodec/mediaformat/annexb"
)

// Keep the original parameter sets for seeks to keyframes without in-band headers.
type parameters struct {
	raw   [3]map[uint32][]byte
	avc   *h264.ParameterSets
	hevc  *hevc.ParameterSets
	dirty bool
}

func (d *decoder) refuse(reason string) error {
	return d.engine.unsupported(d.engine.Codec, codec.Decode, reason)
}

func (d *decoder) parseHeaders(p *parameters) error {
	if d.engine.Codec == codec.H264 {
		p.avc = h264.NewParameterSets()
		for _, nal := range p.raw[annexb.ParamSPS] {
			s, err := p.avc.AddSPS(nal)
			if err != nil {
				return err
			}
			if (s.ProfileIDC != 66 && s.ProfileIDC != 77 && s.ProfileIDC != 100) || !s.FrameMbsOnly || s.ChromaFormatIDC != 1 || s.BitDepthLuma != 8 || s.BitDepthChroma != 8 {
				return d.refuse("only progressive 8-bit 4:2:0 Baseline, Main or High is supported")
			}
			// OpenH264's MAX_MBS_PER_FRAME (level 5.2) bounds the area separately.
			const maxMacroblocks = 36864
			if s.CodedWidth() > maxSize || s.CodedHeight() > maxSize || s.CodedWidth()*s.CodedHeight() > maxMacroblocks*16*16 || s.MaxNumRefFrames > 16 {
				return d.refuse("coded size exceeds decoder limits")
			}
		}
		for _, nal := range p.raw[annexb.ParamPPS] {
			if err := p.avc.AddPPS(nal); err != nil {
				return err
			}
		}
	} else {
		p.hevc = hevc.NewParameterSets()
		for _, nal := range p.raw[annexb.ParamSPS] {
			s, err := p.hevc.AddSPS(nal)
			if err != nil {
				return err
			}
			if s.PTL.ProfileSpace != 0 || s.PTL.ProfileIDC != hevc.ProfileMain || s.ChromaFormatIDC != 1 || s.BitDepthLuma != 8 || s.BitDepthChroma != 8 {
				return d.refuse("only HEVC Main 8-bit 4:2:0 is supported")
			}
			if s.Width > maxSize || s.Height > maxSize || s.MaxDecPicBuffering() > 16 {
				return d.refuse("coded size or decoded picture buffer exceeds decoder limits")
			}
		}
		for _, nal := range p.raw[annexb.ParamPPS] {
			if _, err := p.hevc.AddPPS(nal); err != nil {
				return err
			}
		}
	}
	return nil
}

// Validate the whole access unit before committing headers or entering assembly.
func (d *decoder) prepare(data []byte) ([]byte, error) {
	if len(data) == 0 || len(data) > annexb.DefaultMaxAccessUnitSize || bytes.Count(data, []byte{0, 0, 1}) > 4096 {
		return nil, errors.New("invalid access unit size or NAL count")
	}
	nals := annexb.Split(data)
	if len(nals) == 0 {
		return nil, errors.New("missing Annex B start code")
	}
	c := d.engine.Codec
	p := d.headers
	var changed, key bool
	var slicesIn [][]byte
	for _, nal := range nals {
		t := annexb.NALUnitType(c, nal)
		if t < 0 || nal[0]&128 != 0 || c == codec.HEVC && nal[1]&7 == 0 {
			return nil, errors.New("invalid NAL header")
		}
		if c == codec.HEVC && (nal[0]&1 != 0 || nal[1]>>3 != 0) {
			return nil, d.refuse("multiple layers are not supported")
		}
		switch {
		case annexb.IsParameterSet(c, t):
			kind, id, ok := annexb.ParameterSetID(c, t, nal)
			if !ok || len(nal) > 65535 || len(slicesIn) > 0 {
				return nil, errors.New("invalid parameter set")
			}
			if !changed {
				for i, m := range p.raw {
					p.raw[i] = maps.Clone(m)
				}
				changed = true
			}
			if p.raw[kind] == nil {
				p.raw[kind] = make(map[uint32][]byte)
			}
			p.raw[kind][id] = bytes.Clone(nal)
		case annexb.IsVCL(c, t):
			if len(slicesIn) == 0 {
				key = annexb.IsKeyframe(c, t)
			}
			slicesIn = append(slicesIn, nal)
		case annexb.IsSEI(c, t), c == codec.H264 && t >= 9 && t <= 12, c == codec.HEVC && t >= 35 && t <= 38:
		default:
			return nil, d.refuse(fmt.Sprintf("unsupported NAL type %d", t))
		}
	}
	if changed {
		if err := d.parseHeaders(&p); err != nil {
			return nil, err
		}
		p.dirty = true
	}
	if len(slicesIn) == 0 || !d.started && !key {
		d.headers = p
		return nil, nil
	}

	for i, nal := range slicesIn {
		t := annexb.NALUnitType(c, nal)
		if c == codec.H264 {
			if t != h264.NALSlice && t != h264.NALSliceIDR {
				return nil, d.refuse("partitioned slices are not supported")
			}
			if p.avc == nil {
				return nil, h264.ErrMissingPPS
			}
			h, _, pps, err := h264.ParseSliceHeader(nal, p.avc)
			if err != nil {
				return nil, err
			}
			// OpenH264 2.7.0 produces different pixels from FFmpeg on B pictures.
			if h.SliceType != h264.SliceI && h.SliceType != h264.SliceP || pps.NumSliceGroups != 1 {
				return nil, d.refuse("only I/P slices without slice groups are supported")
			}
			if (h.FirstMbInSlice == 0) != (i == 0) {
				return nil, errors.New("invalid first slice")
			}
		} else {
			// libde265 1.1.3 scalar output differs from FFmpeg with multiple slices.
			if i != 0 {
				return nil, d.refuse("multiple HEVC slices are not supported")
			}
			if !hevc.IsSlice(t) {
				return nil, d.refuse("reserved VCL type")
			}
			if p.hevc == nil {
				return nil, hevc.ErrMissingPPS
			}
			h, _, _, err := hevc.ParseSliceHeader(nal, p.hevc, nil)
			if err != nil {
				return nil, err
			}
			if !h.FirstSliceSegmentInPic {
				return nil, errors.New("invalid first segment")
			}
		}
	}
	// Drain before replacing parameter sets at an IDR: both libraries can
	// still hold a picture that needs the previous dimensions.
	d.restart = d.started && p.dirty && key && (c == codec.H264 || hevc.IsIDR(hevc.Type(slicesIn[0])))
	var out []byte
	if !d.started || p.dirty {
		for _, m := range p.raw {
			for _, id := range slices.Sorted(maps.Keys(m)) {
				out = annexb.AppendUnit(out, m[id])
			}
		}
		p.dirty = false
	}
	for _, nal := range slicesIn {
		out = annexb.AppendUnit(out, nal)
	}
	if len(out) > annexb.DefaultMaxAccessUnitSize {
		return nil, errors.New("access unit with parameter sets exceeds size limit")
	}
	d.headers = p
	return out, nil
}
