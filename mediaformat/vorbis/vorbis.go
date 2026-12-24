// Package vorbis parses what a container needs of Vorbis I: the three
// header packets, their Xiph lacing in a codec configuration (Matroska's
// CodecPrivate, WebCodecs' description), and the number of samples each
// audio packet decodes to.
package vorbis

import (
	"encoding/binary"
	"fmt"
	"math/bits"

	"github.com/crychic-dev/mediacodec/mediaformat"
)

// Header holds what the identification and setup headers say about the
// stream.
type Header struct {
	Channels   int
	SampleRate int
	// BlockSizes are the short and the long block size in samples.
	BlockSizes [2]int
	// long says for each mode whether it uses the long block.
	long []bool
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("vorbis: "+format+": %w", append(args, mediaformat.ErrInvalidData)...)
}

// IsHeader reports whether packet is a header packet of the given type:
// 1 identification, 3 comment, 5 setup.
func IsHeader(packet []byte, typ byte) bool {
	return len(packet) >= 7 && packet[0] == typ && string(packet[1:7]) == "vorbis"
}

// ParseHeaders parses the identification and the setup header.
func ParseHeaders(ident, setup []byte) (Header, error) {
	if !IsHeader(ident, 1) || len(ident) < 30 {
		return Header{}, invalid("no identification header")
	}
	if binary.LittleEndian.Uint32(ident[7:]) != 0 {
		return Header{}, fmt.Errorf("vorbis: version %d: %w", binary.LittleEndian.Uint32(ident[7:]), mediaformat.ErrUnsupported)
	}
	h := Header{
		Channels:   int(ident[11]),
		SampleRate: int(binary.LittleEndian.Uint32(ident[12:])),
		BlockSizes: [2]int{1 << (ident[28] & 15), 1 << (ident[28] >> 4)},
	}
	if h.Channels == 0 || h.SampleRate <= 0 || h.SampleRate > 1<<30 || h.BlockSizes[0] < 64 || h.BlockSizes[0] > h.BlockSizes[1] || h.BlockSizes[1] > 8192 || ident[29]&1 == 0 {
		return Header{}, invalid("identification header says %d channels at %d Hz, blocks of %v", h.Channels, h.SampleRate, h.BlockSizes)
	}
	if !IsHeader(setup, 5) {
		return Header{}, invalid("no setup header")
	}
	long, err := modes(setup[7:])
	if err != nil {
		return Header{}, err
	}
	h.long = long
	return h, nil
}

// modes reads the block flags of the modes at the end of a setup header.
// Everything before them is codebooks, floors, residues and mappings of
// variable size, so the modes are found from the end: the framing bit,
// then mode records of 41 bits whose window and transform types are 0,
// preceded by the 6-bit mode count. A count that matches is taken; like
// ffmpeg's and liboggz's parsers, this trusts that no earlier bits look
// like a longer run of modes.
func modes(setup []byte) ([]bool, error) {
	r := backReader{b: setup, pos: len(setup) * 8}
	found := false
	for r.pos > 97 && !found {
		found = r.bit() == 1
	}
	if !found {
		return nil, invalid("no framing bit in the setup header")
	}
	framing := r.pos
	count := 0
	for n := 0; r.pos >= 97 && n < 64; {
		if r.bits(8) > 63 || r.bits(16) != 0 || r.bits(16) != 0 {
			break
		}
		r.bits(1)
		n++
		if p := r; p.bits(6)+1 == n {
			count = n
		}
	}
	if count == 0 {
		return nil, invalid("no mode configuration in the setup header")
	}
	long := make([]bool, count)
	r.pos = framing
	for i := count - 1; i >= 0; i-- {
		r.bits(40)
		long[i] = r.bits(1) == 1
	}
	return long, nil
}

// backReader reads a Vorbis bit stream from its end towards its start.
// Vorbis packs fields from the least significant bit up, so read
// backwards each field comes most significant bit first.
type backReader struct {
	b   []byte
	pos int // bits before the read position
}

func (r *backReader) bit() int {
	if r.pos <= 0 {
		return 0
	}
	r.pos--
	return int(r.b[r.pos/8] >> (r.pos % 8) & 1)
}

