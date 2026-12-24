package player

import (
	"context"
	"errors"
	"io"
	"math"
	"sync/atomic"
	"time"

	"github.com/crychic-dev/mediacodec/audiocodec"
)

// timeline maps ring frame counters to presentation time: frame base
// plays at pts, and the frames after it follow without a gap.
type timeline struct {
	epoch uint64
	base  int64
	pts   time.Duration
	rate  int64
}

func (t *timeline) at(frame int64) time.Duration { return t.pts + toDuration(frame-t.base, t.rate) }

// ring is a single-producer, single-consumer queue of interleaved samples:
// the audio goroutine writes, the audio thread reads without blocking or
// allocating. read and write count frames and never wrap. The samples are
// float32 bits in atomics, so that a read racing a seek's reset is not a
// data race; such a read is thrown away.
type ring struct {
	buf   []atomic.Uint32
	ch    int
	size  int64 // capacity in frames
	read  atomic.Int64
	write atomic.Int64
	tl    atomic.Pointer[timeline]
}

func newRing(frames, channels int) *ring {
	return &ring{buf: make([]atomic.Uint32, frames*channels), ch: channels, size: int64(frames)}
}

// push writes as many whole frames of s as fit and returns their number.
func (r *ring) push(s []float32) int {
	w := r.write.Load()
	n := min(r.size-(w-r.read.Load()), int64(len(s)/r.ch))
	for i := int64(0); i < n; i++ {
		at := int((w+i)%r.size) * r.ch
		for c := 0; c < r.ch; c++ {
			r.buf[at+c].Store(math.Float32bits(s[int(i)*r.ch+c]))
		}
	}
	r.write.Store(w + n)
	return int(n)
}

// reset drops what the ring holds and starts tl at the write position.
// Producer only; a consumer read in flight fails its CompareAndSwap.
func (r *ring) reset(tl *timeline) {
	w := r.write.Load()
	tl.base = w
	r.tl.Store(tl)
	for {
		rd := r.read.Load()
		if rd >= w || r.read.CompareAndSwap(rd, w) {
			return
		}
	}
}

// fill is the number of frames waiting.
func (r *ring) fill() int64 { return r.write.Load() - r.read.Load() }

// anchor ties a rendered frame to the presentation time it played: from
// frame on, time runs with the frames when advancing and stands still
// otherwise (silence while paused or starved).
type anchor struct {
	frame     int64
	pts       time.Duration
	epoch     uint64
	advancing bool
}

func (a anchor) at(frame, rate int64) time.Duration {
	if !a.advancing {
		return a.pts
	}
	return a.pts + toDuration(frame-a.frame, rate)
}

// anchorLog keeps the latest anchors for readers on other goroutines. The
// audio thread writes each slot under a sequence count (a seqlock), so it
// never waits; readers retry a slot that changed under them.
type anchorLog struct {
	slots [64]struct {
		seq       atomic.Uint64
		frame     atomic.Int64
		pts       atomic.Int64
		epoch     atomic.Uint64
		advancing atomic.Bool
	}
	head atomic.Uint64 // anchors written
}

func (l *anchorLog) add(a anchor) {
	h := l.head.Load()
	s := &l.slots[h%uint64(len(l.slots))]
	s.seq.Add(1)
	s.frame.Store(a.frame)
	s.pts.Store(int64(a.pts))
	s.epoch.Store(a.epoch)
	s.advancing.Store(a.advancing)
	s.seq.Add(1)
	l.head.Store(h + 1)
}

// find returns the latest anchor at or before frame.
func (l *anchorLog) find(frame int64) (anchor, bool) {
	h := l.head.Load()
	n := uint64(len(l.slots))
	for j := h; j > 0 && h-j < n; j-- {
		s := &l.slots[(j-1)%n]
		for {
			seq := s.seq.Load()
			if seq%2 == 1 {
				continue
			}
			a := anchor{frame: s.frame.Load(), pts: time.Duration(s.pts.Load()), epoch: s.epoch.Load(), advancing: s.advancing.Load()}
			if s.seq.Load() != seq {
				continue
			}
			if a.frame <= frame {
				return a, true
			}
			break
		}
	}
	return anchor{}, false
}

