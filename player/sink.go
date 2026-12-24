package player

import (
	"context"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/annexb"
)

// VideoSinkConfig describes the compressed video stream passed to a VideoSink.
//
// Packet framing for SubmitPacket:
//   - mediacodec.H264 and mediacodec.HEVC: Annex-B byte stream with 4-byte
//     start codes (0x00000001), with parameter sets prepended to keyframes.
//   - mediacodec.VP8, mediacodec.VP9, and mediacodec.AV1: raw compressed
//     frame payloads (or temporal units for AV1).
type VideoSinkConfig struct {
	Codec  mediacodec.Codec
	Width  int
	Height int
	// CSD holds codec-specific data buffers: Annex-B SPS in CSD[0] and PPS in
	// CSD[1] for H.264, Annex-B VPS+SPS+PPS in CSD[0] for HEVC, and nil for
	// VP8, VP9, and AV1.
	CSD [][]byte
}

// VideoSink consumes demuxed compressed video packets directly and renders
// them to an external surface driven by the player's master clock.
//
// Methods may be called from different goroutines (SubmitPacket and Flush from
// the video goroutine, Present from VideoFrame, Close from Player.Close), so
// implementations must be safe for concurrent use.
type VideoSink interface {
	// Configure prepares the sink for the video track. Returning an error
	// causes Open to fall back to the local mediacodec decoder.
	Configure(ctx context.Context, cfg VideoSinkConfig) error
	// SubmitPacket delivers one compressed packet in decode order. It may
	// block for backpressure and must unblock promptly when ctx is cancelled
	// on seek or Close.
	SubmitPacket(ctx context.Context, data []byte, pts time.Duration, keyframe bool) error
	// Present advances the sink's presentation clock to mediaTime.
	Present(mediaTime time.Duration) error
	// Flush drops queued input and output buffers on seek.
	Flush() error
	// Close releases the sink's decoder resources. When the sink is active,
	// Player.Close calls Close after the video goroutine exits; Close should
	// be idempotent.
	Close() error
}

// videoSinkRunner feeds demuxed compressed packets from src to an external
// VideoSink on its own goroutine.
type videoSinkRunner struct {
	src   mediaformat.PacketSeeker
	sink  VideoSink
	scale int64
	seek  *seekRequest
	fail  func(error)

	mu          sync.Mutex
	epoch       uint64
	epochCancel context.CancelFunc
	submitted   bool
	maxPTS      time.Duration
	eof         *eofMark
	frameDur    time.Duration
	stalled     bool
}

func newVideoSinkRunner(src mediaformat.PacketSeeker, sink VideoSink, fail func(error)) *videoSinkRunner {
	return &videoSinkRunner{
		src:   src,
		sink:  sink,
		scale: int64(src.TimeScale()),
		seek:  newSeekRequest(),
		fail:  fail,
		epoch: 1,
	}
}

func (v *videoSinkRunner) onSeek(t time.Duration, epoch uint64) {
	v.mu.Lock()
	v.epoch = epoch
	v.submitted = false
	v.maxPTS = 0
	v.eof = nil
	if v.epochCancel != nil {
		v.epochCancel()
		v.epochCancel = nil
	}
	v.mu.Unlock()
	v.seek.request(t, epoch)
}

func (v *videoSinkRunner) state(epoch uint64) (submitted bool, maxPTS time.Duration, eof *eofMark, stalled bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.epoch != epoch {
		return false, 0, nil, false
	}
	return v.submitted, v.maxPTS, v.eof, v.stalled
}

func (v *videoSinkRunner) frameDuration() time.Duration {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.frameDur
}

func (v *videoSinkRunner) newEpochCtx(ctx context.Context, epoch uint64) (context.Context, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.epochCancel != nil {
		v.epochCancel()
		v.epochCancel = nil
	}
	if v.epoch != epoch {
		return nil, false
	}
	ectx, cancel := context.WithCancel(ctx)
	v.epochCancel = cancel
	return ectx, true
}

func (v *videoSinkRunner) clearEpochCtx() {
	v.mu.Lock()
	if v.epochCancel != nil {
		v.epochCancel()
		v.epochCancel = nil
	}
	v.mu.Unlock()
}

func (v *videoSinkRunner) setStalled(s bool) {
	v.mu.Lock()
	v.stalled = s
	v.mu.Unlock()
}

func (v *videoSinkRunner) recordPacket(epoch uint64, pts, frameDur time.Duration) {
	v.mu.Lock()
	if v.epoch == epoch {
		if !v.submitted || pts > v.maxPTS {
			v.maxPTS = pts
		}
		v.submitted = true
		if frameDur > 0 && (v.frameDur == 0 || frameDur < v.frameDur) {
			v.frameDur = frameDur
		}
	}
	v.mu.Unlock()
}

