package core

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"

	"github.com/crychic-dev/mediacodec/video"
)

// DecodeKeyframe decodes the keyframe pkt on its own with the first
// decoder of the video chain that opens, and returns its picture, its
// PTS and the decoder that made it.
func DecodeKeyframe(ctx context.Context, c video.Codec, timeScale int32, pkt video.Packet, req Request, name string) (*image.RGBA, int64, BackendInfo, error) {
	var info BackendInfo
	if w, h, ok := CodedSize(c, pkt.Data); ok {
		if err := req.CheckSize(w, h); err != nil {
			return nil, 0, info, err
		}
	}
	dec, err := video.NewDecoder(ctx, c, video.WithOutputFormat(video.RGBA), video.WithTimeScale(timeScale))
	if err != nil {
		return nil, 0, info, err
	}
	defer dec.Close()
	b := dec.Backend()
	info = BackendInfo{Name: name, Hardware: b.Hardware, Device: b.Name}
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
		if errors.Is(err, video.ErrAgain) || err == io.EOF {
			break
		}
		if err != nil {
			return nil, 0, info, err
		}
		if img == nil {
			if err = req.CheckSize(f.Width, f.Height); err == nil {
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