// AudioDevice is the output that plays Player.ReadAudio, as far as the
// clock needs it. nsgo's *audio.Output implements it.
type AudioDevice interface {
	// Position returns the number of frames that have reached the device
	// and the host time when that count was taken; the time is zero
	// before the first frame.
	Position() (frames int64, at time.Time)
	// Latency is the buffer latency between rendering and the device.
	Latency() time.Duration
}

type deviceRef struct{ AudioDevice }

// audioOut is the audio thread's side: the ring it reads, the anchors it
// writes and the clock derived from them.
type audioOut struct {
	rate, ch  int
	ring      *ring
	anchors   anchorLog
	threshold int64 // frames waiting before output starts or resumes
	rendered  atomic.Int64
	waiting   atomic.Bool
	eof       atomic.Pointer[eofMark]
	device    atomic.Pointer[deviceRef]
	space     chan struct{}

	// last is the anchor the audio thread wrote last; it is touched by
	// that thread only.
	last    anchor
	hasLast bool
}

func newAudioOut(rate, channels int, buffer time.Duration) *audioOut {
	frames := max(int(fromDuration(buffer, int64(rate))), 1024)
	a := &audioOut{
		rate:      rate,
		ch:        channels,
		ring:      newRing(frames, channels),
		threshold: min(fromDuration(200*time.Millisecond, int64(rate)), int64(frames/2)),
		space:     make(chan struct{}, 1),
	}
	a.ring.tl.Store(&timeline{epoch: 1, rate: int64(rate)})
	a.waiting.Store(true)
	return a
}

// render fills buf for the device; see Player.ReadAudio.
func (a *audioOut) render(p *Player, buf []float32) int {
	frames := len(buf) / a.ch
	buf = buf[:frames*a.ch]
	start := a.rendered.Load()
	epoch := p.epoch.Load()
	n, advancing := 0, false
	if p.playing.Load() && !p.closed.Load() {
		n, advancing = a.consume(p, buf, start, epoch)
	}
	clear(buf[n*a.ch:])
	if n < frames {
		pts := time.Duration(p.target.Load())
		if a.hasLast && a.last.epoch == epoch {
			pts = a.last.at(start+int64(n), int64(a.rate))
		}
		a.mark(anchor{frame: start + int64(n), pts: pts, epoch: epoch, advancing: advancing})
	}
	a.rendered.Store(start + int64(frames))
	return frames
}

// consume copies waiting samples into buf and returns their number, and
// whether time goes on through the silence after them (the stream ended
// and the rest of the file plays on without sound).
func (a *audioOut) consume(p *Player, buf []float32, start int64, epoch uint64) (int, bool) {
	tl := a.ring.tl.Load()
	if tl.epoch != epoch {
		a.waiting.Store(true)
		return 0, false
	}
	r := a.ring.read.Load()
	avail := a.ring.write.Load() - r
	if r < tl.base {
		return 0, false
	}
	m := a.eof.Load()
	ended := m != nil && m.epoch == epoch
	if a.waiting.Load() {
		if avail < a.threshold && !ended {
			return 0, false
		}
		a.waiting.Store(false)
	}
	frames := int64(len(buf) / a.ch)
	n := min(avail, frames)
	gain := math.Float32frombits(p.volume.Load())
	if p.muted.Load() {
		gain = 0
	}
	size := a.ring.size
	for i := int64(0); i < n; i++ {
		at := int((r+i)%size) * a.ch
		for c := 0; c < a.ch; c++ {
			buf[int(i)*a.ch+c] = math.Float32frombits(a.ring.buf[at+c].Load()) * gain
		}
	}
	if !a.ring.read.CompareAndSwap(r, r+n) {
		clear(buf[:n*int64(a.ch)])
		return 0, false
	}
	select {
	case a.space <- struct{}{}:
	default:
	}
	if n > 0 {
		a.mark(anchor{frame: start, pts: tl.at(r), epoch: epoch, advancing: true})
	}
	if n < frames && !ended {
		a.waiting.Store(true)
	}
	return int(n), ended
}

