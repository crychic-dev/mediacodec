package flac

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/internal/timescale"
)

// MaxFrameSize bounds a frame. The largest a FLAC encoder makes, a
// verbatim block of 65535 samples of eight 32-bit channels, is about
// 2 MiB.
var MaxFrameSize = 4 << 20

// MaxSyncSearch bounds how far the Reader looks for a frame past bytes
// that are not one.
var MaxSyncSearch = 1 << 20

// bisectWindow is where seeking stops bisecting and reads frame by
// frame.
const bisectWindow = 64 << 10

const chunk = 64 << 10

// Reader reads the frames of a FLAC file. It is a
// mediaformat.PacketReader; over an io.ReadSeeker it is a
// mediaformat.PacketSeeker as well.
type Reader struct {
	r      io.Reader
	rs     io.ReadSeeker // nil when r cannot seek
	closer io.Closer
	base   int64 // position of the file in rs

	// buf holds the bytes of the file from offset off on.
	buf []byte
	off int64
	eof bool

	info     StreamInfo
	format   mediaformat.AudioFormat
	variable bool
	audio    int64 // offset of the first frame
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

// NewReader reads the metadata blocks of the file in r up to the first
// frame. An ID3v2 tag in front is skipped. When r is an io.ReadSeeker the
// file is taken to start at its current position and SeekKeyframe and
// Length work.
func NewReader(r io.Reader) (*Reader, error) {
	rd := &Reader{r: r}
	if rs, ok := r.(io.ReadSeeker); ok {
		if base, err := rs.Seek(0, io.SeekCurrent); err == nil {
			rd.rs, rd.base = rs, base
		}
	}
	if err := rd.readMetadata(); err != nil {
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

// fill makes buf hold at least n bytes, or all that is left of the file.
// It reports whether it holds n.
func (r *Reader) fill(n int) (bool, error) {
	for len(r.buf) < n && !r.eof {
		if cap(r.buf)-len(r.buf) < chunk {
			nb := make([]byte, len(r.buf), max(2*cap(r.buf), len(r.buf)+chunk))
			copy(nb, r.buf)
			r.buf = nb
		}
		m, err := r.r.Read(r.buf[len(r.buf):cap(r.buf)])
		r.buf = r.buf[:len(r.buf)+m]
		if err == io.EOF {
			r.eof = true
		} else if err != nil {
			return false, err
		}
	}
	return len(r.buf) >= n, nil
}

// consume drops the first n bytes of buf.
func (r *Reader) consume(n int) {
	r.buf = r.buf[:copy(r.buf, r.buf[n:])]
	r.off += int64(n)
}

// skip drops the next n bytes of the file.
func (r *Reader) skip(n int64) error {
	for n > 0 {
		if len(r.buf) == 0 {
			if ok, err := r.fill(1); err != nil {
				return err
			} else if !ok {
				return io.ErrUnexpectedEOF
			}
		}
		m := int(min(n, int64(len(r.buf))))
		r.consume(m)
		n -= int64(m)
	}
	return nil
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("flac: "+format+": %w", append(args, mediaformat.ErrInvalidData)...)
}

func (r *Reader) readMetadata() error {
	if ok, err := r.fill(10); err != nil {
		return err
	} else if ok && string(r.buf[:3]) == "ID3" {
		b := r.buf
		size := int64(b[6]&0x7F)<<21 | int64(b[7]&0x7F)<<14 | int64(b[8]&0x7F)<<7 | int64(b[9]&0x7F)
		if b[5]&0x10 != 0 {
			size += 10
		}
		if err := r.skip(10 + size); err != nil {
			return invalid("truncated ID3v2 tag")
		}
	}
	if ok, err := r.fill(4); err != nil {
		return err
	} else if !ok || string(r.buf[:4]) != "fLaC" {
		return invalid("no fLaC marker")
	}
	r.consume(4)
	for first := true; ; first = false {
		if ok, err := r.fill(4); err != nil {
			return err
		} else if !ok {
			return invalid("truncated metadata")
		}
		last, typ := r.buf[0]&0x80 != 0, r.buf[0]&0x7F
		size := int(r.buf[1])<<16 | int(r.buf[2])<<8 | int(r.buf[3])
		r.consume(4)
		if first {
			if typ != 0 || size < StreamInfoSize {
				return invalid("the first metadata block is not STREAMINFO")
			}
			if ok, err := r.fill(StreamInfoSize); err != nil {
				return err
			} else if !ok {
				return invalid("truncated STREAMINFO")
			}
			si, err := ParseStreamInfo(r.buf)
			if err != nil {
				return err
			}
			r.info = si
			r.format = si.Format(r.buf[:StreamInfoSize])
		}
		if err := r.skip(int64(size)); err != nil {
			return invalid("truncated metadata")
		}
		if last {
			break
		}
	}
	r.audio = r.off
	if h, err := r.header(); err == nil {
		r.variable = h.Variable
	}
	return nil
}

// Info returns the STREAMINFO block.
func (r *Reader) Info() StreamInfo { return r.info }

// Format describes the stream. Config holds the STREAMINFO block.
func (r *Reader) Format() mediaformat.AudioFormat {
	f := r.format
	f.Config = append([]byte(nil), f.Config...)
	return f
}

// Codec implements mediaformat.PacketReader: FLAC.
func (r *Reader) Codec() mediaformat.Codec { return mediaformat.FLAC }

// TimeScale implements mediaformat.PacketReader: the sample rate.
func (r *Reader) TimeScale() int32 { return int32(r.info.SampleRate) }

// headerAt parses the frame header at buf[i:] and checks that it fits
// the stream.
func (r *Reader) headerAt(i int) (FrameHeader, bool) {
	if len(r.buf)-i < 2 || r.buf[i] != 0xFF || r.buf[i+1]&0xFE != 0xF8 {
		return FrameHeader{}, false
	}
	r.fill(i + MaxFrameHeaderSize)
	h, err := ParseFrameHeader(r.buf[i:min(len(r.buf), i+MaxFrameHeaderSize)])
	return h, err == nil && h.fits(r.info) && (r.audio == r.off && i == 0 || h.Variable == r.variable)
}

// header moves to the next frame header and returns it, skipping what
// lies before it. It returns io.EOF when none follows within
// MaxSyncSearch bytes.
func (r *Reader) header() (FrameHeader, error) {
	for skipped := 0; skipped <= MaxSyncSearch; skipped++ {
		if ok, err := r.fill(2); err != nil {
			return FrameHeader{}, err
		} else if !ok {
			return FrameHeader{}, io.EOF
		}
		if h, ok := r.headerAt(0); ok {
			return h, nil
		}
		r.consume(1)
	}
	return FrameHeader{}, io.EOF
}

// ReadPacket implements mediaformat.PacketReader: the next frame, header
// and CRC-16 included. Its PTS is the number of its first sample and its
// Duration its block size. Bytes between frames are skipped. It returns
// io.EOF after the last frame.
func (r *Reader) ReadPacket() (mediaformat.Packet, error) {
	h, err := r.header()
	if err != nil {
		return mediaformat.Packet{}, err
	}
	end, err := r.frameEnd(h)
	if err != nil {
		return mediaformat.Packet{}, err
	}
	data := append([]byte(nil), r.buf[:end]...)
	r.consume(end)
	pts := h.SampleNumber(r.info)
	dur := int64(h.BlockSize)
	if t := r.info.TotalSamples; t > 0 && pts+dur > t {
		dur = max(t-pts, 0)
	}
	return mediaformat.Packet{Data: data, PTS: pts, DTS: pts, Duration: dur, Keyframe: true}, nil
}

// frameEnd finds the end of the frame at buf[0]: the first place after
// it where its CRC-16 checks and a valid frame header starts. At the end
// of the file it is the last place where the CRC checks, which leaves out
// a tag after the frames.
func (r *Reader) frameEnd(h FrameHeader) (int, error) {
	var crc uint16
	lastZero := -1
	for i := 0; ; i++ {
		if i >= len(r.buf) {
			if ok, err := r.fill(i + chunk); err != nil {
				return 0, err
			} else if !ok && i >= len(r.buf) {
				if crc == 0 || lastZero < 0 {
					return i, nil
				}
				return lastZero, nil
			}
		}
		if i > MaxFrameSize {
			return 0, invalid("frame at offset %d exceeds MaxFrameSize (%d)", r.off, MaxFrameSize)
		}
		if crc == 0 && i > h.Size+1 {
			if _, ok := r.headerAt(i); ok {
				return i, nil
			}
		}
		crc = crc16(crc, r.buf[i:i+1])
		if crc == 0 {
			lastZero = i + 1
		}
	}
}

func (r *Reader) moveTo(off int64) error {
	if _, err := r.rs.Seek(r.base+off, io.SeekStart); err != nil {
		return err
	}
	r.buf, r.off, r.eof = r.buf[:0], off, false
	return nil
}

func (r *Reader) size() (int64, error) {
	end, err := r.rs.Seek(0, io.SeekEnd)
	return end - r.base, err
}

// headerAfter returns the offset and the header of the first frame
// header at or after off and before limit.
func (r *Reader) headerAfter(off, limit int64) (int64, FrameHeader, bool, error) {
	if err := r.moveTo(off); err != nil {
		return 0, FrameHeader{}, false, err
	}
	for r.off < limit {
		if ok, err := r.fill(2); err != nil {
			return 0, FrameHeader{}, false, err
		} else if !ok {
			break
		}
		if h, ok := r.headerAt(0); ok {
			return r.off, h, true, nil
		}
		r.consume(1)
	}
	return 0, FrameHeader{}, false, nil
}

// SeekKeyframe implements mediaformat.PacketSeeker. Every frame decodes
// on its own: the reader moves to the frame that holds the sample at t,
// found by bisection on the sample numbers of the frame headers, and
// returns that frame's time. Flush the decoder, decode from there and
// drop the samples before t.
func (r *Reader) SeekKeyframe(t time.Duration) (time.Duration, error) {
	if r.rs == nil {
		return 0, errors.New("flac: the reader cannot seek")
	}
	size, err := r.size()
	if err != nil {
		return 0, err
	}
	target := timescale.Trunc(int64(max(t, 0)), int64(time.Second), int64(r.info.SampleRate))
	lo, hi := r.audio, size
	for hi-lo > bisectWindow {
		mid := lo + (hi-lo)/2
		off, h, ok, err := r.headerAfter(mid, hi)
		if err != nil {
			return 0, err
		}
		if ok && h.SampleNumber(r.info) <= target {
			lo = off
		} else {
			hi = mid
		}
	}
	at := lo
	var pts int64
	if err := r.moveTo(lo); err != nil {
		return 0, err
	}
	for {
		if _, err := r.header(); err != nil {
			break
		}
		start := r.off
		p, err := r.ReadPacket()
		if err != nil {
			break
		}
		at, pts = start, p.PTS
		if p.PTS+p.Duration > target {
			break
		}
	}
	if err := r.moveTo(at); err != nil {
		return 0, err
	}
	return r.toDuration(pts), nil
}

// Length implements mediaformat.PacketSeeker: the play time of the
// samples STREAMINFO counts. When it does not count them and the reader
// can seek, the end of the last frame of the file gives it; otherwise it
// is 0.
func (r *Reader) Length() time.Duration {
	if r.info.TotalSamples > 0 {
		return r.toDuration(r.info.TotalSamples)
	}
	if r.rs == nil {
		return 0
	}
	defer r.moveTo(r.off)
	size, err := r.size()
	if err != nil {
		return 0
	}
	var end int64
	from := max(r.audio, size-int64(2*r.info.MaxFrameSize)-bisectWindow)
	for from < size {
		at, h, ok, err := r.headerAfter(from, size)
		if err != nil || !ok {
			break
		}
		end = max(end, h.SampleNumber(r.info)+int64(h.BlockSize))
		from = at + 1
	}
	return r.toDuration(end)
}

func (r *Reader) toDuration(samples int64) time.Duration {
	return time.Duration(timescale.Trunc(samples, int64(r.info.SampleRate), int64(time.Second)))
}

var _ mediaformat.PacketSeeker = (*Reader)(nil)