func (r *backReader) bits(n int) int {
	v := 0
	for range n {
		v = v<<1 | r.bit()
	}
	return v
}

// Clock counts the samples each audio packet of a stream decodes to: the
// overlap of its block with the one before, a quarter of each. The first
// packet of a stream decodes to none.
type Clock struct {
	h Header
	// prev is the block size of the previous packet: 0 at the start of
	// the stream, -1 after Reset.
	prev int
}

// NewClock returns a Clock for the stream h describes.
func NewClock(h Header) *Clock { return &Clock{h: h} }

// Reset forgets the packets before, as after a seek. The block before
// the next packet is then taken from the packet's window flag when it is
// a long block, and is taken to be short otherwise.
func (c *Clock) Reset() { c.prev = -1 }

// Next returns the number of samples per channel the next packet decodes
// to.
func (c *Clock) Next(packet []byte) (int, error) {
	cur, err := c.h.BlockSize(packet)
	if err != nil {
		return 0, err
	}
	prev := c.prev
	if prev < 0 {
		prev = c.h.BlockSizes[0]
		n := bits.Len(uint(len(c.h.long) - 1))
		if cur == c.h.BlockSizes[1] && packet[0]>>(1+n)&1 != 0 {
			prev = c.h.BlockSizes[1]
		}
	}
	c.prev = cur
	if prev == 0 {
		return 0, nil
	}
	return prev/4 + cur/4, nil
}

// BlockSize returns the block size of an audio packet.
func (h Header) BlockSize(packet []byte) (int, error) {
	if len(packet) == 0 || packet[0]&1 != 0 {
		return 0, invalid("not an audio packet")
	}
	n := bits.Len(uint(len(h.long) - 1))
	mode := int(packet[0]>>1) & (1<<n - 1)
	if mode >= len(h.long) {
		return 0, invalid("mode %d of %d", mode, len(h.long))
	}
	if h.long[mode] {
		return h.BlockSizes[1], nil
	}
	return h.BlockSizes[0], nil
}

// SplitXiph splits a codec configuration in Xiph lacing (the packet count
// less one, the sizes of all packets but the last in lacing values, then
// the packets) into its packets.
func SplitXiph(b []byte) ([][]byte, error) {
	if len(b) == 0 {
		return nil, invalid("empty configuration")
	}
	n := int(b[0]) + 1
	p := 1
	sizes := make([]int, n)
	rest := len(b) - 1
	for i := range n - 1 {
		for {
			if p >= len(b) {
				return nil, invalid("truncated lacing")
			}
			sizes[i] += int(b[p])
			p++
			if b[p-1] < 255 {
				break
			}
		}
		rest -= sizes[i]
	}
	rest -= p - 1
	if rest < 0 {
		return nil, invalid("lacing exceeds the configuration")
	}
	sizes[n-1] = rest
	out := make([][]byte, n)
	for i, s := range sizes {
		out[i] = b[p : p+s]
		p += s
	}
	return out, nil
}

// JoinXiph lays packets out in Xiph lacing.
func JoinXiph(packets ...[]byte) []byte {
	b := []byte{byte(len(packets) - 1)}
	for _, p := range packets[:len(packets)-1] {
		n := len(p)
		for ; n >= 255; n -= 255 {
			b = append(b, 255)
		}
		b = append(b, byte(n))
	}
	for _, p := range packets {
		b = append(b, p...)
	}
	return b
}

// ParseConfig splits a codec configuration into the three headers and
// parses them.
func ParseConfig(config []byte) (Header, [][]byte, error) {
	packets, err := SplitXiph(config)
	if err != nil {
		return Header{}, nil, err
	}
	if len(packets) != 3 {
		return Header{}, nil, invalid("%d header packets", len(packets))
	}
	h, err := ParseHeaders(packets[0], packets[2])
	return h, packets, err
}

// Format is the mediaformat.AudioFormat of a stream with these headers.
func Format(h Header, ident, comment, setup []byte) mediaformat.AudioFormat {
	return mediaformat.AudioFormat{
		Codec:      mediaformat.Vorbis,
		SampleRate: h.SampleRate,
		Channels:   h.Channels,
		Config:     JoinXiph(ident, comment, setup),
	}
}
