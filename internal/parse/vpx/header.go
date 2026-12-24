// Package vpx reads the frame headers of VP8 and VP9 packets: what a
// backend that hands whole frames to a platform decoder needs to know
// before it configures one (key frames, picture size, profile and the
// colour description).
package vpx

import (
	"errors"

	"github.com/crychic-dev/mediacodec/internal/bitstream"
	"github.com/crychic-dev/mediacodec/internal/codec"
)

// ErrInvalid is returned for data that is not a VP8 or VP9 frame header.
var ErrInvalid = errors.New("vpx: invalid frame header")

// Header is what a frame header says about the frame. The picture fields
// are set for key frames only.
type Header struct {
	// Profile is the VP8 version number or the VP9 profile.
	Profile uint8
	// Keyframe reports a key frame.
	Keyframe bool
	// Show reports a frame that is displayed. A VP9 show_existing_frame
	// header is shown and not a key frame.
	Show bool

	// Width and Height are the picture size.
	Width, Height int
	// BitDepth is 8 for VP8 and VP9 profiles 0 and 1.
	BitDepth uint8
	// SubsamplingX and SubsamplingY are true for 4:2:0, which VP8 always
	// is.
	SubsamplingX, SubsamplingY bool
	// ColorSpace is the VP9 color_space (0 unknown, 1 BT.601, 2 BT.709,
	// 3 SMPTE-170, 4 SMPTE-240, 5 BT.2020, 6 reserved, 7 sRGB); 0 for VP8.
	ColorSpace uint8
	// FullRange reports full-range samples (VP9 color_range; sRGB is
	// always full range). VP8 has no such field and is video range.
	FullRange bool
}

// ParseVP8 reads the frame tag and, for a key frame, the picture size
// (RFC 6386, section 9.1).
func ParseVP8(frame []byte) (Header, error) {
	if len(frame) < 3 {
		return Header{}, ErrInvalid
	}
	tag := uint32(frame[0]) | uint32(frame[1])<<8 | uint32(frame[2])<<16
	h := Header{
		Keyframe: tag&1 == 0,
		Profile:  uint8(tag >> 1 & 7),
		Show:     tag>>4&1 == 1,
	}
	if !h.Keyframe {
		return h, nil
	}
	if len(frame) < 10 || frame[3] != 0x9d || frame[4] != 0x01 || frame[5] != 0x2a {
		return Header{}, ErrInvalid
	}
	// The upper two bits of each dimension are a scaling hint for the
	// display, not part of the coded size.
	h.Width = int(uint16(frame[6])|uint16(frame[7])<<8) & 0x3fff
	h.Height = int(uint16(frame[8])|uint16(frame[9])<<8) & 0x3fff
	if h.Width == 0 || h.Height == 0 {
		return Header{}, ErrInvalid
	}
	h.BitDepth, h.SubsamplingX, h.SubsamplingY = 8, true, true
	return h, nil
}

// Matrix returns the matrix_coefficients of ITU-T H.273 that a VP9
// color_space names: 2 (unspecified) for unknown and reserved, 0 (GBR) for
// sRGB. VP8 names none.
func (h Header) Matrix() uint8 {
	return [8]uint8{2, 5, 1, 6, 7, 9, 2, 0}[h.ColorSpace&7]
}

// vp9SyncCode is frame_sync_code.
const vp9SyncCode = 0x498342

// csRGB is the VP9 color_space of GBR pictures.
const csRGB = 7

// ParseVP9 reads the uncompressed header of a VP9 frame up to the frame
// size (VP9 bitstream specification, section 6.2). For a superframe it
// reads the first frame, which is the key frame when there is one.
func ParseVP9(frame []byte) (Header, error) {
	r := bitstream.New(frame)
	failed := false
	bits := func(n int) uint64 {
		v, err := r.ReadBits(n)
		failed = failed || err != nil
		return v
	}
	if bits(2) != 2 { // frame_marker
		return Header{}, ErrInvalid
	}
	var h Header
	low := bits(1)
	h.Profile = uint8(bits(1)<<1 | low)
	if h.Profile == 3 && bits(1) != 0 { // reserved_zero
		return Header{}, ErrInvalid
	}
	if bits(1) == 1 { // show_existing_frame
		h.Show = true
		bits(3) // frame_to_show_map_idx
		if failed {
			return Header{}, ErrInvalid
		}
		return h, nil
	}
	h.Keyframe = bits(1) == 0 // frame_type
	h.Show = bits(1) == 1
	bits(1) // error_resilient_mode
	if failed {
		return Header{}, ErrInvalid
	}
	if !h.Keyframe {
		return h, nil
	}
	if bits(24) != vp9SyncCode {
		return Header{}, ErrInvalid
	}
	// color_config
	h.BitDepth = 8
	if h.Profile >= 2 {
		h.BitDepth = 10
		if bits(1) == 1 {
			h.BitDepth = 12
		}
	}
	h.ColorSpace = uint8(bits(3))
	if h.ColorSpace != csRGB {
		h.FullRange = bits(1) == 1
		h.SubsamplingX, h.SubsamplingY = true, true
		if h.Profile == 1 || h.Profile == 3 {
			h.SubsamplingX, h.SubsamplingY = bits(1) == 1, bits(1) == 1
			bits(1) // reserved_zero
		}
	} else {
		h.FullRange = true
		if h.Profile == 1 || h.Profile == 3 {
			bits(1) // reserved_zero
		}
	}
	// frame_size
	h.Width = int(bits(16)) + 1
	h.Height = int(bits(16)) + 1
	if failed {
		return Header{}, ErrInvalid
	}
	return h, nil
}

