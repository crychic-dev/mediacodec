package player

import (
	"context"
	"errors"
	"image"
	"io"
	"sync"
	"time"

	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/mediaformat"
)

// Frame is a decoded picture handed to the caller by Player.VideoFrame.
// It holds GPU or pooled memory until Release.
type Frame struct {
	// PTS is the presentation time of the picture.
	PTS time.Duration
	// Width and Height are the size of the picture in pixels.
	Width, Height int
	// Version counts the frames VideoFrame has returned; it grows with
	// every new picture, for UI images that re-upload on a version change.
	Version uint64
	// Kind names the GPU memory of a native frame, and is 0 for a CPU
	// frame.
	Kind mediacodec.NativeKind
	// Native describes the GPU memory of a native frame, as
	// mediacodec.Frame.Native does (*mediacodec.DMABufFrame and the
	// others); nil for a CPU frame.
	Native any
	// Image holds the picture of a CPU frame; nil for a native frame.
	Image *image.RGBA

	release func()
	once    sync.Once
}

// Release gives the frame's memory back. For a native frame call it only
// after the GPU has finished every read of it (the fence of the last
// submission that sampled or copied it has signalled): the decoder then
// writes new pictures into the same memory. For a CPU frame call it once
// the image is no longer shown. Release is idempotent and safe from any
// goroutine.
func (f *Frame) Release() {
	if f == nil {
		return
	}
	f.once.Do(func() {
		if f.release != nil {
			f.release()
		}
	})
}

// eofMark records that a stream reached its end after the seek of epoch;
// end is the presentation time where its last frame or sample ends.
type eofMark struct {
	epoch uint64
	end   time.Duration
}

// seekRequest carries the latest seek to a decoding goroutine; requests
// that arrive while it is busy replace each other.
type seekRequest struct {
	mu      sync.Mutex
	pending bool
	t       time.Duration
	epoch   uint64
	wake    chan struct{}
}

func newSeekRequest() *seekRequest { return &seekRequest{wake: make(chan struct{}, 1)} }

func (s *seekRequest) request(t time.Duration, epoch uint64) {
	s.mu.Lock()
	s.pending, s.t, s.epoch = true, t, epoch
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// waiting reports whether a request has not been taken yet. A wake-up can
// be stale: one sent for a request the loop took without waiting.
func (s *seekRequest) waiting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pending
}

func (s *seekRequest) take() (time.Duration, uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.pending {
		return 0, 0, false
	}
	s.pending = false
	return s.t, s.epoch, true
}

// errInterrupted stops a decoding step when a seek or Close comes in.
var errInterrupted = errors.New("player: interrupted")

// frameQueue holds decoded pictures between the video goroutine and
// VideoFrame. Frames of an earlier seek are released, never shown.
type frameQueue struct {
	mu    sync.Mutex
	items []*Frame
	limit int
	epoch uint64
	eof   *eofMark
	space chan struct{}
}

func newFrameQueue(limit int) *frameQueue {
	return &frameQueue{limit: limit, epoch: 1, space: make(chan struct{}, 1)}
}

func (q *frameQueue) signal() {
	select {
	case q.space <- struct{}{}:
	default:
	}
}

// push adds f, decoded for epoch. It reports false when the queue is full;
// a frame of an earlier epoch is released and counts as taken.
func (q *frameQueue) push(f *Frame, epoch uint64) bool {
	q.mu.Lock()
	if epoch != q.epoch {
		q.mu.Unlock()
		f.Release()
		return true
	}
	if len(q.items) >= q.limit {
		q.mu.Unlock()
		return false
	}
	q.items = append(q.items, f)
	q.mu.Unlock()
	return true
}

func (q *frameQueue) setEOF(m *eofMark) {
	q.mu.Lock()
	if m.epoch == q.epoch {
		q.eof = m
	}
	q.mu.Unlock()
}

// reset drops every frame and starts epoch.
func (q *frameQueue) reset(epoch uint64) {
	q.mu.Lock()
	items := q.items
	q.items, q.epoch, q.eof = nil, epoch, nil
	q.mu.Unlock()
	for _, f := range items {
		f.Release()
	}
	q.signal()
}

// take removes and returns the last frame due at pos, releasing the late
// ones before it. With first it returns the oldest frame even when it is
// not due yet, so that a stopped player shows a picture.
func (q *frameQueue) take(pos time.Duration, first bool) *Frame {
	q.mu.Lock()
	i := -1
	for j, f := range q.items {
		if f.PTS > pos {
			break
		}
		i = j
	}
	if i < 0 && first && len(q.items) > 0 {
		i = 0
	}
	if i < 0 {
		q.mu.Unlock()
		return nil
	}
	late := append([]*Frame(nil), q.items[:i]...)
	f := q.items[i]
	q.items = append(q.items[:0], q.items[i+1:]...)
	q.mu.Unlock()
	for _, l := range late {
		l.Release()
	}
	q.signal()
	return f
}

// status reports whether the queue is empty and whether the stream ended
// in the current epoch.
func (q *frameQueue) status() (empty bool, eof *eofMark) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items) == 0, q.eof
}

// videoDecoder decodes the video track on its own goroutine into a
// frameQueue.
type videoDecoder struct {
	src   mediaformat.PacketSeeker
	dec   mediacodec.Decoder
	rd    *mediacodec.DecodeReader
	scale int64
	q     *frameQueue
	seek  *seekRequest
	// tokens bounds the native frames out of the decoder, queued or held
	// by the caller, to what the decoder lends without stalling.
	tokens chan struct{}
	images sync.Pool
	fail   func(error)

	// frameDur is the last distance between two pictures, guarded by q.mu.
	frameDur time.Duration
}

