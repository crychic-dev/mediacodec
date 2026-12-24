package mp3

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/internal/timescale"
)

// MaxSyncSearch bounds how far the Reader looks for the next frame past
// bytes that are not one: junk between frames, tags at the end.
var MaxSyncSearch = 64 << 10

// MaxFrames bounds the frames the seek index holds, so that a hostile
// file cannot make it grow without end.
var MaxFrames = 8_000_000

// DecoderDelay is the delay of the Layer III synthesis in samples, which
// a LAME tag's encoder delay does not include.
const DecoderDelay = 529

// reservoir is the most main data a frame may take from the frames
// before it (main_data_begin is 9 bits).
const reservoir = 511

// Reader reads the frames of an MP3 file. It is a
// mediaformat.PacketReader; over an io.ReadSeeker it is a
// mediaformat.PacketSeeker as well.
type Reader struct {
	br     *bufio.Reader
	rs     io.ReadSeeker // nil when the source cannot seek
	closer io.Closer
	base   int64 // position of the file in rs
	pos    int64 // offset (from base) of the next byte br returns

	first  Header
	format mediaformat.AudioFormat
	// audio is the offset of the first audio frame.
	audio int64
	// frames is the number of audio frames the Xing or VBRI header
	// gives, or 0.
	frames int64
	// end is the number of decoded samples that belong to the
	// presentation, counted from the first decoded sample, or -1 when no
	// LAME tag says.
	end int64
	// next is the index of the next frame.
	next int64

	index []int64 // offsets of the audio frames, built on the first seek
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

// NewReader skips the ID3v2 tags at the start of r and reads the first
// frame. When r is an io.ReadSeeker the file is taken to start at its
// current position and SeekKeyframe and Length work.
func NewReader(r io.Reader) (*Reader, error) {
	rd := &Reader{br: bufio.NewReaderSize(r, 64<<10), end: -1}
	if rs, ok := r.(io.ReadSeeker); ok {
		if base, err := rs.Seek(0, io.SeekCurrent); err == nil {
			rd.rs, rd.base = rs, base
		}
	}
	if err := rd.readStart(); err != nil {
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

func (r *Reader) discard(n int) error {
	d, err := r.br.Discard(n)
	r.pos += int64(d)
	return err
}

// skipID3 skips the ID3v2 tags at the current position.
func (r *Reader) skipID3() error {
	for {
		b, err := r.br.Peek(10)
		if err != nil || string(b[:3]) != "ID3" {
			return nil
		}
		size := int(b[6]&0x7F)<<21 | int(b[7]&0x7F)<<14 | int(b[8]&0x7F)<<7 | int(b[9]&0x7F)
		if b[5]&0x10 != 0 {
			size += 10 // footer
		}
		if err := r.discard(10 + size); err != nil {
			return fmt.Errorf("mp3: truncated ID3v2 tag: %w", mediaformat.ErrInvalidData)
		}
	}
}

// sync moves to the next frame header that is compatible with want (any
// Layer III header when want is zero) and returns it. Where a frame is
// expected, a compatible header is taken as it is. Elsewhere a header
// counts only when the bytes after its frame are another header, a tag
// or the end of the file, which keeps a stray sync word in junk from
// passing for one.
// It returns io.EOF when no frame follows within MaxSyncSearch bytes.
func (r *Reader) sync(want Header) (Header, error) {
	var unsupported error
	for skipped := 0; skipped <= MaxSyncSearch; skipped++ {
		b, err := r.br.Peek(HeaderSize)
		if err != nil {
			break
		}
		h, herr := ParseHeader(b)
		if herr == nil && (want == Header{} || want.compatible(h)) && (skipped == 0 && want != Header{} || r.followed(h)) {
			return h, nil
		}
		if herr != nil && errors.Is(herr, mediaformat.ErrUnsupported) && unsupported == nil {
			unsupported = herr
		}
		if err := r.discard(1); err != nil {
			break
		}
	}
	if unsupported != nil && want == (Header{}) {
		return Header{}, unsupported
	}
	return Header{}, io.EOF
}

// followed reports whether the frame of h at the current position is
// followed by a compatible header or by the end of the file.
func (r *Reader) followed(h Header) bool {
	b, err := r.br.Peek(h.Size + HeaderSize)
	if len(b) <= h.Size {
		return err != nil && len(b) == h.Size
	}
	if len(b) < h.Size+HeaderSize {
		return true // a tag or a short tail follows
	}
	n, err := ParseHeader(b[h.Size:])
	if err == nil && h.compatible(n) {
		return true
	}
	switch string(b[h.Size : h.Size+3]) {
	case "TAG", "APE", "LYR", "ID3":
		return true // a tag ends the frames
	}
	return false
}

func (r *Reader) readStart() error {
	if err := r.skipID3(); err != nil {
		return err
	}
	h, err := r.sync(Header{})
	if err == io.EOF {
		return fmt.Errorf("mp3: no Layer III frame: %w", mediaformat.ErrInvalidData)
	}
	if err != nil {
		return err
	}
	r.first = h
	r.format = mediaformat.AudioFormat{Codec: mediaformat.MP3, SampleRate: h.SampleRate, Channels: h.Channels, FrameSamples: h.Samples}
	r.audio = r.pos
	b, _ := r.br.Peek(h.Size)
	if len(b) == h.Size && r.parseInfo(h, b) {
		if err := r.discard(h.Size); err != nil {
			return err
		}
		r.audio = r.pos
	}
	return nil
}

// parseInfo reads the Xing, Info or VBRI header in frame b and reports
// whether b is one (and so holds no audio).
func (r *Reader) parseInfo(h Header, b []byte) bool {
	off := HeaderSize + h.sideInfoSize()
	if h.CRC {
		off += 2
	}
	if len(b) >= off+8 && (string(b[off:off+4]) == "Xing" || string(b[off:off+4]) == "Info") {
		flags := binary.BigEndian.Uint32(b[off+4:])
		p := off + 8
		if flags&1 != 0 && len(b) >= p+4 {
			r.frames = int64(binary.BigEndian.Uint32(b[p:]))
			p += 4
		}
		for bit, size := range map[uint32]int{2: 4, 4: 100, 8: 4} {
			if flags&bit != 0 {
				p += size
			}
		}
		// The LAME tag: a 9-byte encoder name, then 12 bytes the delays
		// follow.
		if len(b) >= p+24 {
			name := string(b[p : p+4])
			if name == "LAME" || name == "Lavf" || name == "Lavc" {
				v := int64(b[p+21])<<16 | int64(b[p+22])<<8 | int64(b[p+23])
				start, pad := v>>12, v&0xFFF
				r.format.Delay = int(start) + DecoderDelay
				if r.frames > 0 {
					total := r.frames * int64(h.Samples)
					r.end = min(total-pad+DecoderDelay, total)
				}
			}
		}
		return true
	}
	// VBRI sits right after the 32 bytes that follow the header.
	const vbri = HeaderSize + 32
	if len(b) >= vbri+18 && string(b[vbri:vbri+4]) == "VBRI" {
		r.frames = int64(binary.BigEndian.Uint32(b[vbri+14:]))
		return true
	}
	return false
}

// Format describes the stream. Delay is the encoder delay of the LAME
// tag plus DecoderDelay, or 0 without a LAME tag.
func (r *Reader) Format() mediaformat.AudioFormat { return r.format }

// Codec implements mediaformat.PacketReader: MP3.
func (r *Reader) Codec() mediaformat.Codec { return mediaformat.MP3 }

// TimeScale implements mediaformat.PacketReader: the sample rate.
func (r *Reader) TimeScale() int32 { return int32(r.format.SampleRate) }

// ReadPacket implements mediaformat.PacketReader: the next frame, header
// included. Its PTS counts samples from the start of the presentation,
// and its Duration ends at the end of the presentation that the LAME tag
// gives. Junk between frames is skipped. It returns io.EOF after the last
// whole frame.
func (r *Reader) ReadPacket() (mediaformat.Packet, error) {
	h, err := r.sync(r.first)
	if err != nil {
		return mediaformat.Packet{}, err
	}
	data := make([]byte, h.Size)
	n, err := io.ReadFull(r.br, data)
	r.pos += int64(n)
	if err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			err = io.EOF // a frame cut short ends the stream
		}
		return mediaformat.Packet{}, err
	}
	spf := int64(r.first.Samples)
	start := r.next * spf
	r.next++
	pts := start - int64(r.format.Delay)
	dur := spf
	if r.end >= 0 {
		dur = max(min(spf, r.end-start), 0)
	}
	return mediaformat.Packet{Data: data, PTS: pts, DTS: pts, Duration: dur, Keyframe: true}, nil
}

// buildIndex lists the offsets of the audio frames.
func (r *Reader) buildIndex() error {
	if r.rs == nil {
		return errors.New("mp3: the reader cannot seek")
	}
	if r.index != nil {
		return nil
	}
	if err := r.moveTo(r.audio); err != nil {
		return err
	}
	index := []int64{}
	for {
		h, err := r.sync(r.first)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if len(index) >= MaxFrames {
			return fmt.Errorf("mp3: more than MaxFrames (%d) frames", MaxFrames)
		}
		index = append(index, r.pos)
		if err := r.discard(h.Size); err != nil {
			index = index[:len(index)-1]
			break
		}
	}
	r.index = index
	return nil
}

func (r *Reader) moveTo(off int64) error {
	if _, err := r.rs.Seek(r.base+off, io.SeekStart); err != nil {
		return err
	}
	r.br.Reset(r.rs)
	r.pos = off
	return nil
}

// Length implements mediaformat.PacketSeeker: the presentation length
// from the Xing or VBRI header, or from the frames of the file when the
// reader can seek and the header gives none, else 0.
func (r *Reader) Length() time.Duration {
	frames := r.frames
	if frames == 0 && r.rs != nil {
		pos, next := r.pos, r.next
		if r.buildIndex() != nil || r.moveTo(pos) != nil {
			return 0
		}
		r.next = next
		frames = int64(len(r.index))
	}
	end := frames * int64(r.first.Samples)
	if r.end >= 0 {
		end = r.end
	}
	return max(r.toDuration(end-int64(r.format.Delay)), 0)
}

func (r *Reader) toDuration(samples int64) time.Duration {
	return time.Duration(timescale.Trunc(samples, int64(r.format.SampleRate), int64(time.Second)))
}

// SeekKeyframe implements mediaformat.PacketSeeker. A frame may take its
// main data from the frames before it and its first samples overlap the
// last ones of the frame before, so the reader is positioned two frames
// and the bit reservoir before the frame that holds t, and the
// presentation time of that frame is returned. Flush the decoder, decode
// from there and drop the samples before t.
func (r *Reader) SeekKeyframe(t time.Duration) (time.Duration, error) {
	if err := r.buildIndex(); err != nil {
		return 0, err
	}
	spf := int64(r.first.Samples)
	target := timescale.Trunc(int64(max(t, 0)), int64(time.Second), int64(r.format.SampleRate)) + int64(r.format.Delay)
	i := 0
	if len(r.index) > 0 {
		j := min(int(target/spf), len(r.index)-1)
		i = max(j-2, 0)
		for i > 0 && r.index[max(j-2, 0)]-r.index[i] < reservoir {
			i--
		}
	}
	off := r.audio
	if len(r.index) > 0 {
		off = r.index[i]
	}
	if err := r.moveTo(off); err != nil {
		return 0, err
	}
	r.next = int64(i)
	return r.toDuration(int64(i)*spf - int64(r.format.Delay)), nil
}

var _ mediaformat.PacketSeeker = (*Reader)(nil)
