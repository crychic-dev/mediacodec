//go:build android || mediacodec_typecheck

package mediaextractor

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/crychic-dev/mediacodec/internal/parse/av1"
	"github.com/crychic-dev/mediacodec/video"
	"github.com/crychic-dev/mediacodec/video/frame/internal/core"
	"github.com/crychic-dev/mediacodec/video/internal/platform/amediacodec/sys"
)

const Name = "mediaextractor"

// Backend uses Android NDK AMediaExtractor.
var Backend = core.Backend{Name: Name, Extract: Extract}

// extractorCodecs maps the MIME types of the extractor's video tracks to
// codecs.
var extractorCodecs = map[string]video.Codec{
	"video/avc":           video.H264,
	"video/hevc":          video.HEVC,
	"video/av01":          video.AV1,
	"video/x-vnd.on2.vp8": video.VP8,
	"video/x-vnd.on2.vp9": video.VP9,
}

// maxExtractorTracks bounds the tracks of a file the extractor's formats
// are read for.
const maxExtractorTracks = 64

// extractorTrack is what the extractor says about the video track.
type extractorTrack struct {
	index         int
	codec         video.Codec
	width, height int
	duration      time.Duration
	rotation      int
	// config are the codec configuration buffers: the parameter sets of
	// H.264 and HEVC with start codes, the av1C record of AV1.
	config [][]byte
}

// extractMediaExtractor demuxes with the NDK media extractor, which reads
// what Android reads, and decodes the keyframe at or before a tenth of the
// video with the mediacodec chain (MediaCodec hardware, then its software
// codecs, then Go).
func Extract(ctx context.Context, path string, req core.Request) (core.Picture, error) {
	if err := sys.LoadExtractor(); err != nil {
		return core.Picture{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return core.Picture{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return core.Picture{}, err
	}
	ex := sys.AMediaExtractor_new()
	if ex == 0 {
		return core.Picture{}, fmt.Errorf("AMediaExtractor_new failed")
	}
	defer sys.AMediaExtractor_delete(ex)
	if st := sys.AMediaExtractor_setDataSourceFd(ex, int32(f.Fd()), 0, info.Size()); st != sys.OK {
		return core.Picture{}, fmt.Errorf("the extractor cannot read the file: %s", sys.StatusString(st))
	}
	t, err := extractorVideo(ex)
	if err != nil {
		return core.Picture{}, err
	}
	if err := req.CheckSize(t.width, t.height); err != nil {
		return core.Picture{}, err
	}
	if st := sys.AMediaExtractor_selectTrack(ex, uintptr(t.index)); st != sys.OK {
		return core.Picture{}, fmt.Errorf("the extractor cannot select the video: %s", sys.StatusString(st))
	}
	sys.AMediaExtractor_seekTo(ex, core.Target(t.duration).Microseconds(), sys.SeekPreviousSync)
	size := sys.AMediaExtractor_getSampleSize(ex)
	if size <= 0 {
		return core.Picture{}, core.ErrNoVideo
	}
	// A keyframe larger than its picture in RGBA is no keyframe.
	if size > int64(t.width)*int64(t.height)*4 {
		return core.Picture{}, fmt.Errorf("a keyframe of %d bytes for a %dx%d picture", size, t.width, t.height)
	}
	data := make([]byte, size)
	n := sys.AMediaExtractor_readSampleData(ex, &data[0], uintptr(len(data)))
	if n <= 0 || n > size {
		return core.Picture{}, core.ErrNoVideo
	}
	pts := sys.AMediaExtractor_getSampleTime(ex)
	pkt := video.Packet{Data: keyframeWithConfig(t, data[:n]), PTS: pts, DTS: pts, Keyframe: true}
	img, at, dec, err := core.DecodeKeyframe(ctx, t.codec, 1_000_000, pkt, req, Name)
	if err != nil {
		return core.Picture{}, err
	}
	dec.Name = Name
	return core.Picture{Img: img, Rotation: t.rotation, Duration: t.duration, At: time.Duration(at) * time.Microsecond, Info: dec}, nil
}

// extractorVideo reads the format of the first video track the mediacodec
// chain has a codec for.
func extractorVideo(ex uintptr) (extractorTrack, error) {
	n := int(sys.AMediaExtractor_getTrackCount(ex))
	if n > maxExtractorTracks {
		return extractorTrack{}, fmt.Errorf("the file has %d tracks, more than %d", n, maxExtractorTracks)
	}
	var others []string
	for i := range n {
		format := sys.AMediaExtractor_getTrackFormat(ex, uintptr(i))
		if format == 0 {
			continue
		}
		mime := sys.FormatStringValue(format, "mime")
		c, ok := extractorCodecs[mime]
		if !ok {
			if strings.HasPrefix(mime, "video/") {
				others = append(others, mime)
			}
			sys.AMediaFormat_delete(format)
			continue
		}
		t := extractorTrack{index: i, codec: c}
		w, _ := sys.FormatInt32(format, "width")
		h, _ := sys.FormatInt32(format, "height")
		r, _ := sys.FormatInt32(format, "rotation-degrees")
		d, _ := sys.FormatInt64(format, "durationUs")
		t.width, t.height, t.rotation, t.duration = int(w), int(h), int(r), time.Duration(d)*time.Microsecond
		for _, key := range []string{"csd-0", "csd-1", "csd-2"} {
			if b := sys.FormatBuffer(format, key); b != nil {
				t.config = append(t.config, b)
			}
		}
		sys.AMediaFormat_delete(format)
		return t, nil
	}
	if others != nil {
		return extractorTrack{}, fmt.Errorf("%w: video of %s", core.ErrNoVideo, strings.Join(others, ", "))
	}
	return extractorTrack{}, core.ErrNoVideo
}

// keyframeWithConfig puts the track's configuration in front of a
// keyframe: the parameter sets for H.264 and HEVC, the sequence header of
// the av1C record for an AV1 keyframe without one.
func keyframeWithConfig(t extractorTrack, data []byte) []byte {
	var head []byte
	switch t.codec {
	case video.H264, video.HEVC:
		for _, c := range t.config {
			head = append(head, c...)
		}
	case video.AV1:
		if obus, err := av1.Split(data); err == nil {
			for _, o := range obus {
				if o.Type == av1.OBUSequenceHeader {
					return data
				}
			}
		}
		// av1C: four bytes of fields, then the configuration OBUs.
		if len(t.config) > 0 && len(t.config[0]) > 4 {
			head = t.config[0][4:]
		}
	}
	if head == nil {
		return data
	}
	return append(append(make([]byte, 0, len(head)+len(data)), head...), data...)
}
