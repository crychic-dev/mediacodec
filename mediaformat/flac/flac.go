// Package flac reads FLAC files (.flac) and parses what the other
// containers carry of FLAC: the STREAMINFO block and frame headers.
//
// A Reader hands out one frame per packet. FLAC frames carry no length,
// so a frame ends where the next valid frame header starts and the
// frame's CRC-16 checks. Over an io.ReadSeeker the Reader seeks to any
// frame by bisection on the sample numbers in the frame headers.
package flac

import (
	"encoding/binary"
	"fmt"

	"github.com/crychic-dev/mediacodec/mediaformat"
)

// StreamInfoSize is the size of the body of a STREAMINFO block.
const StreamInfoSize = 34

// StreamInfo is the STREAMINFO metadata block.
type StreamInfo struct {
	MinBlockSize, MaxBlockSize int
	// MinFrameSize and MaxFrameSize are in bytes, 0 when not known.
	MinFrameSize, MaxFrameSize int
	SampleRate                 int
	Channels                   int
	BitsPerSample              int
	// TotalSamples is the number of samples per channel, 0 when not
	// known.
	TotalSamples int64
	MD5          [16]byte
}

// ParseStreamInfo parses the body of a STREAMINFO block.
func ParseStreamInfo(b []byte) (StreamInfo, error) {
	if len(b) < StreamInfoSize {
		return StreamInfo{}, fmt.Errorf("flac: STREAMINFO of %d bytes: %w", len(b), mediaformat.ErrInvalidData)
	}
	v := binary.BigEndian.Uint64(b[10:])
	si := StreamInfo{
		MinBlockSize:  int(binary.BigEndian.Uint16(b)),
		MaxBlockSize:  int(binary.BigEndian.Uint16(b[2:])),
		MinFrameSize:  int(b[4])<<16 | int(b[5])<<8 | int(b[6]),
		MaxFrameSize:  int(b[7])<<16 | int(b[8])<<8 | int(b[9]),
		SampleRate:    int(v >> 44),
		Channels:      int(v>>41&7) + 1,
		BitsPerSample: int(v>>36&31) + 1,
		TotalSamples:  int64(v & (1<<36 - 1)),
	}
	copy(si.MD5[:], b[18:34])
	if si.SampleRate == 0 || si.MinBlockSize < 16 || si.MaxBlockSize < si.MinBlockSize || si.BitsPerSample < 4 {
		return StreamInfo{}, fmt.Errorf("flac: STREAMINFO says %d Hz, %d-bit, blocks of %d to %d samples: %w",
			si.SampleRate, si.BitsPerSample, si.MinBlockSize, si.MaxBlockSize, mediaformat.ErrInvalidData)
	}
	return si, nil
}

// Format is the mediaformat.AudioFormat of a stream with this
// STREAMINFO body.
func (si StreamInfo) Format(body []byte) mediaformat.AudioFormat {
	f := mediaformat.AudioFormat{
		Codec:      mediaformat.FLAC,
		SampleRate: si.SampleRate,
		Channels:   si.Channels,
		Config:     Config(body),
	}
	if si.MinBlockSize == si.MaxBlockSize {
		f.FrameSamples = si.MaxBlockSize
	}
	return f
}

// Config returns the codec configuration of mediaformat.AudioFormat for
// a STREAMINFO body: "fLaC" and the block with its header, flagged as the
// last one.
func Config(streamInfo []byte) []byte {
	b := make([]byte, 0, 8+StreamInfoSize)
	b = append(b, "fLaC"...)
	b = append(b, 0x80, 0, 0, StreamInfoSize)
	return append(b, streamInfo[:StreamInfoSize]...)
}

// ParseConfig returns the STREAMINFO of a codec configuration: "fLaC" and
// metadata blocks, the first of them STREAMINFO (Matroska's
// CodecPrivate); the metadata blocks alone (the body of an MP4 dfLa box);
// or a bare STREAMINFO body. It also returns the body.
func ParseConfig(b []byte) (StreamInfo, []byte, error) {
	if len(b) >= 4 && string(b[:4]) == "fLaC" {
		b = b[4:]
	}
	if len(b) >= 4+StreamInfoSize && b[0]&0x7F == 0 && int(b[1])<<16|int(b[2])<<8|int(b[3]) >= StreamInfoSize {
		b = b[4:]
	}
	if len(b) < StreamInfoSize {
		return StreamInfo{}, nil, fmt.Errorf("flac: no STREAMINFO in a configuration of %d bytes: %w", len(b), mediaformat.ErrInvalidData)
	}
	si, err := ParseStreamInfo(b)
	return si, b[:StreamInfoSize], err
}

// FrameHeader is the header of a FLAC frame.
type FrameHeader struct {
	// Variable reports a variable block size stream, whose frames count
	// samples in Number instead of frames.
	Variable bool
	// Number is the frame number, or the number of the first sample for
	// Variable streams.
	Number int64
	// BlockSize is the number of samples per channel in the frame.
	BlockSize int
	// SampleRate and BitsPerSample are 0 when the STREAMINFO gives them.
	SampleRate    int
	BitsPerSample int
	Channels      int
	// Size is the size of the header, CRC-8 included.
	Size int
}

