//go:build linux && !android

package player

import (
	"context"
	"errors"
	"testing"

	"github.com/crychic-dev/mediacodec/internal/codec"
	mediacodec "github.com/crychic-dev/mediacodec/video"
	"golang.org/x/sys/unix"
)

// TestNativeDMABuf plays H.264 through VA-API as DMA-BUF frames: every
// picture handed out is a native frame whose file descriptors are open
// until its Release, holding the four frames the decoder lends stops
// decoding without an error, and every frame goes back to the decoder by
// the end, also one released after Close.
func TestNativeDMABuf(t *testing.T) {
	t.Setenv("MEDIACODEC_BACKENDS", "vaapi")
	args := append(videoInput("320x240"), "-t", "3", "-an",
		"-c:v", "libx264", "-preset", "veryfast", "-g", "30", "-bf", "2", "-pix_fmt", "yuv420p")
	path := fixture(t, "native.mp4", []string{"libx264"}, args...)
	dec, err := mediacodec.NewDecoder(context.Background(), mediacodec.H264, mediacodec.WithNativeOutput(mediacodec.NativeDMABuf))
	if err != nil {
		t.Skipf("no VA-API H.264 decoder: %v", err)
	}
	dec.Close()
	s := openSim(t, path, WithNativeOutput(mediacodec.NativeDMABuf), WithAudioOutput(0, 0))
	if k := s.p.Info().Video.Decoder.Native; k != mediacodec.NativeDMABuf {
		t.Skipf("the decoder %s returns %s frames", s.p.Info().Video.Decoder.Name, k)
	}
	v := s.p.vdec
	var held []*Frame
	take := func() *Frame {
		f := s.p.VideoFrame(s.clk.Now())
		if f == nil {
			return nil
		}
		d, ok := f.Native.(*mediacodec.DMABufFrame)
		if f.Kind != mediacodec.NativeDMABuf || !ok || len(d.Planes) != 2 || f.Image != nil {
			t.Fatalf("frame %s: kind %s, native %T, image %v", f.PTS, f.Kind, f.Native, f.Image != nil)
		}
		for _, pl := range d.Planes {
			if !fdOpen(pl.FD) {
				t.Fatalf("frame %s: plane FD %d is closed", f.PTS, pl.FD)
			}
		}
		return f
	}
	steps := func(n int, keep int) {
		for range n {
			s.settle()
			s.clk.advance(step)
			if f := take(); f != nil {
				held = append(held, f)
				// The GPU still reads the picture shown before.
				for keep >= 0 && len(held) > keep {
					held[0].Release()
					held = held[1:]
				}
			}
			s.held = len(held)
		}
	}
	s.settle()
	s.p.Play()
	steps(50, 2)
	if st := s.p.State(); st.Err != nil || st.Buffering {
		t.Fatalf("state while playing: %+v", st)
	}

	// Hold every frame: the decoder lends four, then waits.
	steps(30, -1)
	if len(held) != codec.NativeFramesLent {
		t.Fatalf("holding %d frames, want the %d the decoder lends", len(held), codec.NativeFramesLent)
	}
	if len(v.tokens) != 0 {
		t.Fatalf("%d frame tokens free while holding four", len(v.tokens))
	}
	if st := s.p.State(); st.Err != nil || !st.Buffering {
		t.Fatalf("state while every frame is held: %+v", st)
	}
	for _, f := range held {
		f.Release()
	}
	held = held[:0]
	steps(250, 2)
	if st := s.p.State(); !st.Ended || st.Err != nil {
		t.Fatalf("state at the end: %+v", st)
	}

	// A frame released after Close keeps its memory until then.
	last := held[len(held)-1]
	for _, f := range held[:len(held)-1] {
		f.Release()
	}
	held = nil
	if err := s.p.Close(); err != nil {
		t.Fatal(err)
	}
	fds := []int{}
	for _, pl := range last.Native.(*mediacodec.DMABufFrame).Planes {
		if !fdOpen(pl.FD) {
			t.Fatalf("FD %d of a held frame closed by Close", pl.FD)
		}
		fds = append(fds, pl.FD)
	}
	last.Release()
	for _, fd := range fds {
		if fdOpen(fd) {
			t.Fatalf("FD %d still open after Release", fd)
		}
	}
	if n := len(v.tokens); n != codec.NativeFramesLent {
		t.Fatalf("%d of %d frames came back to the decoder", n, codec.NativeFramesLent)
	}
}

func fdOpen(fd int) bool {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	return !errors.Is(err, unix.EBADF)
}
