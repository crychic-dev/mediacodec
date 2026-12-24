package webm

import (
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/internal/timescale"
)

// PacketSource reads the video track as a stream of packets: a
// mediaformat.PacketSeeker, usable with mediacodec.DecodeReader. Seeking
// goes through the keyframes of the index.
type PacketSource struct {
	v    *VideoTrack
	next int
}

// PacketSource returns a packet source positioned at the first frame.
func (v *VideoTrack) PacketSource() *PacketSource { return &PacketSource{v: v} }

// Codec implements mediaformat.PacketReader.
func (s *PacketSource) Codec() mediaformat.Codec { return s.v.Codec }

// TimeScale implements mediaformat.PacketReader (see VideoTrack.TimeScale).
func (s *PacketSource) TimeScale() int32 { return s.v.TimeScale() }

// ReadPacket implements mediaformat.PacketReader.
func (s *PacketSource) ReadPacket() (mediaformat.Packet, error) {
	if s.next >= s.v.FrameCount() {
		return mediaformat.Packet{}, io.EOF
	}
	p, err := s.v.Packet(s.next)
	if err != nil {
		return mediaformat.Packet{}, err
	}
	s.next++
	return p, nil
}

// SeekKeyframe implements mediaformat.PacketSeeker.
func (s *PacketSource) SeekKeyframe(t time.Duration) (time.Duration, error) {
	i := s.v.KeyframeAtOrBefore(t)
	if i < 0 {
		return 0, fmt.Errorf("webm: track %d has no keyframe", s.v.Number)
	}
	s.next = i
	return s.v.TimeOf(s.v.frames[i].ts), nil
}

// Length implements mediaformat.PacketSeeker.
func (s *PacketSource) Length() time.Duration { return s.v.Length() }

var _ mediaformat.PacketSeeker = (*PacketSource)(nil)

// AudioPacketSource reads the audio track as a stream of packets: a
// mediaformat.PacketSeeker. The packets' PTS is in samples (at 48 kHz for
// Opus) with the codec delay taken off, so the presentation starts at 0
// and the samples decoded before it are the ones to drop (see
// AudioTrack.Packet).
//
// Block times have the precision of the file's TimestampScale (1 ms),
// which at 44.1 kHz is no whole number of samples. A Vorbis, FLAC or MP3
// packet that starts within that precision of where the one before it
// ended starts there, so that the samples run on without gaps or
// overlaps. Opus at 48 kHz keeps the block times.
type AudioPacketSource struct {
	a    *AudioTrack
	next int
	// end is where the packet before ended, when follows is set.
	end     int64
	follows bool
}

// PacketSource returns a packet source positioned at the first frame.
func (a *AudioTrack) PacketSource() *AudioPacketSource { return &AudioPacketSource{a: a} }

// Format describes the stream (see AudioTrack.Format).
func (s *AudioPacketSource) Format() mediaformat.AudioFormat { return s.a.Format() }

// Codec implements mediaformat.PacketReader.
func (s *AudioPacketSource) Codec() mediaformat.Codec { return s.a.format.Codec }

// TimeScale implements mediaformat.PacketReader: the sample rate, 48000
// for Opus.
func (s *AudioPacketSource) TimeScale() int32 { return int32(s.a.format.SampleRate) }

// ReadPacket implements mediaformat.PacketReader.
func (s *AudioPacketSource) ReadPacket() (mediaformat.Packet, error) {
	if s.next >= s.a.FrameCount() {
		return mediaformat.Packet{}, io.EOF
	}
	p, err := s.a.Packet(s.next)
	if err != nil {
		return mediaformat.Packet{}, err
	}
	s.next++
	// Two rounded block times are at most one tick off each other.
	tick := timescale.Trunc(s.a.d.scale, int64(time.Second), int64(s.a.format.SampleRate)) + 1
	if s.follows && s.a.format.Codec != mediaformat.Opus && p.PTS != s.end && p.PTS >= s.end-tick && p.PTS <= s.end+tick {
		p.PTS, p.DTS = s.end, s.end
	}
	s.end, s.follows = p.PTS+p.Duration, true
	return p, nil
}

// SeekKeyframe implements mediaformat.PacketSeeker. Every audio packet
// is a place to start, but the decoder's output is not right at once: the
// reader is positioned before t by the track's SeekPreRoll (80 ms) for
// Opus, one long block for Vorbis and ten frames for MP3, whose frames
// take data from the ones before, and the presentation time of the packet
// it stands at is returned. Flush the decoder, decode from there and drop
// the samples before t.
func (s *AudioPacketSource) SeekKeyframe(t time.Duration) (time.Duration, error) {
	a := s.a
	if len(a.frames) == 0 {
		return 0, fmt.Errorf("webm: track %d has no frames", a.Number)
	}
	t -= a.preroll
	s.follows = false
	i := sort.Search(len(a.frames), func(i int) bool { return a.presentation(i) > t })
	s.next = max(i-1, 0)
	return a.presentation(s.next), nil
}

func (a *AudioTrack) presentation(i int) time.Duration {
	return time.Duration(timescale.Trunc(a.pts(a.frames[i].ts), int64(a.format.SampleRate), int64(time.Second)))
}

// Length implements mediaformat.PacketSeeker.
func (s *AudioPacketSource) Length() time.Duration { return s.a.Length() }

var _ mediaformat.PacketSeeker = (*AudioPacketSource)(nil)
