// Package mediaformat holds what the container packages below it share:
// codec names, packets, the description of an audio stream and the
// interfaces packet sources and sinks implement.
//
// The package splits and assembles media files and nothing else. It needs
// no codec and no native library: the subpackages read and write
// MP4/M4A (mp4), WebM/Matroska (webm), Ogg Opus (ogg), ADTS (adts) and
// IVF (ivf), read MP3 (mp3), FLAC (flac), Ogg Vorbis and Ogg FLAC (ogg)
// and WAV (wav), convert H.264/HEVC between Annex-B and MP4 framing
// (annexb) and read and write the AAC AudioSpecificConfig and esds (aac),
// the OpusHead (opus) and the Vorbis headers (vorbis). Packets come from and go to whatever codec the caller
// uses: github.com/crychic-dev/mediacodec for video and
// github.com/crychic-dev/mediacodec/audiocodec for sound share these
// types (the mediacodec types are aliases of them, and audiocodec's
// Packet and Format convert to and from Packet and AudioFormat).
package mediaformat

import (
	"errors"
	"io"
	"time"
)

// Codec names a compressed format. It is a plain string so that the
// codec name a container reports can be handed to any codec library.
type Codec = string

const (
	// H264 is H.264/AVC. Packets hold Annex-B access units.
	H264 Codec = "h264"
	// HEVC is H.265/HEVC. Packets hold Annex-B access units.
	HEVC Codec = "hevc"
	// AV1 is AV1. Packets hold temporal units in the low-overhead format.
	AV1 Codec = "av1"
	// VP8 is VP8 (RFC 6386). A packet holds one frame.
	VP8 Codec = "vp8"
	// VP9 is VP9. A packet holds one frame or one superframe.
	VP9 Codec = "vp9"
	// AAC is MPEG-4 AAC. A packet holds one raw access unit (no ADTS
	// header); see AudioFormat.Config.
	AAC Codec = "aac"
	// Opus is the Opus codec (RFC 6716). A packet holds one Opus packet.
	Opus Codec = "opus"
	// MP3 is MPEG-1, MPEG-2 or MPEG-2.5 Audio Layer III. A packet holds
	// one frame, header included. Its main data may begin in the frames
	// before it (the bit reservoir).
	MP3 Codec = "mp3"
	// FLAC is the Free Lossless Audio Codec. A packet holds one frame,
	// header included; see AudioFormat.Config.
	FLAC Codec = "flac"
	// Vorbis is Vorbis I. A packet holds one audio packet; see
	// AudioFormat.Config.
	Vorbis Codec = "vorbis"
	// PCMU8, PCMS16LE, PCMS24LE, PCMS32LE and PCMF32LE are uncompressed
	// samples: unsigned 8-bit, signed little-endian 16, 24 (three bytes)
	// and 32-bit integers, and little-endian 32-bit floats with full scale
	// at -1 and 1. A packet holds whole interleaved sample frames in WAV
	// channel order.
	PCMU8    Codec = "pcm_u8"
	PCMS16LE Codec = "pcm_s16le"
	PCMS24LE Codec = "pcm_s24le"
	PCMS32LE Codec = "pcm_s32le"
	PCMF32LE Codec = "pcm_f32le"
)

// IsAudio reports whether c is an audio format.
func IsAudio(c Codec) bool {
	switch c {
	case AAC, Opus, MP3, FLAC, Vorbis:
		return true
	}
	return PCMSampleSize(c) > 0
}

// PCMSampleSize is the size in bytes of one sample of one channel of a
// PCM codec, and 0 for any other codec.
func PCMSampleSize(c Codec) int {
	switch c {
	case PCMU8:
		return 1
	case PCMS16LE:
		return 2
	case PCMS24LE:
		return 3
	case PCMS32LE, PCMF32LE:
		return 4
	}
	return 0
}