// MaxFrameHeaderSize is the size of the longest frame header.
const MaxFrameHeaderSize = 16

var frameRates = [12]int{0, 88200, 176400, 192000, 8000, 16000, 22050, 24000, 32000, 44100, 48000, 96000}

var frameBits = [8]int{0, 8, 12, -1, 16, 20, 24, 32}

// ParseFrameHeader parses the frame header at the start of b and checks
// its CRC-8.
func ParseFrameHeader(b []byte) (FrameHeader, error) {
	bad := func(what string) (FrameHeader, error) {
		return FrameHeader{}, fmt.Errorf("flac: frame header: %s: %w", what, mediaformat.ErrInvalidData)
	}
	if len(b) < 6 || b[0] != 0xFF || b[1]&0xFE != 0xF8 {
		return bad("no sync code")
	}
	h := FrameHeader{Variable: b[1]&1 != 0}
	blockCode, rateCode := int(b[2]>>4), int(b[2]&15)
	chanCode, bitsCode := int(b[3]>>4), int(b[3]>>1&7)
	if blockCode == 0 || rateCode == 15 || chanCode > 10 || frameBits[bitsCode] < 0 || b[3]&1 != 0 {
		return bad("reserved value")
	}
	h.BitsPerSample = frameBits[bitsCode]
	h.Channels = chanCode + 1
	if chanCode >= 8 {
		h.Channels = 2
	}
	// The frame or sample number in UTF-8's coding, extended to seven
	// bytes.
	p := 4
	lead := b[p]
	n := 0
	for n < 7 && lead&(0x80>>n) != 0 {
		n++
	}
	switch {
	case n == 1 || n == 7 && b[p] != 0xFE || n > 7:
		return bad("number coding")
	case n == 0:
		h.Number = int64(lead)
		p++
	default:
		if len(b) < p+n {
			return bad("truncated")
		}
		h.Number = int64(lead & (0xFF >> (n + 1)))
		for i := 1; i < n; i++ {
			c := b[p+i]
			if c&0xC0 != 0x80 {
				return bad("number coding")
			}
			h.Number = h.Number<<6 | int64(c&0x3F)
		}
		p += n
	}
	if !h.Variable && n > 6 {
		return bad("frame number out of range")
	}
	need := p + 1
	switch {
	case blockCode == 6:
		need++
	case blockCode == 7:
		need += 2
	}
	switch {
	case rateCode == 12:
		need++
	case rateCode == 13 || rateCode == 14:
		need += 2
	}
	if len(b) < need {
		return bad("truncated")
	}
	switch {
	case blockCode == 1:
		h.BlockSize = 192
	case blockCode <= 5:
		h.BlockSize = 576 << (blockCode - 2)
	case blockCode == 6:
		h.BlockSize = int(b[p]) + 1
		p++
	case blockCode == 7:
		h.BlockSize = int(binary.BigEndian.Uint16(b[p:])) + 1
		p += 2
	default:
		h.BlockSize = 256 << (blockCode - 8)
	}
	switch {
	case rateCode < 12:
		h.SampleRate = frameRates[rateCode]
	case rateCode == 12:
		h.SampleRate = int(b[p]) * 1000
		p++
	case rateCode == 13:
		h.SampleRate = int(binary.BigEndian.Uint16(b[p:]))
		p += 2
	default:
		h.SampleRate = int(binary.BigEndian.Uint16(b[p:])) * 10
		p += 2
	}
	if crc8(b[:p]) != b[p] {
		return bad("CRC-8 mismatch")
	}
	h.Size = p + 1
	return h, nil
}

// SampleNumber is the number of the first sample of the frame in a
// stream whose STREAMINFO is si.
func (h FrameHeader) SampleNumber(si StreamInfo) int64 {
	if h.Variable {
		return h.Number
	}
	return h.Number * int64(si.MaxBlockSize)
}

// fits reports whether h can be a frame of the stream si describes.
func (h FrameHeader) fits(si StreamInfo) bool {
	return h.BlockSize <= si.MaxBlockSize &&
		(h.SampleRate == 0 || h.SampleRate == si.SampleRate) &&
		(h.BitsPerSample == 0 || h.BitsPerSample == si.BitsPerSample) &&
		h.Channels == si.Channels
}

var crc8Table, crc16Table = func() (t8 [256]uint8, t16 [256]uint16) {
	for i := range 256 {
		c8, c16 := uint8(i), uint16(i)<<8
		for range 8 {
			if c8&0x80 != 0 {
				c8 = c8<<1 ^ 0x07
			} else {
				c8 <<= 1
			}
			if c16&0x8000 != 0 {
				c16 = c16<<1 ^ 0x8005
			} else {
				c16 <<= 1
			}
		}
		t8[i], t16[i] = c8, c16
	}
	return
}()

func crc8(b []byte) uint8 {
	var c uint8
	for _, x := range b {
		c = crc8Table[c^x]
	}
	return c
}

func crc16(c uint16, b []byte) uint16 {
	for _, x := range b {
		c = c<<8 ^ crc16Table[byte(c>>8)^x]
	}
	return c
}
