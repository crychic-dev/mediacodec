// Package player plays a media file for a user interface that brings its
// own audio output and display: it opens the file, decodes its first
// video and audio track on goroutines of its own and hands out what is due
// when the output asks for it. It imports no UI toolkit.
//
//	p, err := player.Open(ctx, r, size, player.WithMIME(mimeType),
//		player.WithAudioOutput(48000, 2), player.WithNativeOutput(mediacodec.NativeDMABuf))
//	out := newOutput(48000, 2, p.ReadAudio) // the audio thread calls p.ReadAudio
//	p.SetAudioDevice(out)                   // the device reports what it played
//	p.Play()
//	// on each display frame, for the time it will be shown:
//	if f := p.VideoFrame(at); f != nil {
//		show(f)          // f.Native (GPU) or f.Image (CPU)
//		previous.Release() // once the GPU is done with it
//	}
//	// every 50 ms or so: render p.State()
//
// Sound is the master clock when the file has audio and the player plays
// it; otherwise the clock is the wall clock. Containers are those of
// mediaformat (MP4, WebM/Matroska, Ogg, FLAC, WAV, ADTS, MP3); codecs are
// whatever mediacodec and audiocodec decode on the platform.
package player

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/audiocodec"
)

var (
	// ErrUnknownFormat is matched by errors.Is when no container of the
	// player reads the file.
	ErrUnknownFormat = errors.New("player: unknown media format")
	// ErrNoStream is matched by errors.Is when the file has no track the
	// player can decode.
	ErrNoStream = errors.New("player: no playable stream")
)

// Clock tells the time. The default is the system clock.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// Option configures Open.
type Option func(*config)

type config struct {
	mime         string
	rate, ch     int
	native       []mediacodec.NativeKind
	nativeWanted bool
	videoSink    VideoSink
	clock        Clock
	audioBuffer  time.Duration
	videoQueue   int
}

// WithMIME gives the MIME type the file was announced with; the player
// tries its container when the file's first bytes match none.
func WithMIME(t string) Option { return func(c *config) { c.mime = t } }

// WithAudioOutput sets the sample rate and channel count (1 or 2) of the
// samples ReadAudio returns. The default is 48000 Hz stereo. A sample rate
// of 0 leaves the audio track out: the player then plays video only, on the
// wall clock.
func WithAudioOutput(sampleRate, channels int) Option {
	return func(c *config) { c.rate, c.ch = sampleRate, channels }
}

// WithNativeOutput asks for pictures that stay in GPU memory, as one of
// kinds (any kind when none is given). A decoder that cannot keep them
// there returns CPU frames, which the player hands out as RGBA images.
func WithNativeOutput(kinds ...mediacodec.NativeKind) Option {
	return func(c *config) { c.native, c.nativeWanted = kinds, true }
}

// WithClock replaces the system clock, for tests.
func WithClock(clk Clock) Option { return func(c *config) { c.clock = clk } }

// WithAudioBuffer sets how much decoded sound the player keeps ahead of the
// audio thread (default 500 ms).
func WithAudioBuffer(d time.Duration) Option { return func(c *config) { c.audioBuffer = d } }

// WithVideoQueue sets how many decoded pictures wait ahead of the display
// (default 4). Native pictures are bounded by what the decoder lends: four,
// those the caller holds included.
func WithVideoQueue(frames int) Option { return func(c *config) { c.videoQueue = frames } }

// WithVideoSink passes an external compressed video sink to Open. When the
// file has a video track, Open tries sink.Configure before opening a local
// mediacodec decoder. If Configure returns an error, Open falls back to the
// local decoder path. When the sink is active, VideoFrame drives sink.Present
// and returns nil, and Player.Close calls sink.Close.
func WithVideoSink(sink VideoSink) Option { return func(c *config) { c.videoSink = sink } }

// Info describes an open file.
type Info struct {
	// Container names the file format: "mp4", "webm", "ogg", "flac",
	// "wav", "adts" or "mp3".
	Container string
	// Duration is the length the container declares, or that of its
	// longest track; 0 when unknown.
	Duration time.Duration
	// Video and Audio describe the tracks that play; nil when there is
	// none or it cannot be decoded (see VideoErr and AudioErr).
	Video *VideoInfo
	Audio *AudioInfo
	// VideoErr and AudioErr say why a track of the file does not play.
	VideoErr, AudioErr error
}

