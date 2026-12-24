// Package wav reads WAV files: RIFF WAVE with PCM samples of 8, 16, 24 or
// 32-bit integers or 32-bit floats, in the plain and the extensible
// format. The samples come out as packets of a PCM codec
// (mediaformat.PCMS16LE and the others), which audiocodec decodes by
// converting them, so a player treats a WAV file like any other track.
package wav

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"time"

	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/internal/timescale"
)

// PacketSamples is the number of samples per channel in a packet, the
// last one excepted.
const PacketSamples = 4096

// MaxChannels bounds the channel count a file may declare.
const MaxChannels = 64

// Format tags of the fmt chunk.
const (
	tagPCM        = 1
	tagFloat      = 3
	tagExtensible = 0xFFFE
)

// The first two bytes of the sub-format GUID of WAVE_FORMAT_EXTENSIBLE
// carry the format tag; the remaining 14 are fixed.
var guidTail = []byte{0x00, 0x00, 0x00, 0x00, 0x10, 0x00, 0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}

// Reader reads the samples of a WAV file. It is a
// mediaformat.PacketReader; over an io.ReadSeeker it is a
// mediaformat.PacketSeeker as well.
type Reader struct {
	r      io.Reader
	rs     io.ReadSeeker // nil when r cannot seek
	closer io.Closer
	base   int64 // position of the file in rs

	format mediaformat.AudioFormat
	frame  int   // bytes per sample frame
	data   int64 // offset of the samples from base
	// size is the number of sample bytes, or -1 when the header does not
	// say and the samples run to the end of the file.
	size int64
	// next is the index of the next sample frame to read.
	next int64
	buf  []byte
}