// Parse reads the header of a VP8 frame, or of a VP9 frame or superframe.
// For a superframe the picture fields and Keyframe come from its first
// frame, which is the key frame when there is one, and Show reports
// whether any of its frames is displayed: whether decoding the packet
// yields a picture.
func Parse(c codec.Codec, packet []byte) (Header, error) {
	if c == codec.VP8 {
		return ParseVP8(packet)
	}
	frames, err := Superframe(packet)
	if err != nil {
		return Header{}, err
	}
	h, err := ParseVP9(frames[0])
	if err != nil {
		return Header{}, err
	}
	for _, f := range frames[1:] {
		g, err := ParseVP9(f)
		if err != nil {
			return Header{}, err
		}
		h.Show = h.Show || g.Show
	}
	return h, nil
}

// Superframe returns the frames of a VP9 superframe (VP9 bitstream
// specification, Annex B), or the packet itself when it carries no
// superframe index.
func Superframe(packet []byte) ([][]byte, error) {
	n := len(packet)
	if n == 0 {
		return nil, ErrInvalid
	}
	marker := packet[n-1]
	if marker&0xe0 != 0xc0 {
		return [][]byte{packet}, nil
	}
	count := int(marker&7) + 1
	size := int(marker>>3&3) + 1
	index := 2 + size*count
	if n < index || packet[n-index] != marker {
		return [][]byte{packet}, nil
	}
	frames := make([][]byte, 0, count)
	data, sizes := packet[:n-index], packet[n-index+1:]
	for i := range count {
		var length int
		for b := range size {
			length |= int(sizes[i*size+b]) << (8 * b)
		}
		if length > len(data) {
			return nil, ErrInvalid
		}
		frames = append(frames, data[:length])
		data = data[length:]
	}
	return frames, nil
}

// vp9Levels is the level table of the VP9 specification (Annex A), as
// libvpx's vp9_level_defs has it: level times ten, the maximum luma sample
// rate, picture size and picture breadth.
var vp9Levels = []struct {
	level   uint8
	maxSr   float64
	maxPs   int
	breadth int
}{
	{10, 829440, 36864, 512},
	{11, 2764800, 73728, 768},
	{20, 4608000, 122880, 960},
	{21, 9216000, 245760, 1344},
	{30, 20736000, 552960, 2048},
	{31, 36864000, 983040, 2752},
	{40, 83558400, 2228224, 4160},
	{41, 160432128, 2228224, 4160},
	{50, 311951360, 8912896, 8384},
	{51, 588251136, 8912896, 8384},
	{52, 1176502272, 8912896, 8384},
	{60, 1176502272, 35651584, 16832},
	{61, 2353004544, 35651584, 16832},
	{62, 4706009088, 35651584, 16832},
}

// VP9Level returns the lowest level that holds pictures of the given size
// at the given frame rate. A frame rate of 0 counts as 30.
func VP9Level(width, height int, fps float64) uint8 {
	if fps <= 0 {
		fps = 30
	}
	ps := width * height
	for _, l := range vp9Levels {
		if ps <= l.maxPs && float64(ps)*fps <= l.maxSr && max(width, height) <= l.breadth {
			return l.level
		}
	}
	return vp9Levels[len(vp9Levels)-1].level
}

// VPCodecConfiguration returns the content of the vpcC box of the VP codec
// ISO media file format binding (version 1: the FullBox version and flags,
// then the VPCodecConfigurationRecord without initialization data) for a
// VP9 stream with the given key frame header. Primaries and transfer are
// unspecified, as VP9 names only the matrix; 4:2:0 is recorded as
// co-sited with luma, which is how ffmpeg records a VP9 stream that says
// nothing about it.
func VPCodecConfiguration(h Header) []byte {
	const unspecified = 2
	var subsampling byte
	switch {
	case h.SubsamplingX && h.SubsamplingY:
		subsampling = 1 // 4:2:0 co-sited
	case h.SubsamplingX:
		subsampling = 2 // 4:2:2
	default:
		subsampling = 3 // 4:4:4
	}
	var full byte
	if h.FullRange {
		full = 1
	}
	return []byte{
		1, 0, 0, 0, // version 1, flags
		h.Profile, VP9Level(h.Width, h.Height, 0),
		h.BitDepth<<4 | subsampling<<1 | full,
		unspecified, unspecified, h.Matrix(),
		0, 0, // codecInitializationDataSize
	}
}

// DecodeFrames feeds complete coded pictures to a hardware parser. A VP9
// packet can contain hidden reference pictures before the displayed one.
func DecodeFrames(c codec.Codec, data []byte, waitKeyframe *bool, submit func([]byte) error) error {
	frames := [][]byte{data}
	parse := ParseVP8
	if c == codec.VP9 {
		var err error
		frames, err = Superframe(data)
		if err != nil {
			return codec.ErrInvalidData
		}
		parse = ParseVP9
	}
	for _, frame := range frames {
		h, err := parse(frame)
		if err != nil {
			return codec.ErrInvalidData
		}
		if *waitKeyframe && !h.Keyframe {
			continue
		}
		if err := submit(frame); err != nil {
			return err
		}
		*waitKeyframe = false
	}
	return nil
}