// VideoInfo describes the video track.
type VideoInfo struct {
	Codec mediacodec.Codec
	// Width and Height are the coded picture size the container declares.
	Width, Height int
	// Rotation (clockwise degrees: 0, 90, 180, 270) and Mirror say how to
	// turn the pictures upright; only MP4 records them.
	Rotation int
	Mirror   bool
	// ExternalSink is true when the video track is fed directly to the
	// VideoSink passed to WithVideoSink instead of decoded locally.
	ExternalSink bool
	// Decoder is the backend that decodes; Decoder.Native is the kind of
	// native frame it returns, 0 for CPU frames. Zero when ExternalSink is
	// true.
	Decoder mediacodec.BackendInfo
}

// AudioInfo describes the audio track.
type AudioInfo struct {
	Codec      audiocodec.Codec
	SampleRate int
	Channels   int
	Decoder    audiocodec.BackendInfo
}

// State is what a UI shows about playback.
type State struct {
	// Position is the presentation time being heard, or seen when there is
	// no sound.
	Position time.Duration
	Duration time.Duration
	// Playing is true between Play and Pause or the end.
	Playing bool
	// Buffering is true while the player waits for data: after Open or a
	// seek until the first samples and picture are decoded, and while
	// playing when the decoded data ran out (the reader is slow).
	Buffering bool
	// Ended is true once playback reached the end; Play starts again from
	// the beginning.
	Ended bool
	// Err is the first error that stopped a track.
	Err error
}

// Player plays one file. Its methods are safe for concurrent use;
// ReadAudio is meant for the audio thread, VideoFrame for the display.
type Player struct {
	clock Clock
	info  Info
	audio *audioOut // nil when no sound plays
	adec  *audioDecoder
	vdec  *videoDecoder
	vsink *videoSinkRunner
	ch    int

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	playing atomic.Bool
	closed  atomic.Bool
	epoch   atomic.Uint64 // counts seeks; 1 before the first
	target  atomic.Int64  // the time of the latest seek
	volume  atomic.Uint32 // float32 bits
	muted   atomic.Bool

	mu             sync.Mutex
	ended          bool
	endPos         time.Duration
	wall           wallClock
	starved        bool          // video-only playback waits for a picture
	shown          bool          // a picture of the current epoch was returned
	shownPTS       time.Duration // the latest picture returned
	presented      bool          // sink.Present called for presentedEpoch
	presentedEpoch uint64
	presentedTime  time.Duration
	version        uint64
	err            error
}