// Open opens the file at path.
func Open(path string) (*Reader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	r, err := NewReader(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	r.closer = f
	return r, nil
}

// NewReader reads the header of the file in r up to its samples. When r
// is an io.ReadSeeker the file is taken to start at its current position
// and SeekKeyframe works.
func NewReader(r io.Reader) (*Reader, error) {
	rd := &Reader{r: r, size: -1}
	if rs, ok := r.(io.ReadSeeker); ok {
		if base, err := rs.Seek(0, io.SeekCurrent); err == nil {
			rd.rs, rd.base = rs, base
		}
	}
	if err := rd.readHeader(); err != nil {
		return nil, err
	}
	return rd, nil
}

// Close closes the file when the Reader was made by Open.
func (r *Reader) Close() error {
	if r.closer != nil {
		err := r.closer.Close()
		r.closer = nil
		return err
	}
	return nil
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("wav: "+format+": %w", append(args, mediaformat.ErrInvalidData)...)
}

func (r *Reader) readHeader() error {
	var riff [12]byte
	if _, err := io.ReadFull(r.r, riff[:]); err != nil {
		return invalid("no RIFF header")
	}
	if string(riff[:4]) != "RIFF" || string(riff[8:]) != "WAVE" {
		return invalid("not a RIFF WAVE file")
	}
	pos := int64(len(riff))
	haveFormat := false
	for {
		var hdr [8]byte
		if _, err := io.ReadFull(r.r, hdr[:]); err != nil {
			return invalid("no data chunk")
		}
		pos += 8
		id, size := string(hdr[:4]), int64(binary.LittleEndian.Uint32(hdr[4:]))
		switch id {
		case "fmt ":
			if size < 16 || size > 1<<10 {
				return invalid("fmt chunk of %d bytes", size)
			}
			body := make([]byte, size+size&1)
			if _, err := io.ReadFull(r.r, body); err != nil {
				return invalid("truncated fmt chunk")
			}
			if err := r.parseFormat(body[:size]); err != nil {
				return err
			}
			haveFormat = true
			pos += int64(len(body))
		case "data":
			if !haveFormat {
				return invalid("data chunk before the fmt chunk")
			}
			r.data = pos
			// A writer that could not seek back leaves the size at 0 or
			// at its maximum; the samples then run to the end.
			if size != 0 && size != math.MaxUint32 {
				r.size = size - size%int64(r.frame)
			}
			return nil
		default:
			skip := size + size&1
			if _, err := io.CopyN(io.Discard, r.r, skip); err != nil {
				return invalid("truncated %q chunk", id)
			}
			pos += skip
		}
	}
}

func (r *Reader) parseFormat(b []byte) error {
	tag := binary.LittleEndian.Uint16(b)
	channels := int(binary.LittleEndian.Uint16(b[2:]))
	rate := int(binary.LittleEndian.Uint32(b[4:]))
	align := int(binary.LittleEndian.Uint16(b[12:]))
	bits := int(binary.LittleEndian.Uint16(b[14:]))
	if tag == tagExtensible {
		if len(b) < 40 || !bytes.Equal(b[26:40], guidTail) {
			return fmt.Errorf("wav: unknown extensible sub-format: %w", mediaformat.ErrUnsupported)
		}
		tag = binary.LittleEndian.Uint16(b[24:])
	}
	if channels <= 0 || channels > MaxChannels || rate <= 0 || rate > math.MaxInt32 {
		return invalid("%d channels at %d Hz", channels, rate)
	}
	if align <= 0 || align%channels != 0 {
		return invalid("block align %d for %d channels", align, channels)
	}
	// The container size decides the layout: 20-bit samples sit in three
	// bytes, 12-bit ones in two.
	size := align / channels
	if bits > size*8 || bits == 0 {
		return invalid("%d-bit samples in %d bytes", bits, size)
	}
	var c mediaformat.Codec
	switch {
	case tag == tagPCM && size == 1:
		c = mediaformat.PCMU8
	case tag == tagPCM && size == 2:
		c = mediaformat.PCMS16LE
	case tag == tagPCM && size == 3:
		c = mediaformat.PCMS24LE
	case tag == tagPCM && size == 4:
		c = mediaformat.PCMS32LE
	case tag == tagFloat && size == 4:
		c = mediaformat.PCMF32LE
	default:
		return fmt.Errorf("wav: format tag %#x with %d-byte samples: %w", tag, size, mediaformat.ErrUnsupported)
	}
	r.frame = align
	r.format = mediaformat.AudioFormat{Codec: c, SampleRate: rate, Channels: channels, FrameSamples: PacketSamples}
	return nil
}

// Format describes the samples: hand it to an audio decoder
// (audiocodec.NewDecoder takes it converted to audiocodec.Format).
func (r *Reader) Format() mediaformat.AudioFormat { return r.format }

// Codec implements mediaformat.PacketReader: one of the PCM codecs.
func (r *Reader) Codec() mediaformat.Codec { return r.format.Codec }

// TimeScale implements mediaformat.PacketReader: the sample rate.
func (r *Reader) TimeScale() int32 { return int32(r.format.SampleRate) }

// Samples is the number of samples per channel in the file, or -1 when
// the header does not say.
func (r *Reader) Samples() int64 {
	if r.size < 0 {
		return -1
	}
	return r.size / int64(r.frame)
}

// ReadPacket implements mediaformat.PacketReader: the next PacketSamples
// samples (fewer at the end), with PTS and Duration in samples. It
// returns io.EOF after the last sample.
func (r *Reader) ReadPacket() (mediaformat.Packet, error) {
	n := int64(PacketSamples)
	if total := r.Samples(); total >= 0 {
		n = min(n, total-r.next)
	}
	if n <= 0 {
		return mediaformat.Packet{}, io.EOF
	}
	want := int(n) * r.frame
	if cap(r.buf) < want {
		r.buf = make([]byte, want)
	}
	got, err := io.ReadFull(r.r, r.buf[:want])
	got -= got % r.frame
	if got == 0 {
		if err == nil || errors.Is(err, io.ErrUnexpectedEOF) {
			err = io.EOF
		}
		return mediaformat.Packet{}, err
	}
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && err != io.EOF {
		return mediaformat.Packet{}, err
	}
	samples := int64(got / r.frame)
	p := mediaformat.Packet{Data: append([]byte(nil), r.buf[:got]...), PTS: r.next, DTS: r.next, Duration: samples, Keyframe: true}
	r.next += samples
	if got < want {
		// A file cut short ends here.
		r.size = r.next * int64(r.frame)
	}
	return p, nil
}

// SeekKeyframe implements mediaformat.PacketSeeker. Every sample is a
// place to start: the reader moves to the sample at t, or the one before
// it, and returns that sample's time.
func (r *Reader) SeekKeyframe(t time.Duration) (time.Duration, error) {
	if r.rs == nil {
		return 0, errors.New("wav: the reader cannot seek")
	}
	rate := int64(r.format.SampleRate)
	i := max(timescale.Trunc(int64(max(t, 0)), int64(time.Second), rate), 0)
	if total := r.Samples(); total >= 0 {
		i = min(i, total)
	}
	if _, err := r.rs.Seek(r.base+r.data+i*int64(r.frame), io.SeekStart); err != nil {
		return 0, err
	}
	r.next = i
	return r.toDuration(i), nil
}

// Length implements mediaformat.PacketSeeker: the play time of the
// samples, or 0 when the header does not give their number.
func (r *Reader) Length() time.Duration { return max(r.toDuration(r.Samples()), 0) }

func (r *Reader) toDuration(samples int64) time.Duration {
	return time.Duration(timescale.Trunc(samples, int64(r.format.SampleRate), int64(time.Second)))
}

var _ mediaformat.PacketSeeker = (*Reader)(nil)