// Packet is one compressed access unit with its timing. Times are in the
// time scale of the stream (PacketReader.TimeScale).
//
// audiocodec.Packet has the same fields, so the two convert into each
// other with a plain conversion: audiocodec.Packet(p).
type Packet struct {
	Data []byte
	// PTS is the presentation timestamp.
	PTS int64
	// DTS is the decode timestamp. It equals PTS unless the stream
	// reorders pictures (B-frames).
	DTS int64
	// Keyframe reports whether the access unit is a random access point.
	// Every audio packet is one.
	Keyframe bool
	// Duration is the presentation duration, or 0 when it is not known.
	// Audio packets carry it (the last packet of a stream is shorter than
	// the others by the padding it carries).
	Duration int64
}

// AudioFormat describes a compressed audio stream: what a decoder has to
// know before the first packet, and what an encoder produces. A container
// track reports one and a muxer takes one.
//
// audiocodec.Format has the same fields, so the two convert into each
// other with a plain conversion: audiocodec.Format(f).
type AudioFormat struct {
	Codec Codec
	// SampleRate is the rate of the decoded samples in Hz. Opus always
	// decodes to 48000 whatever the rate of the original recording.
	SampleRate int
	// Channels is the number of channels of the decoded samples.
	Channels int
	// Config is the codec configuration record. For AAC it is the
	// AudioSpecificConfig (the payload of an MP4 esds box, see package
	// aac); when it is empty AAC-LC at SampleRate and Channels is meant.
	// For Opus it is the identification header ("OpusHead", RFC 7845
	// section 5.1, see package opus) and optional. For FLAC it is "fLaC"
	// followed by the STREAMINFO metadata block with its header, as in
	// Matroska's CodecPrivate (see package flac). For Vorbis it is the
	// identification, comment and setup headers in Xiph lacing, as in
	// Matroska's CodecPrivate (see package vorbis). MP3 and PCM have none.
	Config []byte
	// FrameSamples is the number of samples per channel one packet
	// decodes to (1024 for AAC-LC, 960 for 20 ms of Opus, 1152 for MPEG-1
	// Layer III), or 0 when it is not known or varies.
	FrameSamples int
	// Delay is the number of samples at the start of the decoded stream
	// that are not part of the recording: the priming of an AAC encoder,
	// the pre-skip of Opus, the encoder and decoder delay of MP3 that a
	// LAME tag records. Packet timestamps account for it (the first
	// packet of a stream that starts at 0 has PTS -Delay), so a player
	// drops what lies before the start of the presentation and a muxer
	// records Delay in the track's edit list.
	Delay int
}

var (
	// ErrInvalidData is matched by errors.Is for input that is not a
	// usable file or bitstream.
	ErrInvalidData = errors.New("invalid data")
	// ErrUnsupported is matched by errors.Is for a codec or feature a
	// package does not handle.
	ErrUnsupported = errors.New("unsupported")
)

// PacketWriter receives packets in decode order: a file, a segmenter, a
// network track.
type PacketWriter interface {
	WritePacket(p Packet) error
}

// PacketWriteCloser is a PacketWriter that is finished with Close (the
// sample tables of a file are written).
type PacketWriteCloser interface {
	PacketWriter
	io.Closer
}

// PacketWriterFunc adapts a function to a PacketWriteCloser whose Close
// does nothing.
type PacketWriterFunc func(p Packet) error

// WritePacket calls f.
func (f PacketWriterFunc) WritePacket(p Packet) error { return f(p) }

// Close does nothing.
func (f PacketWriterFunc) Close() error { return nil }

// PacketReader hands out the access units of a stream in decode order: a
// demuxed video or audio track, a raw elementary stream.
type PacketReader interface {
	// Codec of the stream.
	Codec() Codec
	// TimeScale is the number of units per second of the packets' PTS and
	// DTS.
	TimeScale() int32
	// ReadPacket returns the next access unit, whose PTS counts from the
	// start of the presentation. It returns io.EOF at the end of the
	// stream.
	ReadPacket() (Packet, error)
}

// PacketSeeker is a PacketReader that can be repositioned, which is what
// seeking and looping need.
type PacketSeeker interface {
	PacketReader
	// SeekKeyframe repositions the reader at the last keyframe whose
	// presentation time is not after t (at the first keyframe when t lies
	// before it) and returns that keyframe's presentation time. The next
	// ReadPacket returns the keyframe.
	SeekKeyframe(t time.Duration) (time.Duration, error)
	// Length returns the stream duration, or 0 when it is not known.
	Length() time.Duration
}
