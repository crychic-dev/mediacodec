package videoframe

import (
	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/internal/bitstream"
	"github.com/crychic-dev/mediacodec/internal/parse/av1"
	"github.com/crychic-dev/mediacodec/internal/parse/h264"
	"github.com/crychic-dev/mediacodec/internal/parse/hevc"
	"github.com/crychic-dev/mediacodec/mediaformat/annexb"
)

// codedSize returns the size of the pictures a keyframe codes as its
// bitstream declares it, which is what a decoder allocates: the coded
// size of H.264 and HEVC, the maximum frame size of AV1 and the frame size
// of VP8 and VP9. ok is false when the packet does not say.
func codedSize(c mediacodec.Codec, data []byte) (w, h int, ok bool) {
	switch c {
	case mediacodec.H264:
		for _, nal := range annexb.Split(data) {
			if annexb.NALUnitType(c, nal) == annexb.H264NALSPS {
				if s, err := h264.ParseSPS(nal); err == nil {
					return s.CodedWidth(), s.CodedHeight(), true
				}
			}
		}
	case mediacodec.HEVC:
		for _, nal := range annexb.Split(data) {
			if annexb.NALUnitType(c, nal) == annexb.HEVCNALSPS {
				if s, err := hevc.ParseSPS(nal); err == nil {
					return s.Width, s.Height, true
				}
			}
		}
	case mediacodec.AV1:
		obus, _ := av1.Split(data)
		for _, o := range obus {
			if o.Type == av1.OBUSequenceHeader {
				if s, err := av1.ParseSequenceHeader(o.Payload); err == nil {
					return s.MaxFrameWidth, s.MaxFrameHeight, true
				}
			}
		}
	case mediacodec.VP8:
		// RFC 6386 9.1: a three-byte frame tag whose lowest bit is 0 on
		// a key frame, the start code 9d 01 2a, then the 14-bit width
		// and height.
		if len(data) >= 10 && data[0]&1 == 0 && data[3] == 0x9d && data[4] == 0x01 && data[5] == 0x2a {
			return int(data[6]) | int(data[7]&0x3f)<<8, int(data[8]) | int(data[9]&0x3f)<<8, true
		}
	case mediacodec.VP9:
		return vp9Size(data)
	}
	return 0, 0, false
}

// vp9Size reads the frame size of a VP9 key frame from its uncompressed
// header (VP9 bitstream specification 6.2). A superframe starts with its
// first frame, which carries the key frame.
func vp9Size(data []byte) (w, h int, ok bool) {
	r := bitstream.New(data)
	bits := func(n int) uint64 {
		v, err := r.ReadBits(n)
		if err != nil {
			ok = false
		}
		return v
	}
	ok = true
	if bits(2) != 2 { // frame_marker
		return 0, 0, false
	}
	profile := bits(1) | bits(1)<<1
	if profile == 3 {
		bits(1)
	}
	if bits(1) == 1 { // show_existing_frame
		return 0, 0, false
	}
	if bits(1) != 0 { // frame_type: not a key frame
		return 0, 0, false
	}
	bits(2) // show_frame, error_resilient_mode
	if bits(24) != 0x498342 {
		return 0, 0, false
	}
	if profile >= 2 {
		bits(1) // ten_or_twelve_bit
	}
	const csRGB = 7
	if bits(3) != csRGB {
		bits(1) // color_range
		if profile == 1 || profile == 3 {
			bits(3) // subsampling_x, subsampling_y, reserved_zero
		}
	} else if profile == 1 || profile == 3 {
		bits(1)
	}
	w, h = int(bits(16))+1, int(bits(16))+1
	return w, h, ok
}
