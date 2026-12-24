package player

import (
	"context"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crychic-dev/mediacodec/audio"
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
)

// beep is a 1 kHz tone for the first 100 ms of every second, so that the
// position of a sound in the output can be checked against its time in
// the file.
const beep = "aevalsrc=0.5*sin(2*PI*1000*t)*lt(mod(t\\,1)\\,0.1):s=48000"

var fixtures struct {
	once sync.Once
	dir  string
	mu   sync.Mutex
	made map[string]string
}

func TestMain(m *testing.M) {
	code := m.Run()
	if fixtures.dir != "" {
		os.RemoveAll(fixtures.dir)
	}
	os.Exit(code)
}

// fixture generates a file with ffmpeg once per test run. Encoders that
// ffmpeg lacks skip the test.
func fixture(t *testing.T, name string, encoders []string, args ...string) string {
	t.Helper()
	testutil.RequireFFmpeg(t)
	for _, e := range encoders {
		if !testutil.HasEncoder(t, e) {
			t.Skipf("ffmpeg has no %s encoder", e)
		}
	}
	fixtures.once.Do(func() {
		dir, err := os.MkdirTemp("", "player-fixtures-")
		if err != nil {
			panic(err)
		}
		fixtures.dir, fixtures.made = dir, map[string]string{}
	})
	fixtures.mu.Lock()
	defer fixtures.mu.Unlock()
	if p, ok := fixtures.made[name]; ok {
		return p
	}
	path := filepath.Join(fixtures.dir, name)
	full := append([]string{"-hide_banner", "-loglevel", "error", "-y"}, args...)
	full = append(full, path)
	if out, err := exec.Command("ffmpeg", full...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg %s: %v\n%s", strings.Join(full, " "), err, out)
	}
	fixtures.made[name] = path
	return path
}

func videoInput(size string) []string {
	return []string{"-f", "lavfi", "-i", "testsrc2=size=" + size + ":rate=30"}
}

func vp9() []string {
	return []string{"-c:v", "libvpx-vp9", "-deadline", "realtime", "-cpu-used", "8", "-g", "30", "-keyint_min", "30", "-pix_fmt", "yuv420p"}
}

// webmAV is VP9 and Opus, 3 s, a keyframe every second.
func webmAV(t *testing.T) string {
	args := append(videoInput("160x120"), "-f", "lavfi", "-i", beep, "-t", "3")
	args = append(args, vp9()...)
	args = append(args, "-c:a", "libopus", "-b:a", "96k")
	return fixture(t, "av.webm", []string{"libvpx-vp9", "libopus"}, args...)
}

func webmVideoOnly(t *testing.T) string {
	args := append(videoInput("160x120"), "-t", "3")
	args = append(args, vp9()...)
	return fixture(t, "video.webm", []string{"libvpx-vp9"}, args...)
}

func oggVoice(t *testing.T) string {
	return fixture(t, "voice.ogg", []string{"libopus"}, "-f", "lavfi", "-i", beep, "-t", "2", "-ac", "1", "-c:a", "libopus", "-b:a", "48k")
}

// audioFixture makes a 2 s mono file of the tone with the given encoder.
func audioFixture(name, encoder string, args ...string) func(*testing.T) string {
	return func(t *testing.T) string {
		full := append([]string{"-f", "lavfi", "-i", beep, "-t", "2", "-ac", "1"}, args...)
		return fixture(t, name, []string{encoder}, full...)
	}
}

func m4aVoice(t *testing.T) string {
	requireAAC(t)
	return fixture(t, "voice.m4a", nil, "-f", "lavfi", "-i", beep, "-t", "2", "-ac", "1", "-ar", "44100", "-c:a", "aac", "-b:a", "96k")
}

func mp4AV(t *testing.T) string {
	requireAAC(t)
	args := append(videoInput("160x120"), "-f", "lavfi", "-i", beep, "-t", "3",
		"-c:v", "libx264", "-preset", "veryfast", "-g", "30", "-bf", "2", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "96k")
	return fixture(t, "av.mp4", []string{"libx264"}, args...)
}

func requireAAC(t *testing.T) {
	t.Helper()
	dec, err := audio.NewDecoder(context.Background(), audio.Format{Codec: audio.AAC, SampleRate: 48000, Channels: 2})
	if err != nil {
		t.Skipf("no AAC decoder on this machine: %v", err)
	}
	dec.Close()
}