func newVideoDecoder(src mediaformat.PacketSeeker, dec mediacodec.Decoder, queue int, fail func(error)) *videoDecoder {
	v := &videoDecoder{
		src:   src,
		dec:   dec,
		rd:    mediacodec.NewDecodeReader(dec, src),
		scale: int64(src.TimeScale()),
		seek:  newSeekRequest(),
		fail:  fail,
	}
	if dec.Backend().Native != 0 {
		queue = min(queue, codec.NativeFramesLent)
		v.tokens = make(chan struct{}, codec.NativeFramesLent)
		for range codec.NativeFramesLent {
			v.tokens <- struct{}{}
		}
	}
	v.q = newFrameQueue(queue)
	return v
}

// frameDuration is the distance between the last two pictures decoded.
func (v *videoDecoder) frameDuration() time.Duration {
	v.q.mu.Lock()
	defer v.q.mu.Unlock()
	return v.frameDur
}

func (v *videoDecoder) run(ctx context.Context) {
	var (
		epoch  uint64 = 1
		target time.Duration
		cand   *Frame // the latest picture at or before target
		ended  bool
		last   time.Duration = -1
	)
	defer func() { cand.Release() }()
	for {
		if t, e, ok := v.seek.take(); ok {
			cand.Release()
			cand, ended, last = nil, false, -1
			epoch, target = e, t
			if _, err := v.src.SeekKeyframe(t); err != nil {
				v.fail(err)
				ended = true
				continue
			}
			if err := v.rd.Reset(ctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				v.fail(err)
				ended = true
			}
			continue
		}
		if ended {
			select {
			case <-v.seek.wake:
			case <-ctx.Done():
				return
			}
			continue
		}
		f, err := v.next(ctx)
		if errors.Is(err, errInterrupted) {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		if err == io.EOF {
			ended = true
			if cand != nil {
				c := cand
				cand = nil
				if v.push(ctx, c, epoch) != nil {
					continue
				}
			}
			end := max(last, 0)
			if last >= 0 {
				end += v.frameDuration()
			}
			v.q.setEOF(&eofMark{epoch: epoch, end: end})
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			v.fail(err)
			ended = true
			continue
		}
		if last >= 0 && f.PTS > last {
			v.q.mu.Lock()
			v.frameDur = f.PTS - last
			v.q.mu.Unlock()
		}
		last = max(last, f.PTS)
		// Accurate seek: of the pictures up to the target only the last
		// one is shown.
		if f.PTS <= target {
			cand.Release()
			cand = f
			continue
		}
		if cand != nil {
			c := cand
			cand = nil
			if err := v.push(ctx, c, epoch); err != nil {
				f.Release()
				continue
			}
		}
		if err := v.push(ctx, f, epoch); err != nil {
			continue
		}
	}
}

// next decodes the next picture, waiting for a native frame token first.
func (v *videoDecoder) next(ctx context.Context) (*Frame, error) {
	for got := v.tokens == nil; !got; {
		select {
		case <-v.tokens:
			got = true
		case <-v.seek.wake:
			if v.seek.waiting() {
				return nil, errInterrupted
			}
		case <-ctx.Done():
			return nil, errInterrupted
		}
	}
	mf, err := v.rd.ReadFrame(ctx)
	if err != nil {
		v.giveToken()
		return nil, err
	}
	return v.wrap(mf)
}

func (v *videoDecoder) giveToken() {
	if v.tokens != nil {
		v.tokens <- struct{}{}
	}
}

// wrap turns a decoder frame into a Frame. A CPU picture is copied into a
// pooled image and the decoder frame released at once.
func (v *videoDecoder) wrap(mf *mediacodec.Frame) (*Frame, error) {
	f := &Frame{PTS: toDuration(mf.PTS, v.scale), Width: mf.Width, Height: mf.Height}
	if mf.Format == mediacodec.Native {
		f.Kind, f.Native = v.dec.Backend().Native, mf.Native()
		f.release = func() {
			mf.Release()
			v.giveToken()
		}
		return f, nil
	}
	defer v.giveToken()
	defer mf.Release()
	pix, stride := []byte(nil), 0
	if mf.Format == mediacodec.RGBA {
		pix, stride = mf.Planes[0], mf.Strides[0]
	} else {
		conv, err := mf.RGBAImage()
		if err != nil {
			return nil, err
		}
		pix, stride = conv.Pix, conv.Stride
	}
	img := v.image(mf.Width, mf.Height)
	row := 4 * mf.Width
	for y := 0; y < mf.Height; y++ {
		copy(img.Pix[y*img.Stride:y*img.Stride+row], pix[y*stride:])
	}
	f.Image = img
	f.release = func() { v.images.Put(img) }
	return f, nil
}

func (v *videoDecoder) image(w, h int) *image.RGBA {
	if img, ok := v.images.Get().(*image.RGBA); ok && img.Rect.Dx() == w && img.Rect.Dy() == h {
		return img
	}
	return image.NewRGBA(image.Rect(0, 0, w, h))
}

// push queues f, waiting for room. It returns errInterrupted, with f
// released, when a seek or Close comes first.
func (v *videoDecoder) push(ctx context.Context, f *Frame, epoch uint64) error {
	for !v.q.push(f, epoch) {
		select {
		case <-v.q.space:
		case <-v.seek.wake:
			if !v.seek.waiting() {
				continue
			}
			f.Release()
			return errInterrupted
		case <-ctx.Done():
			f.Release()
			return errInterrupted
		}
	}
	return nil
}

func (v *videoDecoder) close() {
	v.q.reset(0)
	v.dec.Close()
}
