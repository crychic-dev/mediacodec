// Package mp3 reads MP3 files: MPEG-1, MPEG-2 and MPEG-2.5 Audio Layer
// III frames, after an optional ID3v2 tag.
//
// A Reader hands out one frame per packet with its presentation time in
// samples. When the first frame is a Xing, Info or VBRI header it gives
// the length, and a LAME tag in it gives the encoder delay and padding:
// the first packet then has PTS -Delay and the last one a Duration cut
// short, so a player drops what is not part of the recording (gapless
// playback). Over an io.ReadSeeker the Reader also seeks.
package mp3

import (
	"fmt"

	"github.com/crychic-dev/mediacodec/mediaformat"
)

// Version is the MPEG audio version of a frame.
type Version uint8

const (
	MPEG1 Version = iota + 1
	MPEG2
	MPEG25
)

func (v Version) String() string {
	switch v {
	case MPEG1:
		return "MPEG-1"
	case MPEG2:
		return "MPEG-2"
	case MPEG25:
		return "MPEG-2.5"
	}
	return fmt.Sprintf("version(%d)", uint8(v))
}

// HeaderSize is the size of a frame header.
const HeaderSize = 4

// Header is the header of a Layer III frame.
type Header struct {
	Version    Version
	SampleRate int
	// Channels is 1 for a mono frame and 2 otherwise.
	Channels int
	// Bitrate is in bits per second.
	Bitrate int
	// Size is the size of the frame in bytes, header included.
	Size int
	// Samples is the number of samples per channel the frame decodes to:
	// 1152 for MPEG-1, 576 for MPEG-2 and MPEG-2.5.
	Samples int
	// CRC reports whether a CRC-16 follows the header.
	CRC bool
	// Mode is the channel mode: 0 stereo, 1 joint stereo, 2 dual
	// channel, 3 mono.
	Mode int
}

var bitrates = [2][16]int{
	{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0},
	{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0},
}

var sampleRates = [3]int{44100, 48000, 32000}

// ParseHeader parses the frame header at the start of b. It fails with
// mediaformat.ErrInvalidData for bytes that are no frame header and with
// mediaformat.ErrUnsupported for Layer I and II frames and the free
// format, whose frames have no size in the header.
func ParseHeader(b []byte) (Header, error) {
	if len(b) < HeaderSize || b[0] != 0xFF || b[1]&0xE0 != 0xE0 {
		return Header{}, fmt.Errorf("mp3: no frame sync: %w", mediaformat.ErrInvalidData)
	}
	var h Header
	switch b[1] >> 3 & 3 {
	case 0:
		h.Version = MPEG25
	case 2:
		h.Version = MPEG2
	case 3:
		h.Version = MPEG1
	default:
		return Header{}, fmt.Errorf("mp3: reserved MPEG version: %w", mediaformat.ErrInvalidData)
	}
	layer := 4 - int(b[1]>>1&3)
	rateIndex, rateCode := int(b[2]>>4), int(b[2]>>2&3)
	switch {
	case layer == 4:
		return Header{}, fmt.Errorf("mp3: reserved layer: %w", mediaformat.ErrInvalidData)
	case rateIndex == 15 || rateCode == 3:
		return Header{}, fmt.Errorf("mp3: reserved bitrate or sample rate: %w", mediaformat.ErrInvalidData)
	case b[3]&3 == 2:
		return Header{}, fmt.Errorf("mp3: reserved emphasis: %w", mediaformat.ErrInvalidData)
	case layer != 3:
		return Header{}, fmt.Errorf("mp3: Layer %d: %w", layer, mediaformat.ErrUnsupported)
	case rateIndex == 0:
		return Header{}, fmt.Errorf("mp3: free format: %w", mediaformat.ErrUnsupported)
	}
	h.CRC = b[1]&1 == 0
	h.SampleRate = sampleRates[rateCode]
	lsf := 0
	switch h.Version {
	case MPEG2:
		h.SampleRate /= 2
		lsf = 1
	case MPEG25:
		h.SampleRate /= 4
		lsf = 1
	}
	h.Bitrate = bitrates[lsf][rateIndex] * 1000
	h.Mode = int(b[3] >> 6)
	h.Channels = 2
	if h.Mode == 3 {
		h.Channels = 1
	}
	h.Samples = 1152 >> lsf
	padding := int(b[2] >> 1 & 1)
	h.Size = h.Samples/8*h.Bitrate/h.SampleRate + padding
	return h, nil
}

// sideInfoSize is the size of the side information after the header (and
// its CRC): where a Xing header starts.
func (h Header) sideInfoSize() int {
	switch {
	case h.Version == MPEG1 && h.Channels == 1:
		return 17
	case h.Version == MPEG1:
		return 32
	case h.Channels == 1:
		return 9
	}
	return 17
}

// compatible reports whether o can follow h in the same stream.
func (h Header) compatible(o Header) bool {
	return h.Version == o.Version && h.SampleRate == o.SampleRate
}