// fakeClock is a clock the test moves.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// fakeDevice plays what the test renders with a fixed latency: a frame
// reaches it latency after ReadAudio returned it.
type fakeDevice struct {
	clk      *fakeClock
	rate     int
	latency  time.Duration
	mu       sync.Mutex
	rendered int64
}

func (d *fakeDevice) Position() (int64, time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return max(d.rendered-fromDuration(d.latency, int64(d.rate)), 0), d.clk.Now()
}

func (d *fakeDevice) Latency() time.Duration { return d.latency }

const (
	outRate = 48000
	outCh   = 2
	step    = 10 * time.Millisecond
)

// sim drives a player as an audio thread and a display would, on the
// fake clock, in steps of 10 ms. Before each step it waits (in real time)
// until the decoders are ahead, so the run does not depend on how fast
// the machine decodes.
type sim struct {
	t   *testing.T
	p   *Player
	clk *fakeClock
	dev *fakeDevice
	// out is everything the device played, channel 0, and played the
	// presentation time of each of its frames as the player reported it
	// when the frame was rendered.
	out    []float32
	cur    *Frame
	shown  []shownFrame
	noWait bool
	// held is the number of native frames the test holds besides cur.
	held int
}

type shownFrame struct {
	at  time.Time
	pts time.Duration
	pos time.Duration
}

func openSim(t *testing.T, path string, opts ...Option) *sim {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	return openSimReader(t, f, st.Size(), opts...)
}

func openSimReader(t *testing.T, r interface {
	ReadAt([]byte, int64) (int, error)
}, size int64, opts ...Option) *sim {
	t.Helper()
	clk := newFakeClock()
	opts = append([]Option{WithClock(clk), WithAudioOutput(outRate, outCh)}, opts...)
	p, err := Open(context.Background(), r, size, opts...)
	if err != nil {
		t.Fatal(err)
	}
	s := &sim{t: t, p: p, clk: clk, dev: &fakeDevice{clk: clk, rate: outRate, latency: 30 * time.Millisecond}}
	p.SetAudioDevice(s.dev)
	t.Cleanup(func() {
		s.cur.Release()
		p.Close()
	})
	return s
}

// ready reports whether the decoders hold what the next step needs.
func (s *sim) ready() bool {
	p := s.p
	epoch := p.epoch.Load()
	if a := p.audio; a != nil {
		m := a.eof.Load()
		eof := m != nil && m.epoch == epoch
		need := fromDuration(step, outRate)
		if a.waiting.Load() {
			need = a.threshold
		}
		if a.ring.tl.Load().epoch != epoch || !eof && a.ring.fill() < need {
			return false
		}
	}
	if v := p.vdec; v != nil {
		p.mu.Lock()
		until := p.positionLocked(s.clk.Now().Add(2 * step))
		p.mu.Unlock()
		v.q.mu.Lock()
		n := len(v.q.items)
		ok := v.q.epoch == epoch && (v.q.eof != nil || n >= v.q.limit || n > 0 && v.q.items[n-1].PTS >= until ||
			v.tokens != nil && n+s.held == codec.NativeFramesLent)
		v.q.mu.Unlock()
		if !ok {
			return false
		}
	}
	return true
}

func (s *sim) settle() {
	s.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !s.ready() {
		if err := s.p.State().Err; err != nil {
			s.t.Fatalf("playback failed: %v", err)
		}
		if time.Now().After(deadline) {
			s.t.Fatal("the decoders did not catch up within 30 s")
		}
		time.Sleep(time.Millisecond)
	}
}

// run plays for d of fake time.
func (s *sim) run(d time.Duration) {
	s.t.Helper()
	buf := make([]float32, int(fromDuration(step, outRate))*outCh)
	for elapsed := time.Duration(0); elapsed < d; elapsed += step {
		if !s.noWait {
			s.settle()
		}
		s.p.ReadAudio(buf)
		s.dev.mu.Lock()
		s.dev.rendered += int64(len(buf) / outCh)
		s.dev.mu.Unlock()
		for i := 0; i < len(buf); i += outCh {
			s.out = append(s.out, buf[i])
		}
		s.clk.advance(step)
		s.frame()
	}
}

// frame asks for the picture of the current time, as a display would.
func (s *sim) frame() {
	now := s.clk.Now()
	if f := s.p.VideoFrame(now); f != nil {
		s.cur.Release()
		s.cur = f
	}
	if s.cur != nil {
		s.p.mu.Lock()
		pos := s.p.positionLocked(now)
		s.p.mu.Unlock()
		s.shown = append(s.shown, shownFrame{at: now, pts: s.cur.PTS, pos: pos})
	}
}