// Open probes the file of size bytes that r reads and prepares playback,
// paused at the start. r may be slow (HTTP range requests); it is read
// from the player's goroutines, and Close waits for reads in flight.
// The caller keeps r open until Close returns.
func Open(ctx context.Context, r io.ReaderAt, size int64, opts ...Option) (*Player, error) {
	cfg := config{rate: 48000, ch: 2, clock: systemClock{}, audioBuffer: 500 * time.Millisecond, videoQueue: 4}
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.rate < 0 || cfg.rate > 0 && (cfg.ch < 1 || cfg.ch > 2) {
		return nil, fmt.Errorf("player: audio output needs a positive sample rate and 1 or 2 channels, got %d Hz and %d", cfg.rate, cfg.ch)
	}
	if cfg.videoQueue < 1 {
		return nil, fmt.Errorf("player: video queue must hold at least one frame, got %d", cfg.videoQueue)
	}
	m, err := openMedia(r, size, cfg.mime)
	if err != nil {
		return nil, err
	}
	p := &Player{clock: cfg.clock, ch: max(cfg.ch, 1)}
	p.epoch.Store(1)
	p.volume.Store(math.Float32bits(1))
	p.info = Info{Container: m.container, Duration: m.duration}
	fail := p.fail
	if m.video != nil {
		var configuredSink bool
		if cfg.videoSink != nil {
			scfg := VideoSinkConfig{
				Codec:  m.videoInfo.Codec,
				Width:  m.videoInfo.Width,
				Height: m.videoInfo.Height,
				CSD:    m.videoCSD,
			}
			if err := cfg.videoSink.Configure(ctx, scfg); err == nil {
				vi := m.videoInfo
				vi.ExternalSink = true
				p.info.Video = &vi
				p.vsink = newVideoSinkRunner(m.video, cfg.videoSink, fail)
				configuredSink = true
			}
		}
		if !configuredSink {
			dopts := []mediacodec.DecoderOption{mediacodec.WithTimeScale(m.video.TimeScale()), mediacodec.WithOutputFormat(mediacodec.RGBA)}
			if cfg.nativeWanted {
				dopts = append(dopts, mediacodec.WithNativeOutput(cfg.native...))
			}
			dec, err := mediacodec.NewDecoder(ctx, m.video.Codec(), dopts...)
			if err != nil {
				p.info.VideoErr = err
			} else {
				vi := m.videoInfo
				vi.Decoder = dec.Backend()
				p.info.Video = &vi
				p.vdec = newVideoDecoder(m.video, dec, cfg.videoQueue, fail)
			}
		}
	}
	if m.audio != nil && cfg.rate > 0 {
		format := audiocodec.Format(m.audio.Format())
		dec, err := audiocodec.NewDecoder(ctx, format, audiocodec.WithSampleFormat(audiocodec.F32))
		if err != nil {
			p.info.AudioErr = err
		} else {
			p.info.Audio = &AudioInfo{Codec: format.Codec, SampleRate: format.SampleRate, Channels: format.Channels, Decoder: dec.Backend()}
			p.audio = newAudioOut(cfg.rate, cfg.ch, cfg.audioBuffer)
			p.adec = newAudioDecoder(m.audio, dec, p.audio, fail)
		}
	}
	if p.vdec == nil && p.vsink == nil && p.adec == nil {
		return nil, fmt.Errorf("%w: %w", ErrNoStream, errors.Join(p.info.VideoErr, p.info.AudioErr))
	}
	if p.info.Duration <= 0 {
		if m.video != nil {
			p.info.Duration = m.video.Length()
		}
		if m.audio != nil {
			p.info.Duration = max(p.info.Duration, m.audio.Length())
		}
	}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	if p.vdec != nil {
		p.wg.Add(1)
		go func() { defer p.wg.Done(); p.vdec.run(p.ctx) }()
	}
	if p.vsink != nil {
		p.wg.Add(1)
		go func() { defer p.wg.Done(); p.vsink.run(p.ctx) }()
	}
	if p.adec != nil {
		p.wg.Add(1)
		go func() { defer p.wg.Done(); p.adec.run(p.ctx) }()
	}
	return p, nil
}

func (p *Player) fail(err error) {
	p.mu.Lock()
	if p.err == nil {
		p.err = err
	}
	p.mu.Unlock()
}

// Info describes the file and the decoders.
func (p *Player) Info() Info { return p.info }

// SetAudioDevice gives the player the device that plays ReadAudio, whose
// position makes the clock follow what is heard. Its frame count must
// count every frame ReadAudio returned to it, from the first call on.
// Without a device the clock follows what ReadAudio returned.
func (p *Player) SetAudioDevice(d AudioDevice) {
	if p.audio == nil {
		return
	}
	if d == nil {
		p.audio.device.Store(nil)
		return
	}
	p.audio.device.Store(&deviceRef{d})
}

// ReadAudio fills buf with interleaved float32 samples at the rate and
// channel count of WithAudioOutput and returns the number of frames, which
// is always len(buf) divided by the channel count: silence fills what is
// not playing. It neither blocks nor allocates, for an audio render
// callback; it must not run concurrently with itself.
func (p *Player) ReadAudio(buf []float32) int {
	if p.audio == nil {
		frames := len(buf) / p.ch
		clear(buf[:frames*p.ch])
		return frames
	}
	return p.audio.render(p, buf)
}

