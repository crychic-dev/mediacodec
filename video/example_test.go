package video_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/crychic-dev/mediacodec/container/mp4"
	"github.com/crychic-dev/mediacodec/video"
)

// Decode the video track of an MP4 file.
func ExampleNewDecodeReader() {
	ctx := context.Background()
	d, err := mp4.Open("in.mp4")
	if err != nil {
		log.Fatal(err)
	}
	defer d.Close()
	src := d.Video().PacketSource()
	dec, err := video.NewDecoder(ctx, src.Codec(), video.WithTimeScale(src.TimeScale()))
	if err != nil {
		log.Fatal(err) // matches mediacodec.ErrUnsupported when no backend opens
	}
	defer dec.Close()
	frames := video.NewDecodeReader(dec, src)
	for {
		f, err := frames.ReadFrame(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(f.PTS, f.Width, f.Height, dec.Backend().Name) // f.Planes holds NV12
		f.Release()
	}
}

// Encode NV12 frames to H.264 and lower the bitrate halfway.
func ExampleNewEncoder() {
	ctx := context.Background()
	const w, h, fps = 1280, 720, 30
	enc, err := video.NewEncoder(ctx, video.H264, w, h,
		video.WithFrameRate(fps),
		video.WithBitrate(4_000_000),
		video.WithKeyframeInterval(2*fps))
	if err != nil {
		log.Fatal(err)
	}
	defer enc.Close()
	out, err := os.Create("out.h264")
	if err != nil {
		log.Fatal(err)
	}
	defer out.Close()
	receive := func() {
		for {
			p, err := enc.Receive(ctx)
			if errors.Is(err, video.ErrAgain) || err == io.EOF {
				return
			}
			if err != nil {
				log.Fatal(err)
			}
			out.Write(p.Data) // one Annex-B access unit
		}
	}
	nv12 := make([]byte, video.NV12.FrameSize(w, h))
	for i := range 10 * fps {
		if i == 5*fps {
			if err := enc.SetBitrate(1_000_000); err != nil {
				log.Fatal(err)
			}
		}
		f := &video.Frame{
			Width: w, Height: h, Format: video.NV12,
			Planes:  [][]byte{nv12[:w*h], nv12[w*h:]},
			Strides: []int{w, w},
			PTS:     int64(i) * int64(video.DefaultTimeScale) / fps,
		}
		if err := enc.Send(ctx, f); err != nil {
			log.Fatal(err)
		}
		receive()
	}
	if err := enc.Flush(ctx); err != nil {
		log.Fatal(err)
	}
	receive()
}
