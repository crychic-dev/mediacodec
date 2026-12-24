package player

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"

	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/adts"
	"github.com/crychic-dev/mediacodec/mediaformat/flac"
	"github.com/crychic-dev/mediacodec/mediaformat/mp3"
	"github.com/crychic-dev/mediacodec/mediaformat/mp4"
	"github.com/crychic-dev/mediacodec/mediaformat/ogg"
	"github.com/crychic-dev/mediacodec/mediaformat/wav"
	"github.com/crychic-dev/mediacodec/mediaformat/webm"
)

// audioSource is an audio track: its packets and the format a decoder
// needs.
type audioSource interface {
	mediaformat.PacketSeeker
	Format() mediaformat.AudioFormat
}

// media is an opened file with its first video and audio track.
type media struct {
	container string
	duration  time.Duration
	video     mediaformat.PacketSeeker
	videoInfo VideoInfo
	videoCSD  [][]byte
	audio     audioSource
}

// container is a file format the player reads.
type container struct {
	name  string
	mimes []string
	// sniff reports whether the first bytes of a file are this format's.
	sniff func(head []byte) bool
	open  func(r io.ReaderAt, size int64) (*media, error)
}

// containers are tried in this order. A demuxer added to mediaformat
// joins the player with one entry here; the codecs need nothing, as
// audiocodec and mediacodec decide what they decode.
var containers = []container{
	{name: "webm", mimes: []string{"video/webm", "audio/webm", "video/x-matroska", "audio/x-matroska"}, sniff: sniffWebM, open: openWebM},
	{name: "mp4", mimes: []string{"video/mp4", "audio/mp4", "audio/x-m4a", "audio/m4a", "video/quicktime"}, sniff: sniffMP4, open: openMP4},
	{name: "ogg", mimes: []string{"audio/ogg", "application/ogg", "audio/opus"}, sniff: sniffOgg, open: openOgg},
	{name: "flac", mimes: []string{"audio/flac", "audio/x-flac"}, sniff: sniffFLAC, open: openFLAC},
	{name: "wav", mimes: []string{"audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave"}, sniff: sniffWAV, open: openWAV},
	// ADTS goes before MP3: both may start with an ID3 tag, and the ADTS
	// reader checks the header behind it strictly.
	{name: "adts", mimes: []string{"audio/aac", "audio/aacp", "audio/x-aac"}, sniff: sniffADTS, open: openADTS},
	{name: "mp3", mimes: []string{"audio/mpeg", "audio/mp3", "audio/x-mp3"}, sniff: sniffMP3, open: openMP3},
}

// sniffLen is how much of a file the sniffers look at.
const sniffLen = 16

