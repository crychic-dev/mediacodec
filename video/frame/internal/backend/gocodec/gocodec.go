package gocodec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/crychic-dev/mediacodec/container"
	"github.com/crychic-dev/mediacodec/container/mp4"
	"github.com/crychic-dev/mediacodec/container/webm"
	"github.com/crychic-dev/mediacodec/video"
	"github.com/crychic-dev/mediacodec/video/frame/internal/core"
)

// goName is the backend that demuxes in Go and decodes with mediacodec.
const Name = "mediacodec"

// Backend demuxes in Go and decodes with video.
var Backend = core.Backend{Name: Name, Extract: Extract}

// ebmlMagic starts every WebM and Matroska file.
var ebmlMagic = []byte{0x1A, 0x45, 0xDF, 0xA3}

// videoFile is the video track of a file the Go demuxers read.
type VideoFile struct {
	Src           container.PacketSeeker
	width, height int
	duration      time.Duration
	rotation      int
	mirror        bool
}

// openVideo demuxes the file f, WebM and Matroska by their EBML header and
// MP4 and MOV otherwise.
func OpenVideo(f *os.File) (VideoFile, error) {
	head := make([]byte, len(ebmlMagic))
	if _, err := io.ReadFull(f, head); err != nil {
		return VideoFile{}, fmt.Errorf("%w: %v", core.ErrNoVideo, err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return VideoFile{}, err
	}
	if bytes.Equal(head, ebmlMagic) {
		d, err := webm.NewDemuxer(f)
		if err != nil {
			return VideoFile{}, err
		}
		v := d.Video()
		if v == nil {
			return VideoFile{}, core.ErrNoVideo
		}
		return VideoFile{Src: v.PacketSource(), width: v.Width, height: v.Height, duration: d.Duration()}, nil
	}
	d, err := mp4.NewDemuxer(f)
	if err != nil {
		return VideoFile{}, err
	}
	v := d.Video()
	if v == nil {
		return VideoFile{}, core.ErrNoVideo
	}
	vf := VideoFile{Src: v.PacketSource(), width: v.Width, height: v.Height, duration: d.Duration()}
	vf.rotation, vf.mirror = v.Orientation()
	return vf, nil
}

// extractGo decodes the keyframe at or before a tenth of the video, or
// the first keyframe when that one yields no picture.
func Extract(ctx context.Context, path string, req core.Request) (core.Picture, error) {
	f, err := os.Open(path)
	if err != nil {
		return core.Picture{}, err
	}
	defer f.Close()
	v, err := OpenVideo(f)
	if err != nil {
		return core.Picture{}, err
	}
	if v.width > 0 && v.height > 0 {
		if err := req.CheckSize(v.width, v.height); err != nil {
			return core.Picture{}, err
		}
	}
	p := core.Picture{Rotation: v.rotation, Mirror: v.mirror, Duration: v.duration}
	length := v.Src.Length()
	if length <= 0 {
		length = v.duration
	}
	var first error
	var tried time.Duration
	for i, at := range []time.Duration{core.Target(length), 0} {
		start, err := v.Src.SeekKeyframe(at)
		if err != nil {
			return core.Picture{}, fmt.Errorf("%w: %v", core.ErrNoVideo, err)
		}
		if i > 0 && start == tried {
			break
		}
		tried = start
		pkt, err := v.Src.ReadPacket()
		if err != nil {
			return core.Picture{}, err
		}
		img, pts, info, err := core.DecodeKeyframe(ctx, v.Src.Codec(), v.Src.TimeScale(), pkt, req, Name)
		if err == nil {
			p.Img, p.Info = img, info
			p.At = time.Duration(pts * int64(time.Second) / int64(v.Src.TimeScale()))
			return p, nil
		}
		if first == nil {
			first = err
		}
		if ctx.Err() != nil || errors.Is(err, core.ErrTooLarge) || errors.Is(err, video.ErrUnsupported) {
			break
		}
	}
	return core.Picture{}, first
}
