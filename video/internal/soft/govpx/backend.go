// Package govpx decodes and encodes VP8 and VP9 in Go with
// github.com/thesyncim/govpx, a port of libvpx. It runs everywhere the
// module builds, CGO_ENABLED=0 and the browser included, and is the last
// resort of the selection: NewDecoder and NewEncoder reach it after every
// platform backend.
//
// Frames are NV12 in both directions; the public API converts RGBA and
// BGRA in front of and behind it. Decoded frames come out in display
// order, one per packet that shows a picture.
package govpx

import (
	"context"
	"fmt"
	"runtime"

	"github.com/crychic-dev/mediacodec/internal/codec"
)

// Name is the backend identifier reported in Capability.Backend.
const Name = "govpx"

// maxSize bounds the picture size of both directions, as the hardware
// decoders bound theirs.
const maxSize = 8192

// maxPending bounds the frames and packets held for Receive; Send reports
// ErrAgain beyond it.
const maxPending = 16

// Backend is the govpx backend.
type Backend struct{}

// Name implements codec.Backend.
func (Backend) Name() string { return Name }

// Probe implements codec.Backend.
func (Backend) Probe(ctx context.Context) ([]codec.Capability, error) {
	var caps []codec.Capability
	for _, c := range []codec.Codec{codec.VP8, codec.VP9} {
		for _, dir := range []codec.Direction{codec.Decode, codec.Encode} {
			caps = append(caps, codec.Capability{Backend: Name, Codec: c, Direction: dir, MaxWidth: maxSize, MaxHeight: maxSize})
		}
	}
	return caps, ctx.Err()
}

func unsupported(c codec.Codec, dir codec.Direction, reason string) error {
	return &codec.UnsupportedError{Backend: Name, Codec: c, Direction: dir, Reason: reason}
}

// threads is the worker count handed to govpx.
func threads() int { return min(runtime.GOMAXPROCS(0), 8) }

// realtimeThreads is the thread count for a real-time encoder of c for a
// width x height picture. For VP8 it is libwebrtc's (NumberOfThreads in
// libvpx_vp8_encoder.cc, m125): past it, threads add CPU time faster than
// they take latency off a frame. VP9 gets 0, for govpx to match its
// threads to the column tiles as libwebrtc does.
func realtimeThreads(c codec.Codec, width, height int) int {
	if c == codec.VP9 {
		return 0
	}
	cpus, px := runtime.GOMAXPROCS(0), width*height
	switch {
	case px >= 1920*1080 && cpus > 8:
		return 8
	case px > 640*480 && cpus >= 6:
		return 3
	case px > 640*480 && cpus >= 3:
		return 2
	}
	return 1
}

// info is what Backend reports for every decoder and encoder.
var info = codec.BackendInfo{Name: Name}

// checkSize reports a picture size the backend does not take.
func checkSize(c codec.Codec, dir codec.Direction, width, height int) error {
	if width > maxSize || height > maxSize {
		return unsupported(c, dir, fmt.Sprintf("%dx%d is larger than %dx%d", width, height, maxSize, maxSize))
	}
	return nil
}