// devicePlayed returns the frame index of the device output at which the
// tone that starts after from begins, or -1.
func onset(out []float32, from int) int {
	quiet := 0
	for i := max(from, 0); i < len(out); i++ {
		if math.Abs(float64(out[i])) > 0.1 {
			if quiet >= 240 {
				return i
			}
			quiet = 0
			continue
		}
		quiet++
	}
	return -1
}

// rendered position: the device played output frame i at fake time
// start + i/rate + latency.
func (s *sim) playedAt(start time.Time, i int) time.Time {
	return start.Add(toDuration(int64(i), outRate) + s.dev.latency)
}

func (s *sim) positionAt(at time.Time) time.Duration {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	return s.p.positionLocked(at)
}

func near(got, want, tol time.Duration) bool { return (got - want).Abs() <= tol }

const frameDur = time.Second / 30

// checkSync checks that every picture shown is the one whose interval
// holds the clock.
func checkSync(t *testing.T, shown []shownFrame) {
	t.Helper()
	for _, f := range shown {
		if f.pos < f.pts-time.Millisecond || f.pos >= f.pts+frameDur+time.Millisecond {
			t.Fatalf("at %s the clock is at %s but the picture shown is %s", f.at.Format("15:04:05.000"), f.pos, f.pts)
		}
	}
}

func TestAVSync(t *testing.T) {
	for _, tc := range []struct {
		name string
		path func(*testing.T) string
	}{
		{"webm-vp9-opus", webmAV},
		{"mp4-h264-aac", mp4AV},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openSim(t, tc.path(t))
			if s.p.Info().Audio == nil || s.p.Info().Video == nil {
				t.Fatalf("expected audio and video, got %+v", s.p.Info())
			}
			s.settle()
			start := s.clk.Now()
			s.p.Play()
			s.run(2500 * time.Millisecond)
			checkSync(t, s.shown)
			// The tone of second k must be heard when the clock says k.
			from := 0
			for k := 1; k <= 2; k++ {
				i := onset(s.out, from)
				if i < 0 {
					t.Fatalf("no tone for second %d", k)
				}
				pos := s.positionAt(s.playedAt(start, i))
				if !near(pos, time.Duration(k)*time.Second, 5*time.Millisecond) {
					t.Fatalf("tone %d heard at clock %s", k, pos)
				}
				from = i + 4800
			}
		})
	}
}

func TestSeekAccurate(t *testing.T) {
	s := openSim(t, webmAV(t))
	s.settle()
	// Before the first Play, between keyframes (they are 1 s apart).
	target := 1250 * time.Millisecond
	s.p.Seek(target)
	if pos := s.p.State().Position; pos != target {
		t.Fatalf("position after seek %s, want %s", pos, target)
	}
	s.settle()
	s.frame()
	if s.cur == nil || !near(s.cur.PTS, 37*frameDur, time.Millisecond) {
		t.Fatalf("picture after seek to %s: %v", target, s.cur)
	}
	start := s.clk.Now()
	s.p.Play()
	s.run(time.Second)
	checkSync(t, s.shown)
	i := onset(s.out, 0)
	if i < 0 {
		t.Fatal("no tone after the seek")
	}
	// The sound starts with the sample at the target, so the tone of
	// second 2 begins 750 ms into it.
	if got := toDuration(int64(i), outRate); !near(got, 750*time.Millisecond, 5*time.Millisecond) {
		t.Fatalf("tone 2 starts %s into the sound after a seek to %s", got, target)
	}
	if pos := s.positionAt(s.playedAt(start, i)); !near(pos, 2*time.Second, 5*time.Millisecond) {
		t.Fatalf("tone 2 heard at clock %s", pos)
	}

	// While playing, backwards.
	s.p.Seek(400 * time.Millisecond)
	s.out, s.shown = nil, nil
	s.settle()
	start = s.clk.Now()
	s.run(800 * time.Millisecond)
	checkSync(t, s.shown)
	i = onset(s.out, 0)
	if i < 0 {
		t.Fatal("no tone after the second seek")
	}
	if pos := s.positionAt(s.playedAt(start, i)); !near(pos, time.Second, 5*time.Millisecond) {
		t.Fatalf("after seeking back, tone 1 heard at clock %s", pos)
	}
}