func (v *videoSinkRunner) setEOF(m *eofMark) {
	v.mu.Lock()
	if v.epoch == m.epoch {
		v.eof = m
	}
	v.mu.Unlock()
}

func (v *videoSinkRunner) run(ctx context.Context) {
	defer v.clearEpochCtx()

	var (
		epoch   uint64 = 1
		ectx    context.Context
		ended   bool
		hasLast bool
		lastPTS time.Duration
		prevPTS time.Duration
		hasPrev bool
	)

	if c, ok := v.newEpochCtx(ctx, epoch); ok {
		ectx = c
	}

	for {
		if t, e, pending := v.seek.take(); pending {
			ended, hasLast, lastPTS, hasPrev = false, false, 0, false
			epoch = e
			c, ok := v.newEpochCtx(ctx, epoch)
			if !ok {
				continue
			}
			ectx = c
			if err := v.sink.Flush(); err != nil {
				if ctx.Err() != nil {
					return
				}
				if v.seek.waiting() || ectx.Err() != nil {
					continue
				}
				v.fail(err)
				ended = true
				continue
			}
			if _, err := v.src.SeekKeyframe(t); err != nil {
				if ctx.Err() != nil {
					return
				}
				v.fail(err)
				ended = true
				continue
			}
			continue
		}
		if ectx == nil || ended {
			select {
			case <-v.seek.wake:
			case <-ctx.Done():
				return
			}
			continue
		}

		v.setStalled(true)
		pkt, err := v.src.ReadPacket()
		v.setStalled(false)

		if ctx.Err() != nil {
			return
		}
		if v.seek.waiting() || ectx.Err() != nil {
			continue
		}
		if err == io.EOF {
			ended = true
			end := time.Duration(0)
			if hasLast {
				end = max(lastPTS, 0) + v.frameDuration()
			}
			v.setEOF(&eofMark{epoch: epoch, end: end})
			continue
		}
		if err != nil {
			v.fail(err)
			ended = true
			continue
		}

		pts := toDuration(pkt.PTS, v.scale)
		if err := v.sink.SubmitPacket(ectx, pkt.Data, pts, pkt.Keyframe); err != nil {
			if ctx.Err() != nil {
				return
			}
			if v.seek.waiting() || ectx.Err() != nil {
				continue
			}
			v.fail(err)
			ended = true
			continue
		}

		var fd time.Duration
		if pkt.Duration > 0 {
			fd = toDuration(pkt.Duration, v.scale)
		} else if hasPrev {
			if d := (pts - prevPTS).Abs(); d > 0 {
				fd = d
			}
		}
		prevPTS, hasPrev = pts, true
		if !hasLast || pts > lastPTS {
			lastPTS, hasLast = pts, true
		}
		v.recordPacket(epoch, pts, fd)
	}
}

func (v *videoSinkRunner) close() error {
	return v.sink.Close()
}

func extractParamSets(c mediaformat.Codec, annexB []byte) [][]byte {
	var out [][]byte
	for _, nal := range annexb.Split(annexB) {
		if annexb.IsParameterSet(c, annexb.NALUnitType(c, nal)) {
			out = append(out, slices.Clone(nal))
		}
	}
	return out
}

// buildVideoCSD formats raw parameter-set NAL units (without start codes) into
// Annex-B CSD buffers: [SPS, PPS] for H.264 and [VPS+SPS+PPS] for HEVC.
func buildVideoCSD(c mediaformat.Codec, paramSets [][]byte) [][]byte {
	switch c {
	case mediaformat.H264:
		var sps, pps []byte
		for _, nal := range paramSets {
			switch annexb.NALUnitType(c, nal) {
			case annexb.H264NALSPS:
				sps = annexb.AppendUnit(sps, nal)
			case annexb.H264NALPPS:
				pps = annexb.AppendUnit(pps, nal)
			}
		}
		var csd [][]byte
		if len(sps) > 0 {
			csd = append(csd, sps)
		}
		if len(pps) > 0 {
			csd = append(csd, pps)
		}
		return csd
	case mediaformat.HEVC:
		var vps, sps, pps []byte
		for _, nal := range paramSets {
			switch annexb.NALUnitType(c, nal) {
			case annexb.HEVCNALVPS:
				vps = annexb.AppendUnit(vps, nal)
			case annexb.HEVCNALSPS:
				sps = annexb.AppendUnit(sps, nal)
			case annexb.HEVCNALPPS:
				pps = annexb.AppendUnit(pps, nal)
			}
		}
		buf := make([]byte, 0, len(vps)+len(sps)+len(pps))
		buf = append(buf, vps...)
		buf = append(buf, sps...)
		buf = append(buf, pps...)
		if len(buf) == 0 {
			return nil
		}
		return [][]byte{buf}
	default:
		return nil
	}
}
