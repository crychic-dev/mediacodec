package audioutil

import (
	"encoding/binary"
	"fmt"
	"math/bits"

	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
)

// SampleCounter counts the samples per channel each packet of an MP3,
// FLAC or Vorbis stream decodes to, for the backends that hand a codec
// API packets and get samples back without being told which packet they
// belong to.
type SampleCounter struct {
	codec codec.Codec
	// The block sizes of a Vorbis stream, which mode uses the long one,
	// and the block size of the packet before (0 at the start).
	blocks [2]int
	long   []bool
	prev   int
}

// NewSampleCounter returns a counter for the stream f describes. A Vorbis
// stream needs its headers in f.Config.
func NewSampleCounter(f codec.AudioFormat) (*SampleCounter, error) {
	c := &SampleCounter{codec: f.Codec}
	if f.Codec != codec.Vorbis {
		return c, nil
	}
	headers, err := SplitXiph(f.Config)
	if err != nil {
		return nil, err
	}
	if len(headers) != 3 || len(headers[0]) < 30 || len(headers[2]) < 7 {
		return nil, fmt.Errorf("audiocodec: Format.Config does not hold the three Vorbis headers: %w", codec.ErrInvalidData)
	}
	b := headers[0][28]
	c.blocks = [2]int{1 << (b & 15), 1 << (b >> 4)}
	if c.long, err = vorbisModes(headers[2][7:]); err != nil {
		return nil, err
	}
	return c, nil
}

// Reset starts over, as a decoder does after a flush: the first Vorbis
// packet after it decodes to no samples.
func (c *SampleCounter) Reset() { c.prev = 0 }

// Next returns the number of samples the next packet decodes to.
func (c *SampleCounter) Next(packet []byte) (int, error) {
	switch c.codec {
	case codec.MP3:
		return MP3FrameSamples(packet)
	case codec.FLAC:
		return FLACBlockSize(packet)
	case codec.Vorbis:
		if len(packet) == 0 || packet[0]&1 != 0 {
			return 0, fmt.Errorf("audiocodec: not a Vorbis audio packet: %w", codec.ErrInvalidData)
		}
		n := bits.Len(uint(len(c.long) - 1))
		mode := int(packet[0]>>1) & (1<<n - 1)
		if mode >= len(c.long) {
			return 0, fmt.Errorf("audiocodec: Vorbis mode %d of %d: %w", mode, len(c.long), codec.ErrInvalidData)
		}
		cur := c.blocks[0]
		if c.long[mode] {
			cur = c.blocks[1]
		}
		prev := c.prev
		c.prev = cur
		if prev == 0 {
			return 0, nil
		}
		return prev/4 + cur/4, nil
	}
	return 0, fmt.Errorf("audiocodec: no sample count for %s", c.codec)
}

// MP3FrameSamples returns the samples of the Layer III frame at the start
// of b: 1152 for MPEG-1, 576 for MPEG-2 and MPEG-2.5.
func MP3FrameSamples(b []byte) (int, error) {
	if len(b) < 4 || b[0] != 0xFF || b[1]&0xE0 != 0xE0 || b[1]>>1&3 != 1 || b[1]>>3&3 == 1 {
		return 0, fmt.Errorf("audiocodec: no MP3 frame header: %w", codec.ErrInvalidData)
	}
	if b[1]>>3&3 == 3 {
		return 1152, nil
	}
	return 576, nil
}

// FLACBlockSize returns the block size of the FLAC frame at the start of
// b from its header.
func FLACBlockSize(b []byte) (int, error) {
	bad := fmt.Errorf("audiocodec: no FLAC frame header: %w", codec.ErrInvalidData)
	if len(b) < 5 || b[0] != 0xFF || b[1]&0xFE != 0xF8 {
		return 0, bad
	}
	code := int(b[2] >> 4)
	// The UTF-8 coded frame or sample number comes before the sizes the
	// codes 6 and 7 leave to the end of the header.
	p := 5
	for lead := b[4]; lead&0xC0 == 0xC0; lead <<= 1 {
		p++
	}
	switch {
	case code == 0:
		return 0, bad
	case code == 1:
		return 192, nil
	case code <= 5:
		return 576 << (code - 2), nil
	case code == 6 && len(b) > p:
		return int(b[p]) + 1, nil
	case code == 7 && len(b) > p+1:
		return int(binary.BigEndian.Uint16(b[p:])) + 1, nil
	case code >= 8:
		return 256 << (code - 8), nil
	}
	return 0, bad
}

// vorbisModes reads which modes of a Vorbis setup header (after its type
// and "vorbis") use the long block. Everything before the modes has a
// variable size, so they are found from the end, as ffmpeg's parser does:
// the framing bit, then mode records of 41 bits whose window and
// transform types are 0, preceded by a matching 6-bit count.
func vorbisModes(setup []byte) ([]bool, error) {
	pos := len(setup) * 8
	bit := func() int {
		if pos <= 0 {
			return 0
		}
		pos--
		return int(setup[pos/8] >> (pos % 8) & 1)
	}
	read := func(n int) int {
		v := 0
		for range n {
			v = v<<1 | bit()
		}
		return v
	}
	found := false
	for pos > 97 && !found {
		found = bit() == 1
	}
	if !found {
		return nil, fmt.Errorf("audiocodec: no framing bit in the Vorbis setup header: %w", codec.ErrInvalidData)
	}
	framing := pos
	count := 0
	for n := 0; pos >= 97 && n < 64; {
		if read(8) > 63 || read(16) != 0 || read(16) != 0 {
			break
		}
		read(1)
		n++
		at := pos
		if read(6)+1 == n {
			count = n
		}
		pos = at
	}
	if count == 0 {
		return nil, fmt.Errorf("audiocodec: no modes in the Vorbis setup header: %w", codec.ErrInvalidData)
	}
	long := make([]bool, count)
	pos = framing
	for i := count - 1; i >= 0; i-- {
		read(40)
		long[i] = read(1) == 1
	}
	return long, nil
}