func TestPauseResume(t *testing.T) {
	s := openSim(t, webmAV(t))
	s.settle()
	s.p.Play()
	s.run(700 * time.Millisecond)
	s.p.Pause()
	if st := s.p.State(); st.Playing {
		t.Fatal("still playing after Pause")
	}
	paused := len(s.out)
	s.run(500 * time.Millisecond)
	// What was rendered before the pause still plays out; then silence.
	tail := s.out[paused:]
	for i, v := range tail {
		if v != 0 {
			t.Fatalf("sample %d after the pause is %g, want silence", i, v)
		}
	}
	held := s.p.State().Position
	if !near(held, 700*time.Millisecond, step) {
		t.Fatalf("paused at %s, want about 700ms", held)
	}
	s.run(200 * time.Millisecond)
	if pos := s.p.State().Position; pos != held {
		t.Fatalf("position moved from %s to %s while paused", held, pos)
	}
	resumed := len(s.out)
	resumeAt := s.clk.Now()
	s.p.Play()
	s.run(800 * time.Millisecond)
	checkSync(t, s.shown)
	i := onset(s.out, resumed)
	if i < 0 {
		t.Fatal("no tone after resuming")
	}
	if pos := s.positionAt(s.playedAt(resumeAt, i-resumed)); !near(pos, time.Second, 5*time.Millisecond) {
		t.Fatalf("after resuming, tone 1 heard at clock %s", pos)
	}
}

func TestEnd(t *testing.T) {
	s := openSim(t, webmAV(t))
	s.settle()
	s.p.Play()
	s.run(3500 * time.Millisecond)
	st := s.p.State()
	if !st.Ended || st.Playing {
		t.Fatalf("state after the end: %+v", st)
	}
	if !near(st.Position, st.Duration, 50*time.Millisecond) {
		t.Fatalf("ended at %s, duration %s", st.Position, st.Duration)
	}
	checkSync(t, s.shown)
	s.p.Play()
	st = s.p.State()
	if st.Ended || !st.Playing || st.Position != 0 {
		t.Fatalf("Play after the end: %+v", st)
	}
}

func TestAudioOnly(t *testing.T) {
	for _, tc := range []struct {
		name      string
		path      func(*testing.T) string
		container string
	}{
		{"ogg-opus", oggVoice, "ogg"},
		{"m4a-aac-44100", m4aVoice, "mp4"},
		{"mp3-44100", audioFixture("voice.mp3", "libmp3lame", "-ar", "44100", "-c:a", "libmp3lame", "-b:a", "128k"), "mp3"},
		{"flac", audioFixture("voice.flac", "flac", "-c:a", "flac"), "flac"},
		{"ogg-vorbis", audioFixture("voice.oga", "libvorbis", "-c:a", "libvorbis", "-f", "ogg"), "ogg"},
		{"wav-s16-22050", audioFixture("voice.wav", "pcm_s16le", "-ar", "22050", "-c:a", "pcm_s16le"), "wav"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openSim(t, tc.path(t))
			info := s.p.Info()
			if info.Container != tc.container || info.Video != nil || info.Audio == nil {
				t.Fatalf("info %+v", info)
			}
			if !near(info.Duration, 2*time.Second, 30*time.Millisecond) {
				t.Fatalf("duration %s", info.Duration)
			}
			s.settle()
			start := s.clk.Now()
			s.p.Play()
			s.run(2300 * time.Millisecond)
			i := onset(s.out, 0)
			if i < 0 {
				t.Fatal("no tone")
			}
			if pos := s.positionAt(s.playedAt(start, i)); !near(pos, time.Second, 5*time.Millisecond) {
				t.Fatalf("tone 1 heard at clock %s", pos)
			}
			if st := s.p.State(); !st.Ended {
				t.Fatalf("not ended: %+v", st)
			}
			s.p.Seek(950 * time.Millisecond)
			s.out = nil
			s.settle()
			s.p.Play() // after the end a seek leaves the player paused at the target
			s.run(200 * time.Millisecond)
			if i := onset(s.out, 0); !near(toDuration(int64(i), outRate), 50*time.Millisecond, 5*time.Millisecond) {
				t.Fatalf("after a seek to 950ms tone 1 starts at frame %d", i)
			}
		})
	}
}

