package audioutil

import (
	"encoding/binary"
	"fmt"

	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
)

// FLACStreamInfoSize is the size of the body of a STREAMINFO block.
const FLACStreamInfoSize = 34

// FLACStreamInfo is what a decoder needs of a FLAC STREAMINFO block.
type FLACStreamInfo struct {
	SampleRate    int
	Channels      int
	BitsPerSample int
	MaxBlockSize  int
	// Body is the 34-byte block body.
	Body []byte
}

// ParseFLACConfig reads the STREAMINFO of a FLAC Format.Config: "fLaC"
// and the metadata blocks, the blocks alone, or a bare STREAMINFO body.
func ParseFLACConfig(b []byte) (FLACStreamInfo, error) {
	if len(b) >= 4 && string(b[:4]) == "fLaC" {
		b = b[4:]
	}
	if len(b) >= 4+FLACStreamInfoSize && b[0]&0x7F == 0 && int(b[1])<<16|int(b[2])<<8|int(b[3]) >= FLACStreamInfoSize {
		b = b[4:]
	}
	if len(b) < FLACStreamInfoSize {
		return FLACStreamInfo{}, fmt.Errorf("audiocodec: no FLAC STREAMINFO in Format.Config: %w", codec.ErrInvalidData)
	}
	v := binary.BigEndian.Uint64(b[10:])
	si := FLACStreamInfo{
		SampleRate:    int(v >> 44),
		Channels:      int(v>>41&7) + 1,
		BitsPerSample: int(v>>36&31) + 1,
		MaxBlockSize:  int(binary.BigEndian.Uint16(b[2:])),
		Body:          b[:FLACStreamInfoSize],
	}
	if si.SampleRate == 0 || si.BitsPerSample < 4 || si.MaxBlockSize < 16 {
		return FLACStreamInfo{}, fmt.Errorf("audiocodec: FLAC STREAMINFO says %d Hz and %d-bit samples: %w", si.SampleRate, si.BitsPerSample, codec.ErrInvalidData)
	}
	return si, nil
}

// FLACConfig is "fLaC" and the STREAMINFO block, flagged as the last one:
// the form Matroska and WebCodecs take.
func FLACConfig(si FLACStreamInfo) []byte {
	b := append([]byte("fLaC"), 0x80, 0, 0, FLACStreamInfoSize)
	return append(b, si.Body...)
}

// SplitXiph splits a configuration in Xiph lacing, which is how
// Format.Config holds the three Vorbis headers: the packet count less
// one, the sizes of all packets but the last in lacing values, then the
// packets.
func SplitXiph(b []byte) ([][]byte, error) {
	bad := fmt.Errorf("audiocodec: Format.Config is no Xiph lacing: %w", codec.ErrInvalidData)
	if len(b) == 0 {
		return nil, bad
	}
	n := int(b[0]) + 1
	p := 1
	sizes := make([]int, n)
	rest := len(b) - 1
	for i := range n - 1 {
		for {
			if p >= len(b) {
				return nil, bad
			}
			sizes[i] += int(b[p])
			p++
			if b[p-1] < 255 {
				break
			}
		}
		rest -= sizes[i]
	}
	if rest -= p - 1; rest < 0 {
		return nil, bad
	}
	sizes[n-1] = rest
	out := make([][]byte, n)
	for i, s := range sizes {
		out[i] = b[p : p+s]
		p += s
	}
	return out, nil
}