// mark records a, unless it continues the last anchor.
func (a *audioOut) mark(n anchor) {
	if a.hasLast && a.last.epoch == n.epoch && a.last.advancing == n.advancing {
		d := a.last.at(n.frame, int64(a.rate)) - n.pts
		if d.Abs() <= time.Second/time.Duration(a.rate) {
			return
		}
	}
	a.last, a.hasLast = n, true
	a.anchors.add(n)
}

// position is the presentation time the device plays at time at, or
// fallback while the device has not reached a frame of epoch.
func (a *audioOut) position(at time.Time, epoch uint64, fallback time.Duration) time.Duration {
	rate := int64(a.rate)
	rendered := a.rendered.Load()
	frame := rendered
	if dev := a.device.Load(); dev != nil {
		n, when := dev.Position()
		if when.IsZero() {
			frame = rendered - fromDuration(dev.Latency(), rate)
		} else {
			frame = n + fromDuration(at.Sub(when), rate)
		}
		frame = max(min(frame, rendered), 0)
	}
	an, ok := a.anchors.find(frame)
	if !ok || an.epoch != epoch {
		return fallback
	}
	return an.at(frame, rate)
}

// ready reports whether enough samples of epoch wait to start playing.
func (a *audioOut) ready(epoch uint64) bool {
	if a.ring.tl.Load().epoch != epoch {
		return false
	}
	if m := a.eof.Load(); m != nil && m.epoch == epoch {
		return true
	}
	return a.ring.fill() >= a.threshold
}

// audioDecoder decodes the audio track on its own goroutine into the ring
// of an audioOut, at the output's rate and channel count.
type audioDecoder struct {
	src   audioSource
	dec   audiocodec.Decoder
	scale int64
	out   *audioOut
	seek  *seekRequest
	fail  func(error)

	conv *converter
	// durations holds the PTS and duration of the packets sent and not
	// yet returned as frames, to cut each frame to its packet's length.
	durations []packetSpan
	epoch     uint64
	target    time.Duration
	started   bool
	// next is the input sample, counted from the start of the
	// presentation at the input rate, that the ring expects next.
	next int64
	rate int
}

type packetSpan struct{ pts, duration int64 }

func newAudioDecoder(src audioSource, dec audiocodec.Decoder, out *audioOut, fail func(error)) *audioDecoder {
	return &audioDecoder{src: src, dec: dec, scale: int64(src.TimeScale()), out: out, seek: newSeekRequest(), fail: fail, epoch: 1}
}

func (d *audioDecoder) run(ctx context.Context) {
	ended := false
	for {
		if t, e, ok := d.seek.take(); ok {
			ended = false
			if err := d.seekTo(ctx, t, e); err != nil {
				if ctx.Err() != nil {
					return
				}
				d.fail(err)
				ended = true
			}
			continue
		}
		if ended {
			select {
			case <-d.seek.wake:
			case <-ctx.Done():
				return
			}
			continue
		}
		err := d.step(ctx)
		switch {
		case err == nil:
		case errors.Is(err, errInterrupted):
			if ctx.Err() != nil {
				return
			}
		case err == io.EOF:
			ended = true
		default:
			if ctx.Err() != nil {
				return
			}
			d.fail(err)
			ended = true
		}
	}
}