// VideoFrame returns the picture to show at time at (when the display
// will show it), or nil when the picture shown before stays. Late pictures
// are dropped. The caller owns the frame and releases it once it is no
// longer shown and the GPU has finished reading it.
func (p *Player) VideoFrame(at time.Time) *Frame {
	if (p.vdec == nil && p.vsink == nil) || p.closed.Load() {
		return nil
	}
	if p.vsink != nil {
		p.mu.Lock()
		now := p.clock.Now()
		p.updateLocked(now)
		if p.audio == nil {
			p.watchSinkStarvationLocked(now, at)
		}
		epoch := p.epoch.Load()
		mediaTime := p.positionLocked(at)
		submitted, maxPTS, eof, _ := p.vsink.state(epoch)
		var shouldPresent bool
		if p.playing.Load() {
			shouldPresent = submitted && (!p.presented || p.presentedEpoch != epoch || mediaTime != p.presentedTime)
		} else {
			shouldPresent = submitted && (maxPTS >= mediaTime || eof != nil) && (!p.presented || p.presentedEpoch != epoch || mediaTime != p.presentedTime)
		}
		if shouldPresent {
			p.presented = true
			p.presentedEpoch = epoch
			p.presentedTime = mediaTime
		}
		p.mu.Unlock()
		if shouldPresent {
			if err := p.vsink.sink.Present(mediaTime); err != nil {
				if !p.closed.Load() && p.epoch.Load() == epoch {
					p.fail(err)
				}
			}
		}
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock.Now()
	p.updateLocked(now)
	if p.audio == nil {
		p.watchStarvationLocked(now, at)
	}
	f := p.vdec.q.take(p.positionLocked(at), !p.shown)
	if f == nil {
		return nil
	}
	p.shown, p.shownPTS = true, f.PTS
	p.version++
	f.Version = p.version
	return f
}

// watchSinkStarvationLocked stops the wall clock on video-only external-sink
// playback while the reader is stalled behind the clock.
func (p *Player) watchSinkStarvationLocked(now, at time.Time) {
	submitted, maxPTS, eof, stalled := p.vsink.state(p.epoch.Load())
	switch {
	case !p.playing.Load() || p.ended:
		p.starved = false
	case p.starved:
		if eof != nil || (submitted && !stalled && maxPTS >= p.wall.at(at)) {
			p.starved = false
		}
	case eof == nil && (!submitted || (stalled && p.wall.at(at) >= maxPTS+p.vsink.frameDuration())):
		p.starved = true
	}
	p.syncWallLocked(now)
}

// watchStarvationLocked stops the wall clock while a picture that is due
// has not been decoded yet, and starts it again once one is there.
func (p *Player) watchStarvationLocked(now, at time.Time) {
	empty, eof := p.vdec.q.status()
	switch {
	case !p.playing.Load() || p.ended:
		p.starved = false
	case p.starved:
		if !empty || eof != nil {
			p.starved = false
		}
	case empty && eof == nil && (!p.shown || p.wall.at(at) >= p.shownPTS+p.vdec.frameDuration()):
		p.starved = true
	}
	p.syncWallLocked(now)
}

// Play starts or resumes playback; after the end it starts from the
// beginning.
func (p *Player) Play() {
	if p.closed.Load() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ended {
		p.seekLocked(0)
	}
	p.playing.Store(true)
	p.syncWallLocked(p.clock.Now())
}

// Pause stops playback where it is.
func (p *Player) Pause() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.updateLocked(p.clock.Now())
	p.playing.Store(false)
	p.syncWallLocked(p.clock.Now())
}

// Seek moves playback to t: the next picture is the one shown at t and the
// sound starts with the sample at t. It works paused, before the first
// Play, and while playing, which goes on from t.
func (p *Player) Seek(t time.Duration) {
	if p.closed.Load() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seekLocked(t)
}

func (p *Player) seekLocked(t time.Duration) {
	t = max(t, 0)
	if d := p.info.Duration; d > 0 {
		t = min(t, d)
	}
	now := p.clock.Now()
	// The target goes first: the audio thread reads it once it sees the
	// new epoch.
	p.target.Store(int64(t))
	epoch := p.epoch.Add(1)
	p.ended, p.shown, p.presented, p.starved = false, false, false, false
	p.wall.set(t, now)
	if p.vdec != nil {
		p.vdec.q.reset(epoch)
		p.vdec.seek.request(t, epoch)
	}
	if p.vsink != nil {
		p.vsink.onSeek(t, epoch)
	}
	if p.adec != nil {
		p.adec.seek.request(t, epoch)
	}
	p.syncWallLocked(now)
}

