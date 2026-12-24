package ogg

import (
	"encoding/binary"
	"fmt"
	"time"

	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/flac"
	"github.com/crychic-dev/mediacodec/mediaformat/opus"
	"github.com/crychic-dev/mediacodec/mediaformat/vorbis"
)

// mapping is what the Reader needs to know of the codec of a stream: its
// header packets and the samples each audio packet codes (RFC 7845 for
// Opus, the Vorbis I specification, the Ogg FLAC mapping).
type mapping interface {
	// header takes header packet i (i ≥ 1; packet 0 made the mapping)
	// and reports whether it was the last one.
	header(i int, packet []byte) (last bool, err error)
	format() mediaformat.AudioFormat
	// tags is the comment header.
	tags() []byte
	// samples returns the number of samples per channel the next audio
	// packet decodes to.
	samples(packet []byte) (int64, error)
	// reset forgets the packets before, for a seek; start says the next
	// packet is the first of the stream.
	reset(start bool)
	// origin is the granule position of presentation time 0.
	origin() int64
	// preroll is how far before a seek target decoding has to start for
	// the output to be right.
	preroll() int64
}

// newMapping recognises the codec from the first packet of a stream and
// reports whether it is the only header packet.
func newMapping(first []byte) (mapping, bool, error) {
	switch {
	case len(first) >= 8 && string(first[:8]) == "OpusHead":
		head, err := opus.ParseHead(first)
		if err != nil {
			return nil, false, fmt.Errorf("ogg: %w", err)
		}
		return &opusMapping{head: head, id: first}, false, nil
	case vorbis.IsHeader(first, 1):
		return &vorbisMapping{packets: [][]byte{first}}, false, nil
	case len(first) >= 5 && string(first[:5]) == "\x7fFLAC":
		return newFLACMapping(first)
	}
	return nil, false, fmt.Errorf("ogg: the first stream is neither Opus, Vorbis nor FLAC: %w", mediaformat.ErrUnsupported)
}

type opusMapping struct {
	head opus.Head
	id   []byte
	tag  []byte
}

func (m *opusMapping) header(i int, p []byte) (bool, error) {
	if len(p) < 8 || string(p[:8]) != "OpusTags" {
		return false, fmt.Errorf("ogg: no OpusTags header: %w", mediaformat.ErrInvalidData)
	}
	m.tag = p
	return true, nil
}

func (m *opusMapping) format() mediaformat.AudioFormat {
	return mediaformat.AudioFormat{Codec: mediaformat.Opus, SampleRate: opus.SampleRate, Channels: m.head.Channels, Config: m.id, Delay: m.head.PreSkip}
}

func (m *opusMapping) tags() []byte { return m.tag }

func (m *opusMapping) samples(p []byte) (int64, error) {
	n, err := opus.PacketSamples(p)
	if err != nil {
		return 0, fmt.Errorf("ogg: %w", err)
	}
	return int64(n), nil
}

func (m *opusMapping) reset(bool)     {}
func (m *opusMapping) origin() int64  { return int64(m.head.PreSkip) }
func (m *opusMapping) preroll() int64 { return int64(opusPreroll / (time.Second / opus.SampleRate)) }

// opusPreroll is how far before a seek target decoding has to start for
// the output to have converged (RFC 7845, section 4.6).
const opusPreroll = 80 * time.Millisecond

type vorbisMapping struct {
	packets [][]byte // identification, comment, setup
	head    vorbis.Header
	clock   *vorbis.Clock
}

func (m *vorbisMapping) header(i int, p []byte) (bool, error) {
	want := byte(2*i + 1)
	if !vorbis.IsHeader(p, want) {
		return false, fmt.Errorf("ogg: Vorbis header packet %d is not of type %d: %w", i, want, mediaformat.ErrInvalidData)
	}
	m.packets = append(m.packets, p)
	if i < 2 {
		return false, nil
	}
	h, err := vorbis.ParseHeaders(m.packets[0], m.packets[2])
	if err != nil {
		return false, fmt.Errorf("ogg: %w", err)
	}
	m.head, m.clock = h, vorbis.NewClock(h)
	return true, nil
}

func (m *vorbisMapping) format() mediaformat.AudioFormat {
	return vorbis.Format(m.head, m.packets[0], m.packets[1], m.packets[2])
}

func (m *vorbisMapping) tags() []byte { return m.packets[1] }

func (m *vorbisMapping) samples(p []byte) (int64, error) {
	n, err := m.clock.Next(p)
	if err != nil {
		return 0, fmt.Errorf("ogg: %w", err)
	}
	return int64(n), nil
}

func (m *vorbisMapping) reset(start bool) {
	if start {
		m.clock = vorbis.NewClock(m.head)
	} else {
		m.clock.Reset()
	}
}

func (m *vorbisMapping) origin() int64  { return 0 }
func (m *vorbisMapping) preroll() int64 { return int64(m.head.BlockSizes[1]) }

type flacMapping struct {
	info    flac.StreamInfo
	body    []byte
	headers int // header packets after the first, 0 when not said
	comment []byte
}

// newFLACMapping reads the first packet of Ogg FLAC: 0x7F "FLAC", the
// mapping version, the number of header packets that follow, then "fLaC"
// and the STREAMINFO block.
func newFLACMapping(p []byte) (mapping, bool, error) {
	if len(p) < 13+flac.StreamInfoSize || string(p[9:13]) != "fLaC" {
		return nil, false, fmt.Errorf("ogg: no FLAC identification header: %w", mediaformat.ErrInvalidData)
	}
	if p[5] != 1 {
		return nil, false, fmt.Errorf("ogg: FLAC mapping version %d.%d: %w", p[5], p[6], mediaformat.ErrUnsupported)
	}
	info, body, err := flac.ParseConfig(p[13:])
	if err != nil {
		return nil, false, fmt.Errorf("ogg: %w", err)
	}
	m := &flacMapping{info: info, body: body, headers: int(binary.BigEndian.Uint16(p[7:]))}
	return m, p[13]&0x80 != 0, nil
}

func (m *flacMapping) header(i int, p []byte) (bool, error) {
	if len(p) < 4 {
		return false, fmt.Errorf("ogg: FLAC metadata packet of %d bytes: %w", len(p), mediaformat.ErrInvalidData)
	}
	if p[0]&0x7F == 4 && m.comment == nil {
		m.comment = p[4:]
	}
	return p[0]&0x80 != 0 || m.headers > 0 && i >= m.headers, nil
}

func (m *flacMapping) format() mediaformat.AudioFormat { return m.info.Format(m.body) }
func (m *flacMapping) tags() []byte                    { return m.comment }

func (m *flacMapping) samples(p []byte) (int64, error) {
	h, err := flac.ParseFrameHeader(p)
	if err != nil {
		return 0, fmt.Errorf("ogg: %w", err)
	}
	return int64(h.BlockSize), nil
}

func (m *flacMapping) reset(bool)     {}
func (m *flacMapping) origin() int64  { return 0 }
func (m *flacMapping) preroll() int64 { return 0 }
