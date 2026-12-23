package videoframe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"time"

	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/mp4"
	"github.com/crychic-dev/mediacodec/mediaformat/webm"
)

// goName is the backend that demuxes in Go and decodes with mediacodec.
const goName = "mediacodec"

// ebmlMagic starts every WebM and Matroska file.
var ebmlMagic = []byte{0x1A, 0x45, 0xDF, 0xA3}

// videoFile is the video track of a file the Go demuxers read.
type videoFile struct {
	src           mediaformat.PacketSeeker
	width, height int
	duration      time.Duration
	rotation      int
	mirror        bool
}

// openVideo demuxes the file f, WebM and Matroska by their EBML header and
// MP4 and MOV otherwise.
func openVideo(f *os.File) (videoFile, error) {
	head := make([]byte, len(ebmlMagic))
	if _, err := io.ReadFull(f, head); err != nil {
		return videoFile{}, fmt.Errorf("%w: %v", ErrNoVideo, err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return videoFile{}, err
	}
	if bytes.Equal(head, ebmlMagic) {
		d, err := webm.NewDemuxer(f)
		if err != nil {
			return videoFile{}, err
		}
		v := d.Video()
		if v == nil {
			return videoFile{}, ErrNoVideo
		}
		return videoFile{src: v.PacketSource(), width: v.Width, height: v.Height, duration: d.Duration()}, nil
	}
	d, err := mp4.NewDemuxer(f)
	if err != nil {
		return videoFile{}, err
	}
	v := d.Video()
	if v == nil {
		return videoFile{}, ErrNoVideo
	}
	vf := videoFile{src: v.PacketSource(), width: v.Width, height: v.Height, duration: d.Duration()}
	vf.rotation, vf.mirror = v.Orientation()
	return vf, nil
}

// extractGo decodes the keyframe at or before a tenth of the video, or
// the first keyframe when that one yields no picture.
func extractGo(ctx context.Context, path string, _ int) (picture, error) {
	f, err := os.Open(path)
	if err != nil {
		return picture{}, err
	}
	defer f.Close()
	v, err := openVideo(f)
	if err != nil {
		return picture{}, err
	}
	if v.width > 0 && v.height > 0 {
		if err := checkSize(v.width, v.height); err != nil {
			return picture{}, err
		}
	}
	p := picture{rotation: v.rotation, mirror: v.mirror, duration: v.duration}
	length := v.src.Length()
	if length <= 0 {
		length = v.duration
	}
	var first error
	var tried time.Duration
	for i, at := range []time.Duration{target(length), 0} {
		start, err := v.src.SeekKeyframe(at)
		if err != nil {
			return picture{}, fmt.Errorf("%w: %v", ErrNoVideo, err)
		}
		if i > 0 && start == tried {
			break
		}
		tried = start
		pkt, err := v.src.ReadPacket()
		if err != nil {
			return picture{}, err
		}
		img, pts, info, err := decodeKeyframe(ctx, v.src.Codec(), v.src.TimeScale(), pkt)
		if err == nil {
			p.img, p.info = img, info
			p.at = time.Duration(pts * int64(time.Second) / int64(v.src.TimeScale()))
			return p, nil
		}
		if first == nil {
			first = err
		}
		if ctx.Err() != nil || errors.Is(err, ErrTooLarge) || errors.Is(err, mediacodec.ErrUnsupported) {
			break
		}
	}
	return picture{}, first
}

// decodeKeyframe decodes the keyframe pkt on its own with the first
// decoder of the mediacodec chain that opens, and returns its picture, its
// PTS and the decoder that made it.
func decodeKeyframe(ctx context.Context, c mediacodec.Codec, timeScale int32, pkt mediacodec.Packet) (*image.RGBA, int64, BackendInfo, error) {
	var info BackendInfo
	if w, h, ok := codedSize(c, pkt.Data); ok {
		if err := checkSize(w, h); err != nil {
			return nil, 0, info, err
		}
	}
	dec, err := mediacodec.NewDecoder(ctx, c, mediacodec.WithOutputFormat(mediacodec.RGBA), mediacodec.WithTimeScale(timeScale))
	if err != nil {
		return nil, 0, info, err
	}
	defer dec.Close()
	b := dec.Backend()
	info = BackendInfo{Name: goName, Hardware: b.Hardware, Device: b.Name}
	if b.Device != "" {
		info.Device += ": " + b.Device
	}
	if err := dec.Send(ctx, pkt); err != nil {
		return nil, 0, info, err
	}
	if err := dec.Flush(ctx); err != nil {
		return nil, 0, info, err
	}
	var img *image.RGBA
	var pts int64
	for {
		f, err := dec.Receive(ctx)
		if errors.Is(err, mediacodec.ErrAgain) || err == io.EOF {
			break
		}
		if err != nil {
			return nil, 0, info, err
		}
		if img == nil {
			if err = checkSize(f.Width, f.Height); err == nil {
				img, err = f.RGBAImage()
				pts = f.PTS
			}
		}
		f.Release()
		if err != nil {
			return nil, 0, info, err
		}
	}
	if img == nil {
		return nil, 0, info, fmt.Errorf("%w: the %s decoder %s returned no picture for the keyframe", ErrNoVideo, c, b.Name)
	}
	return img, pts, info, nil
}