// SetVolume sets the gain applied to the sound, 1 for the file's level.
func (p *Player) SetVolume(v float32) {
	if !(v >= 0) {
		v = 0
	}
	p.volume.Store(math.Float32bits(v))
}

// SetMuted silences the sound without changing the volume.
func (p *Player) SetMuted(m bool) { p.muted.Store(m) }

// State reports the playback state; it is cheap enough to poll at display
// rate.
func (p *Player) State() State {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock.Now()
	p.updateLocked(now)
	return State{
		Position:  p.positionLocked(now),
		Duration:  p.info.Duration,
		Playing:   p.playing.Load(),
		Buffering: p.bufferingLocked(),
		Ended:     p.ended,
		Err:       p.err,
	}
}

func (p *Player) bufferingLocked() bool {
	if p.ended || p.closed.Load() {
		return false
	}
	epoch := p.epoch.Load()
	playing := p.playing.Load()
	if a := p.audio; a != nil {
		if playing && a.waiting.Load() || !playing && !a.ready(epoch) {
			return true
		}
	}
	if p.vdec != nil {
		empty, eof := p.vdec.q.status()
		if !p.shown && empty && eof == nil {
			return true
		}
		if p.audio == nil && p.starved {
			return true
		}
	}
	if p.vsink != nil {
		submitted, maxPTS, eof, stalled := p.vsink.state(epoch)
		if !submitted && eof == nil {
			return true
		}
		if stalled && eof == nil && p.positionLocked(p.clock.Now()) >= maxPTS {
			return true
		}
		if p.audio == nil && p.starved {
			return true
		}
	}
	return false
}

// positionLocked is the presentation time at time at.
func (p *Player) positionLocked(at time.Time) time.Duration {
	if p.ended {
		return p.endPos
	}
	if p.audio != nil {
		return p.audio.position(at, p.epoch.Load(), time.Duration(p.target.Load()))
	}
	return p.wall.at(at)
}

// updateLocked notices the end of playback: every track decoded to its end
// and the clock past the last of them.
func (p *Player) updateLocked(now time.Time) {
	if !p.playing.Load() || p.ended {
		return
	}
	epoch := p.epoch.Load()
	var end time.Duration
	if p.audio != nil {
		m := p.audio.eof.Load()
		if m == nil || m.epoch != epoch {
			return
		}
		end = max(end, m.end)
	}
	if p.vdec != nil {
		_, m := p.vdec.q.status()
		if m == nil || m.epoch != epoch {
			return
		}
		end = max(end, m.end)
	}
	if p.vsink != nil {
		_, _, m, _ := p.vsink.state(epoch)
		if m == nil || m.epoch != epoch {
			return
		}
		end = max(end, m.end)
	}
	if p.positionLocked(now) < end {
		return
	}
	p.ended, p.endPos = true, end
	p.playing.Store(false)
	p.syncWallLocked(now)
}

func (p *Player) syncWallLocked(now time.Time) {
	if p.playing.Load() && !p.ended && !p.starved {
		p.wall.start(now)
	} else {
		p.wall.stop(now)
	}
}

// Close stops playback, waits for the decoding goroutines and closes the
// decoders. Frames the caller holds stay valid until their Release.
func (p *Player) Close() error {
	if p.closed.Swap(true) {
		return nil
	}
	p.playing.Store(false)
	p.cancel()
	p.wg.Wait()
	var err error
	if p.vdec != nil {
		p.vdec.close()
	}
	if p.vsink != nil {
		err = p.vsink.close()
	}
	if p.adec != nil {
		p.adec.close()
	}
	return err
}

// wallClock is the clock of playback without sound.
type wallClock struct {
	running bool
	base    time.Duration
	since   time.Time
}

func (w *wallClock) at(t time.Time) time.Duration {
	if !w.running {
		return w.base
	}
	return w.base + t.Sub(w.since)
}

func (w *wallClock) start(now time.Time) {
	if !w.running {
		w.running, w.since = true, now
	}
}

func (w *wallClock) stop(now time.Time) {
	if w.running {
		w.base, w.running = w.at(now), false
	}
}

func (w *wallClock) set(pos time.Duration, now time.Time) { w.base, w.since = pos, now }