func TestVideoOnly(t *testing.T) {
	s := openSim(t, webmVideoOnly(t))
	if s.p.audio != nil || s.p.Info().Audio != nil {
		t.Fatal("a file without sound has an audio clock")
	}
	s.settle()
	s.frame()
	if s.cur == nil || s.cur.PTS != 0 {
		t.Fatalf("first picture before Play: %v", s.cur)
	}
	s.p.Play()
	s.run(1200 * time.Millisecond)
	checkSync(t, s.shown)
	if pos := s.p.State().Position; !near(pos, 1200*time.Millisecond, time.Millisecond) {
		t.Fatalf("wall clock at %s after 1.2 s", pos)
	}
	s.p.Pause()
	s.run(300 * time.Millisecond)
	if pos := s.p.State().Position; !near(pos, 1200*time.Millisecond, time.Millisecond) {
		t.Fatalf("wall clock moved to %s while paused", pos)
	}
	s.p.Play()
	s.run(2 * time.Second)
	st := s.p.State()
	if !st.Ended || !near(st.Position, 3*time.Second, 40*time.Millisecond) {
		t.Fatalf("state at the end: %+v", st)
	}
	if !near(s.cur.PTS, 89*frameDur, time.Millisecond) {
		t.Fatalf("last picture %s", s.cur.PTS)
	}
}

// gatedReader blocks reads while closed, like a network that stalls.
type gatedReader struct {
	f    *os.File
	mu   sync.Mutex
	cond *sync.Cond
	shut bool
}

func (g *gatedReader) ReadAt(b []byte, off int64) (int, error) {
	g.mu.Lock()
	for g.shut {
		g.cond.Wait()
	}
	g.mu.Unlock()
	return g.f.ReadAt(b, off)
}

func (g *gatedReader) set(shut bool) {
	g.mu.Lock()
	g.shut = shut
	g.mu.Unlock()
	g.cond.Broadcast()
}

func TestBufferingSlowReader(t *testing.T) {
	path := webmAV(t)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	g := &gatedReader{f: f}
	g.cond = sync.NewCond(&g.mu)
	s := openSimReader(t, g, st.Size())
	t.Cleanup(func() { g.set(false) })
	s.settle()
	if s.p.State().Buffering {
		t.Fatal("buffering with data decoded")
	}
	g.set(true)
	s.p.Play()
	s.noWait = true
	// The ring holds 500 ms; after that the sound runs dry.
	s.run(800 * time.Millisecond)
	st1 := s.p.State()
	if !st1.Buffering || !st1.Playing {
		t.Fatalf("state with the reader stalled: %+v", st1)
	}
	s.run(200 * time.Millisecond)
	if pos := s.p.State().Position; pos != st1.Position {
		t.Fatalf("position moved from %s to %s while buffering", st1.Position, pos)
	}
	g.set(false)
	s.noWait = false
	s.run(500 * time.Millisecond)
	st2 := s.p.State()
	if st2.Buffering || st2.Position <= st1.Position+300*time.Millisecond {
		t.Fatalf("state after the reader recovered: %+v (stalled at %s)", st2, st1.Position)
	}
}