// openMedia opens r with the containers whose signature its first bytes
// carry, then with those of the MIME type.
func openMedia(r io.ReaderAt, size int64, mimeType string) (*media, error) {
	head := make([]byte, min(max(size, 0), sniffLen))
	if n, err := r.ReadAt(head, 0); err != nil && !(errors.Is(err, io.EOF) && n == len(head)) {
		return nil, fmt.Errorf("player: read the file header: %w", err)
	}
	var candidates []container
	for _, c := range containers {
		if c.sniff(head) {
			candidates = append(candidates, c)
		}
	}
	if base, _, err := mime.ParseMediaType(mimeType); err == nil {
		for _, c := range containers {
			for _, t := range c.mimes {
				if strings.EqualFold(t, base) && !hasContainer(candidates, c.name) {
					candidates = append(candidates, c)
				}
			}
		}
	}
	var errs []error
	for _, c := range candidates {
		m, err := c.open(r, size)
		if err == nil {
			m.container = c.name
			return m, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
	}
	if len(errs) == 0 {
		return nil, ErrUnknownFormat
	}
	return nil, fmt.Errorf("%w: %w", ErrUnknownFormat, errors.Join(errs...))
}

func hasContainer(list []container, name string) bool {
	for _, c := range list {
		if c.name == name {
			return true
		}
	}
	return false
}

var ebmlMagic = []byte{0x1A, 0x45, 0xDF, 0xA3}

func sniffWebM(head []byte) bool { return bytes.HasPrefix(head, ebmlMagic) }

func sniffOgg(head []byte) bool { return bytes.HasPrefix(head, []byte("OggS")) }

// sniffMP4 looks for the type of an ISO BMFF top-level box at offset 4.
func sniffMP4(head []byte) bool {
	if len(head) < 8 {
		return false
	}
	switch string(head[4:8]) {
	case "ftyp", "moov", "mdat", "free", "skip", "wide":
		return true
	}
	return false
}

// sniffADTS matches an ADTS sync word with layer 0, or an ID3v2 tag, which
// adts.NewReader skips.
func sniffADTS(head []byte) bool {
	if len(head) >= 2 && head[0] == 0xFF && head[1]&0xF6 == 0xF0 {
		return true
	}
	return bytes.HasPrefix(head, []byte("ID3"))
}

func sniffFLAC(head []byte) bool { return bytes.HasPrefix(head, []byte("fLaC")) }

func sniffWAV(head []byte) bool {
	return len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WAVE"
}

// sniffMP3 matches an MPEG audio Layer III frame header or an ID3v2 tag.
func sniffMP3(head []byte) bool {
	if len(head) >= 2 && head[0] == 0xFF && head[1]&0xE6 == 0xE2 {
		return true
	}
	return bytes.HasPrefix(head, []byte("ID3"))
}

func openFLAC(r io.ReaderAt, size int64) (*media, error) {
	f, err := flac.NewReader(io.NewSectionReader(r, 0, size))
	if err != nil {
		return nil, err
	}
	return &media{duration: f.Length(), audio: f}, nil
}

func openWAV(r io.ReaderAt, size int64) (*media, error) {
	w, err := wav.NewReader(io.NewSectionReader(r, 0, size))
	if err != nil {
		return nil, err
	}
	return &media{duration: w.Length(), audio: w}, nil
}

func openMP3(r io.ReaderAt, size int64) (*media, error) {
	m, err := mp3.NewReader(io.NewSectionReader(r, 0, size))
	if err != nil {
		return nil, err
	}
	return &media{duration: m.Length(), audio: m}, nil
}

func openWebM(r io.ReaderAt, size int64) (*media, error) {
	d, err := webm.NewDemuxer(io.NewSectionReader(r, 0, size))
	if err != nil {
		return nil, err
	}
	m := &media{duration: d.Duration()}
	if v := d.Video(); v != nil {
		m.video = v.PacketSource()
		m.videoInfo = VideoInfo{Codec: v.Codec, Width: v.Width, Height: v.Height}
		ps := v.ParamSets()
		if len(ps) == 0 && (v.Codec == mediaformat.H264 || v.Codec == mediaformat.HEVC) && v.FrameCount() > 0 {
			if pkt, err := v.Packet(0); err == nil {
				ps = extractParamSets(v.Codec, pkt.Data)
			}
		}
		m.videoCSD = buildVideoCSD(v.Codec, ps)
	}
	if a := d.Audio(); a != nil {
		m.audio = a.PacketSource()
	}
	return m, nil
}

func openMP4(r io.ReaderAt, size int64) (*media, error) {
	d, err := mp4.NewDemuxer(io.NewSectionReader(r, 0, size))
	if err != nil {
		return nil, err
	}
	m := &media{duration: d.Duration()}
	if v := d.Video(); v != nil {
		m.video = v.PacketSource()
		m.videoInfo = VideoInfo{Codec: v.Codec, Width: v.Width, Height: v.Height}
		m.videoInfo.Rotation, m.videoInfo.Mirror = v.Orientation()
		ps := v.ParamSets()
		if len(ps) == 0 && (v.Codec == mediaformat.H264 || v.Codec == mediaformat.HEVC) && v.SampleCount() > 0 {
			if au, err := v.AccessUnit(0); err == nil {
				ps = extractParamSets(v.Codec, au.Data)
			}
		}
		m.videoCSD = buildVideoCSD(v.Codec, ps)
	}
	if a := d.Audio(); a != nil {
		m.audio = a.PacketSource()
	}
	return m, nil
}

func openOgg(r io.ReaderAt, size int64) (*media, error) {
	o, err := ogg.NewReader(io.NewSectionReader(r, 0, size))
	if err != nil {
		return nil, err
	}
	return &media{duration: o.Length(), audio: o}, nil
}

func openADTS(r io.ReaderAt, size int64) (*media, error) {
	open := func() (*adts.Reader, error) { return adts.NewReader(io.NewSectionReader(r, 0, size)) }
	a, err := open()
	if err != nil {
		return nil, err
	}
	return &media{audio: &rewinder{r: a, reopen: open}}, nil
}

// rewinder makes an ADTS stream, which can only be read forward, seekable:
// it reads the stream again from the start and skips the packets before
// the target.
type rewinder struct {
	r       *adts.Reader
	reopen  func() (*adts.Reader, error)
	pending []mediaformat.Packet
}

func (s *rewinder) Format() mediaformat.AudioFormat { return s.r.Format() }
func (s *rewinder) Codec() mediaformat.Codec        { return s.r.Codec() }
func (s *rewinder) TimeScale() int32                { return s.r.TimeScale() }

// Length is unknown: ADTS has no index.
func (s *rewinder) Length() time.Duration { return 0 }

func (s *rewinder) ReadPacket() (mediaformat.Packet, error) {
	if len(s.pending) > 0 {
		p := s.pending[0]
		s.pending = s.pending[1:]
		return p, nil
	}
	return s.r.ReadPacket()
}

// SeekKeyframe stops one packet before the one that holds t, as an AAC
// decoder needs a packet to run in.
func (s *rewinder) SeekKeyframe(t time.Duration) (time.Duration, error) {
	r, err := s.reopen()
	if err != nil {
		return 0, err
	}
	s.r, s.pending = r, nil
	scale := int64(r.TimeScale())
	var prev *mediaformat.Packet
	for {
		p, err := r.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
		if toDuration(p.PTS+p.Duration, scale) > t {
			if prev != nil {
				s.pending = append(s.pending, *prev)
			}
			s.pending = append(s.pending, p)
			return toDuration(s.pending[0].PTS, scale), nil
		}
		prev = &p
	}
	if prev == nil {
		return 0, nil
	}
	s.pending = append(s.pending, *prev)
	return toDuration(prev.PTS, scale), nil
}

// toDuration converts ts units of 1/scale seconds into a duration without
// overflowing for long streams.
func toDuration(ts, scale int64) time.Duration {
	if scale <= 0 {
		return 0
	}
	sec := int64(time.Second)
	return time.Duration(ts/scale*sec + ts%scale*sec/scale)
}

// fromDuration converts d into units of 1/scale seconds.
func fromDuration(d time.Duration, scale int64) int64 {
	sec := int64(time.Second)
	return int64(d)/sec*scale + int64(d)%sec*scale/sec
}