// step decodes one packet into the ring, or finishes the stream at its
// end and returns io.EOF.
func (d *audioDecoder) step(ctx context.Context) error {
	pkt, err := d.src.ReadPacket()
	if err == io.EOF {
		if err := d.dec.Flush(ctx); err != nil {
			return err
		}
		if err := d.drain(ctx); err != nil {
			return err
		}
		if d.conv != nil {
			if err := d.write(ctx, d.conv.flush()); err != nil {
				return err
			}
		}
		tl := d.out.ring.tl.Load()
		d.out.eof.Store(&eofMark{epoch: d.epoch, end: tl.at(d.out.ring.write.Load())})
		return io.EOF
	}
	if err != nil {
		return err
	}
	for {
		err := d.dec.Send(ctx, audiocodec.Packet(pkt))
		if errors.Is(err, audiocodec.ErrAgain) {
			if err := d.drain(ctx); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		d.durations = append(d.durations, packetSpan{pkt.PTS, pkt.Duration})
		return d.drain(ctx)
	}
}

func (d *audioDecoder) drain(ctx context.Context) error {
	for {
		f, err := d.dec.Receive(ctx)
		if errors.Is(err, audiocodec.ErrAgain) || err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := d.emit(ctx, f); err != nil {
			return err
		}
	}
}

// duration returns the duration of the packet f was decoded from, 0 when
// it is unknown.
func (d *audioDecoder) duration(pts int64) int64 {
	for i, s := range d.durations {
		if s.pts == pts {
			d.durations = d.durations[i+1:]
			return s.duration
		}
	}
	return 0
}

// emit puts the samples of f that belong to the presentation into the
// ring: it drops those before the seek target and the padding past the
// packet's duration, and fills gaps in the timestamps with silence.
func (d *audioDecoder) emit(ctx context.Context, f *audiocodec.Frame) error {
	samples := f.Float32s()
	rate, ch := f.SampleRate, f.Channels
	if rate <= 0 || ch <= 0 {
		return nil
	}
	frames := int64(len(samples) / ch)
	if dur := d.duration(f.PTS); dur > 0 {
		frames = min(frames, dur*int64(rate)/d.scale)
	}
	if d.conv == nil || !d.conv.matches(rate, ch) {
		if d.conv != nil {
			if err := d.write(ctx, d.conv.flush()); err != nil {
				return err
			}
		}
		d.conv = newConverter(rate, ch, d.out.rate, d.out.ch)
		if d.started && d.rate != rate {
			d.next = d.next * int64(rate) / int64(d.rate)
		}
		d.rate = rate
	}
	first := f.PTS * int64(rate) / d.scale
	if !d.started {
		d.next = fromDuration(d.target, int64(rate))
		d.started = true
	}
	// Timestamps rounded to the sample may be one off.
	if gap := first - d.next; gap > 1 {
		for gap > 0 {
			n := min(gap, int64(rate))
			if err := d.write(ctx, d.conv.convert(make([]float32, n*int64(ch)))); err != nil {
				return err
			}
			gap -= n
			d.next += n
		}
	} else if gap < -1 {
		skip := -gap
		if skip >= frames {
			return nil
		}
		samples = samples[skip*int64(ch):]
		frames -= skip
	}
	d.next += frames
	return d.write(ctx, d.conv.convert(samples[:frames*int64(ch)]))
}

// write pushes s into the ring, waiting for room. A seek or Close stops it
// with errInterrupted.
func (d *audioDecoder) write(ctx context.Context, s []float32) error {
	for {
		n := d.out.ring.push(s)
		s = s[n*d.out.ch:]
		if len(s) == 0 {
			return nil
		}
		select {
		case <-d.out.space:
		case <-d.seek.wake:
			if d.seek.waiting() {
				return errInterrupted
			}
		case <-ctx.Done():
			return errInterrupted
		}
	}
}

func (d *audioDecoder) seekTo(ctx context.Context, t time.Duration, epoch uint64) error {
	d.epoch, d.target, d.started = epoch, t, false
	d.out.ring.reset(&timeline{epoch: epoch, pts: t, rate: int64(d.out.rate)})
	if err := d.dec.Flush(ctx); err != nil {
		return err
	}
	for {
		_, err := d.dec.Receive(ctx)
		if errors.Is(err, audiocodec.ErrAgain) || err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	d.durations = d.durations[:0]
	if d.conv != nil {
		d.conv.reset()
	}
	_, err := d.src.SeekKeyframe(t)
	return err
}

func (d *audioDecoder) close() { d.dec.Close() }