func TestNoGoroutineLeak(t *testing.T) {
	paths := []string{webmAV(t), webmVideoOnly(t), oggVoice(t)}
	before := goroutines()
	for _, path := range paths {
		func() {
			s := openSim(t, path)
			s.settle()
			s.p.Play()
			s.run(300 * time.Millisecond)
			s.p.Seek(time.Second)
			s.run(100 * time.Millisecond)
			s.cur.Release()
			s.cur = nil
			if err := s.p.Close(); err != nil {
				t.Fatal(err)
			}
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for goroutines() > before {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines before, %d after Close", before, goroutines())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOpenErrors(t *testing.T) {
	r := strings.NewReader("this is not a media file")
	if _, err := Open(context.Background(), r, r.Size()); !errors.Is(err, ErrUnknownFormat) {
		t.Fatalf("Open of text: %v", err)
	}
	if _, err := Open(context.Background(), r, r.Size(), WithAudioOutput(48000, 6)); err == nil {
		t.Fatal("six output channels accepted")
	}
	path := oggVoice(t)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	if _, err := Open(context.Background(), f, st.Size(), WithAudioOutput(0, 0)); !errors.Is(err, ErrNoStream) {
		t.Fatalf("Open of a voice message without audio output: %v", err)
	}
}

func TestMIMEHint(t *testing.T) {
	saved := containers
	t.Cleanup(func() { containers = saved })
	var opened []string
	fake := func(name string, sniffs bool, mimes ...string) containerFormat {
		return containerFormat{name: name, mimes: mimes, sniff: func([]byte) bool { return sniffs },
			open: func(io.ReaderAt, int64) (*media, error) {
				opened = append(opened, name)
				if name == "broken" {
					return nil, errors.New("not this one")
				}
				return &media{}, nil
			}}
	}
	containers = []containerFormat{fake("a", false, "audio/a"), fake("broken", true), fake("b", false, "audio/b")}
	r := strings.NewReader("data")
	m, err := openMedia(r, r.Size(), "audio/B; codecs=x")
	if err != nil || m.container != "b" || strings.Join(opened, ",") != "broken,b" {
		t.Fatalf("container %v, err %v, tried %v", m, err, opened)
	}
	opened = nil
	if _, err := openMedia(r, r.Size(), ""); !errors.Is(err, ErrUnknownFormat) || strings.Join(opened, ",") != "broken" {
		t.Fatalf("without a MIME type: err %v, tried %v", err, opened)
	}
}

func TestADTSSeek(t *testing.T) {
	requireAAC(t)
	path := fixture(t, "voice.aac", nil, "-f", "lavfi", "-i", beep, "-t", "2", "-c:a", "aac", "-f", "adts")
	s := openSim(t, path, WithMIME("audio/aac"))
	if c := s.p.Info().Container; c != "adts" {
		t.Fatalf("container %q", c)
	}
	s.p.Seek(1500 * time.Millisecond)
	s.settle()
	s.p.Play()
	s.run(300 * time.Millisecond)
	if pos := s.p.State().Position; !near(pos, 1500*time.Millisecond+300*time.Millisecond-s.dev.latency, 2*step) {
		t.Fatalf("position %s after seeking an ADTS stream", pos)
	}
}

func TestFormats(t *testing.T) {
	for _, tc := range []struct {
		name     string
		encoders []string
		args     []string
		aac      bool
	}{
		{"h264-aac.mp4", []string{"libx264"}, []string{"-c:v", "libx264", "-g", "30", "-c:a", "aac"}, true},
		{"hevc-aac.mp4", []string{"libx265"}, []string{"-c:v", "libx265", "-tag:v", "hvc1", "-x265-params", "log-level=error:keyint=30", "-c:a", "aac"}, true},
		{"av1-opus.mp4", []string{"libsvtav1", "libopus"}, []string{"-c:v", "libsvtav1", "-g", "30", "-c:a", "libopus"}, false},
		{"vp8-opus.webm", []string{"libvpx", "libopus"}, []string{"-c:v", "libvpx", "-g", "30", "-c:a", "libopus"}, false},
		{"av1-opus.webm", []string{"libsvtav1", "libopus"}, []string{"-c:v", "libsvtav1", "-g", "30", "-c:a", "libopus"}, false},
		{"vp9-vorbis.webm", []string{"libvpx-vp9", "libvorbis"}, []string{"-c:v", "libvpx-vp9", "-deadline", "realtime", "-g", "30", "-c:a", "libvorbis"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.aac {
				requireAAC(t)
			}
			args := append(videoInput("160x120"), "-f", "lavfi", "-i", beep, "-t", "1.5", "-pix_fmt", "yuv420p")
			args = append(args, tc.args...)
			s := openSim(t, fixture(t, tc.name, tc.encoders, args...))
			info := s.p.Info()
			if info.Video == nil || info.Audio == nil {
				t.Fatalf("info %+v", info)
			}
			s.settle()
			s.p.Play()
			s.run(1700 * time.Millisecond)
			checkSync(t, s.shown)
			if st := s.p.State(); !st.Ended || st.Err != nil {
				t.Fatalf("state %+v", st)
			}
			t.Logf("%s: video %s by %s, audio %s by %s", tc.name, info.Video.Codec, info.Video.Decoder.Name, info.Audio.Codec, info.Audio.Decoder.Name)
		})
	}
}

func TestVolume(t *testing.T) {
	s := openSim(t, oggVoice(t))
	s.settle()
	s.p.SetVolume(0.5)
	s.p.Play()
	s.run(200 * time.Millisecond)
	peak := float32(0)
	for _, v := range s.out {
		peak = max(peak, float32(math.Abs(float64(v))))
	}
	if peak < 0.2 || peak > 0.3 {
		t.Fatalf("peak %g at half volume, tone at 0.5", peak)
	}
	s.p.SetMuted(true)
	n := len(s.out)
	s.run(100 * time.Millisecond)
	for _, v := range s.out[n:] {
		if v != 0 {
			t.Fatalf("sample %g while muted", v)
		}
	}
}

func goroutines() int { return runtime.NumGoroutine() }
