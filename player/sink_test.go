package player

import (
	"bytes"
	"context"
	"errors"
	"github.com/crychic-dev/mediacodec/container/annexb"
	mediacodec "github.com/crychic-dev/mediacodec/video"
	"os"
	"sync"
	"testing"
	"time"
)

type recordedPacket struct {
	data     []byte
	pts      time.Duration
	keyframe bool
	epoch    int
}

type fakeVideoSink struct {
	mu           sync.Mutex
	configureErr error
	configured   bool
	cfg          VideoSinkConfig
	packets      []recordedPacket
	presents     []time.Duration
	flushes      int
	closes       int

	// blockAfter blocks SubmitPacket once len(packets) >= blockAfter (when > 0)
	// until ctx is cancelled.
	blockAfter int
	blocked    chan struct{}
	unblocked  chan struct{}
}

func (s *fakeVideoSink) Configure(_ context.Context, cfg VideoSinkConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.configureErr != nil {
		return s.configureErr
	}
	s.configured = true
	s.cfg = cfg
	return nil
}

func (s *fakeVideoSink) SubmitPacket(ctx context.Context, data []byte, pts time.Duration, keyframe bool) error {
	s.mu.Lock()
	shouldBlock := s.blockAfter > 0 && len(s.packets) >= s.blockAfter
	blockedCh := s.blocked
	unblockedCh := s.unblocked
	s.mu.Unlock()

	if shouldBlock {
		if blockedCh != nil {
			select {
			case blockedCh <- struct{}{}:
			default:
			}
		}
		<-ctx.Done()
		if unblockedCh != nil {
			select {
			case unblockedCh <- struct{}{}:
			default:
			}
		}
		return ctx.Err()
	}

	s.mu.Lock()
	s.packets = append(s.packets, recordedPacket{
		data:     append([]byte(nil), data...),
		pts:      pts,
		keyframe: keyframe,
		epoch:    s.flushes,
	})
	s.mu.Unlock()
	return nil
}

func (s *fakeVideoSink) Present(mediaTime time.Duration) error {
	s.mu.Lock()
	s.presents = append(s.presents, mediaTime)
	s.mu.Unlock()
	return nil
}

func (s *fakeVideoSink) Flush() error {
	s.mu.Lock()
	s.flushes++
	s.blockAfter = 0
	s.mu.Unlock()
	return nil
}

func (s *fakeVideoSink) Close() error {
	s.mu.Lock()
	s.closes++
	s.mu.Unlock()
	return nil
}

func (s *fakeVideoSink) packetCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.packets)
}

func (s *fakeVideoSink) presentTimes() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.presents...)
}

func mp4H264Sink(t *testing.T) string {
	args := append(videoInput("160x120"), "-f", "lavfi", "-i", beep, "-t", "2",
		"-c:v", "libx264", "-preset", "veryfast", "-g", "30", "-bf", "2",
		"-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "96k")
	return fixture(t, "h264-sink.mp4", []string{"libx264"}, args...)
}

func mp4HEVCSink(t *testing.T) string {
	args := append(videoInput("160x120"), "-f", "lavfi", "-i", beep, "-t", "2",
		"-c:v", "libx265", "-tag:v", "hvc1", "-x265-params", "log-level=error:keyint=30",
		"-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "96k")
	return fixture(t, "hevc-sink.mp4", []string{"libx265"}, args...)
}

func waitSinkEOF(t *testing.T, p *Player) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if err := p.State().Err; err != nil {
			t.Fatalf("player error: %v", err)
		}
		epoch := p.epoch.Load()
		if _, _, eof, _ := p.vsink.state(epoch); eof != nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for video sink EOF")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestVideoSinkFraming(t *testing.T) {
	startCode := []byte{0, 0, 0, 1}

	t.Run("mp4-h264", func(t *testing.T) {
		sink := &fakeVideoSink{}
		s := openSim(t, mp4H264Sink(t), WithAudioOutput(0, 0), WithVideoSink(sink))
		info := s.p.Info()
		if info.Video == nil || !info.Video.ExternalSink || info.Video.Codec != mediacodec.H264 {
			t.Fatalf("unexpected video info: %+v", info.Video)
		}
		if info.Video.Decoder.Name != "" {
			t.Fatalf("expected empty local decoder when ExternalSink is true, got %+v", info.Video.Decoder)
		}

		sink.mu.Lock()
		cfg := sink.cfg
		sink.mu.Unlock()
		if cfg.Codec != mediacodec.H264 || cfg.Width != 160 || cfg.Height != 120 {
			t.Fatalf("unexpected sink cfg: %+v", cfg)
		}
		if len(cfg.CSD) != 2 {
			t.Fatalf("H.264 CSD len = %d, want 2 (SPS, PPS)", len(cfg.CSD))
		}
		if !bytes.HasPrefix(cfg.CSD[0], startCode) || !bytes.HasPrefix(cfg.CSD[1], startCode) {
			t.Fatalf("H.264 CSD missing 4-byte Annex-B start codes")
		}
		spsNALs := annexb.Split(cfg.CSD[0])
		ppsNALs := annexb.Split(cfg.CSD[1])
		if len(spsNALs) == 0 || annexb.NALUnitType(mediacodec.H264, spsNALs[0]) != annexb.H264NALSPS {
			t.Fatalf("CSD[0] does not contain H.264 SPS")
		}
		if len(ppsNALs) == 0 || annexb.NALUnitType(mediacodec.H264, ppsNALs[0]) != annexb.H264NALPPS {
			t.Fatalf("CSD[1] does not contain H.264 PPS")
		}

		waitSinkEOF(t, s.p)
		sink.mu.Lock()
		pkts := append([]recordedPacket(nil), sink.packets...)
		sink.mu.Unlock()
		if len(pkts) == 0 {
			t.Fatal("no packets submitted")
		}
		var keyframes int
		for i, pkt := range pkts {
			if !bytes.HasPrefix(pkt.data, startCode) {
				t.Fatalf("packet %d missing Annex-B start code", i)
			}
			nals := annexb.Split(pkt.data)
			if len(nals) == 0 {
				t.Fatalf("packet %d has no NAL units", i)
			}
			if pkt.keyframe {
				keyframes++
				var hasSPS, hasPPS, hasIDR bool
				for _, nal := range nals {
					switch annexb.NALUnitType(mediacodec.H264, nal) {
					case annexb.H264NALSPS:
						hasSPS = true
					case annexb.H264NALPPS:
						hasPPS = true
					case annexb.H264NALSliceIDR:
						hasIDR = true
					}
				}
				if !hasSPS || !hasPPS || !hasIDR {
					t.Fatalf("keyframe packet %d missing SPS=%v PPS=%v IDR=%v", i, hasSPS, hasPPS, hasIDR)
				}
			}
		}
		if keyframes == 0 {
			t.Fatal("expected at least one keyframe")
		}
	})

	t.Run("mp4-hevc", func(t *testing.T) {
		sink := &fakeVideoSink{}
		s := openSim(t, mp4HEVCSink(t), WithAudioOutput(0, 0), WithVideoSink(sink))
		info := s.p.Info()
		if info.Video == nil || !info.Video.ExternalSink || info.Video.Codec != mediacodec.HEVC {
			t.Fatalf("unexpected video info: %+v", info.Video)
		}

		sink.mu.Lock()
		cfg := sink.cfg
		sink.mu.Unlock()
		if len(cfg.CSD) != 1 || !bytes.HasPrefix(cfg.CSD[0], startCode) {
			t.Fatalf("HEVC CSD = %d buffers, want 1 Annex-B buffer", len(cfg.CSD))
		}
		var hasVPS, hasSPS, hasPPS bool
		for _, nal := range annexb.Split(cfg.CSD[0]) {
			switch annexb.NALUnitType(mediacodec.HEVC, nal) {
			case annexb.HEVCNALVPS:
				hasVPS = true
			case annexb.HEVCNALSPS:
				hasSPS = true
			case annexb.HEVCNALPPS:
				hasPPS = true
			}
		}
		if !hasVPS || !hasSPS || !hasPPS {
			t.Fatalf("HEVC CSD missing parameter sets: VPS=%v SPS=%v PPS=%v", hasVPS, hasSPS, hasPPS)
		}

		waitSinkEOF(t, s.p)
		sink.mu.Lock()
		pkts := append([]recordedPacket(nil), sink.packets...)
		sink.mu.Unlock()
		if len(pkts) == 0 {
			t.Fatal("no HEVC packets submitted")
		}
		for i, pkt := range pkts {
			if !bytes.HasPrefix(pkt.data, startCode) {
				t.Fatalf("HEVC packet %d missing Annex-B start code", i)
			}
			nals := annexb.Split(pkt.data)
			if len(nals) == 0 {
				t.Fatalf("HEVC packet %d has no NAL units", i)
			}
		}
	})

	t.Run("webm-vp9", func(t *testing.T) {
		sink := &fakeVideoSink{}
		s := openSim(t, webmAV(t), WithVideoSink(sink))
		info := s.p.Info()
		if info.Video == nil || !info.Video.ExternalSink || info.Video.Codec != mediacodec.VP9 {
			t.Fatalf("unexpected video info: %+v", info.Video)
		}

		sink.mu.Lock()
		cfg := sink.cfg
		sink.mu.Unlock()
		if len(cfg.CSD) != 0 {
			t.Fatalf("VP9 CSD len = %d, want 0", len(cfg.CSD))
		}

		waitSinkEOF(t, s.p)
		sink.mu.Lock()
		pkts := append([]recordedPacket(nil), sink.packets...)
		sink.mu.Unlock()
		if len(pkts) == 0 {
			t.Fatal("no VP9 packets submitted")
		}
		for i, pkt := range pkts {
			if len(pkt.data) == 0 {
				t.Fatalf("VP9 packet %d is empty", i)
			}
			if bytes.HasPrefix(pkt.data, startCode) {
				t.Fatalf("VP9 packet %d unexpectedly starts with Annex-B start code", i)
			}
		}
	})
}

func TestVideoSinkClockAndEnd(t *testing.T) {
	t.Run("audio-master-clock", func(t *testing.T) {
		sink := &fakeVideoSink{}
		s := openSim(t, webmAV(t), WithVideoSink(sink))
		s.settle()
		waitSinkEOF(t, s.p)

		// Paused: first VideoFrame presents once at 0; repeated ticks do not spam Present.
		if f := s.p.VideoFrame(s.clk.Now()); f != nil {
			t.Fatalf("VideoFrame returned %v with external sink, want nil", f)
		}
		if f := s.p.VideoFrame(s.clk.Now()); f != nil {
			t.Fatalf("VideoFrame returned %v with external sink, want nil", f)
		}
		if got := sink.presentTimes(); len(got) != 1 || got[0] != 0 {
			t.Fatalf("paused presents = %v, want [0s]", got)
		}

		s.p.Play()
		s.run(3500 * time.Millisecond)

		st := s.p.State()
		if !st.Ended || st.Playing || st.Err != nil {
			t.Fatalf("state at end: %+v", st)
		}
		presents := sink.presentTimes()
		if len(presents) < 10 {
			t.Fatalf("expected many Present calls during playback, got %d", len(presents))
		}
		for i := 1; i < len(presents); i++ {
			if presents[i] < presents[i-1] {
				t.Fatalf("Present time went backwards: %v -> %v", presents[i-1], presents[i])
			}
		}
		if last := presents[len(presents)-1]; !near(last, st.Duration, 60*time.Millisecond) {
			t.Fatalf("last Present %s, duration %s", last, st.Duration)
		}
	})

	t.Run("video-only-wall-clock", func(t *testing.T) {
		sink := &fakeVideoSink{}
		s := openSim(t, webmVideoOnly(t), WithVideoSink(sink))
		waitSinkEOF(t, s.p)

		s.p.VideoFrame(s.clk.Now())
		s.p.VideoFrame(s.clk.Now())
		if got := sink.presentTimes(); len(got) != 1 || got[0] != 0 {
			t.Fatalf("paused presents = %v, want [0s]", got)
		}

		s.p.Play()
		s.run(1200 * time.Millisecond)
		if pos := s.p.State().Position; !near(pos, 1200*time.Millisecond, time.Millisecond) {
			t.Fatalf("wall clock at %s, want ~1.2s", pos)
		}

		s.p.Pause()
		beforePause := len(sink.presentTimes())
		s.run(300 * time.Millisecond)
		if afterPause := len(sink.presentTimes()); afterPause != beforePause {
			t.Fatalf("Present called %d extra times while paused", afterPause-beforePause)
		}

		s.p.Play()
		s.run(2200 * time.Millisecond)
		st := s.p.State()
		if !st.Ended || st.Playing || st.Err != nil {
			t.Fatalf("video-only end state: %+v", st)
		}
	})
}

func TestVideoSinkSeekCancelsBlockedSubmit(t *testing.T) {
	sink := &fakeVideoSink{
		blockAfter: 2,
		blocked:    make(chan struct{}, 1),
		unblocked:  make(chan struct{}, 1),
	}
	s := openSim(t, webmAV(t), WithVideoSink(sink))

	select {
	case <-sink.blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("SubmitPacket did not reach blocked state")
	}

	target := 1250 * time.Millisecond
	s.p.Seek(target)

	select {
	case <-sink.unblocked:
	case <-time.After(5 * time.Second):
		t.Fatal("Seek did not cancel blocked SubmitPacket")
	}

	waitSinkEOF(t, s.p)

	sink.mu.Lock()
	flushes := sink.flushes
	var postSeek []recordedPacket
	for _, pkt := range sink.packets {
		if pkt.epoch == flushes {
			postSeek = append(postSeek, pkt)
		}
	}
	sink.mu.Unlock()

	if flushes != 1 {
		t.Fatalf("Flush called %d times, want 1", flushes)
	}
	if len(postSeek) == 0 {
		t.Fatal("no packets submitted after seek")
	}
	if !postSeek[0].keyframe {
		t.Fatalf("first packet after seek is not a keyframe (pts %s)", postSeek[0].pts)
	}
	if postSeek[0].pts > target {
		t.Fatalf("first keyframe after seek to %s has pts %s", target, postSeek[0].pts)
	}

	// Present while paused after seek delivers the target time once.
	s.p.VideoFrame(s.clk.Now())
	s.p.VideoFrame(s.clk.Now())
	presents := sink.presentTimes()
	if len(presents) == 0 || presents[len(presents)-1] != target {
		t.Fatalf("presents after seek = %v, want last == %s", presents, target)
	}
	if err := s.p.State().Err; err != nil {
		t.Fatalf("unexpected error after seek: %v", err)
	}
}

func TestVideoSinkFallback(t *testing.T) {
	sink := &fakeVideoSink{configureErr: errors.New("codec unsupported on hardware")}
	s := openSim(t, webmAV(t), WithVideoSink(sink))
	info := s.p.Info()
	if info.Video == nil {
		t.Fatalf("expected fallback video track, got %+v", info)
	}
	if info.Video.ExternalSink {
		t.Fatal("ExternalSink should be false after fallback")
	}
	if info.Video.Decoder.Name == "" {
		t.Fatal("expected local decoder backend after fallback")
	}
	if info.VideoErr != nil {
		t.Fatalf("unexpected VideoErr after successful fallback: %v", info.VideoErr)
	}

	s.settle()
	s.frame()
	if s.cur == nil {
		t.Fatal("expected decoded Frame from local decoder fallback")
	}
	s.p.Play()
	s.run(500 * time.Millisecond)
	if len(s.shown) == 0 {
		t.Fatal("expected frames to be shown via fallback decoder")
	}

	s.cur.Release()
	s.cur = nil
	if err := s.p.Close(); err != nil {
		t.Fatal(err)
	}
	sink.mu.Lock()
	closes := sink.closes
	sink.mu.Unlock()
	if closes != 0 {
		t.Fatalf("unactivated sink Close called %d times, want 0", closes)
	}
}

func TestVideoSinkBufferingSlowReader(t *testing.T) {
	path := webmVideoOnly(t)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	g := &gatedReader{f: f}
	g.cond = sync.NewCond(&g.mu)
	sink := &fakeVideoSink{}
	s := openSimReader(t, g, st.Size(), WithVideoSink(sink))
	t.Cleanup(func() { g.set(false) })
	waitSinkEOF(t, s.p)

	// Stall the reader and seek so the new epoch blocks in ReadPacket.
	g.set(true)
	s.p.Seek(time.Second)
	s.p.Play()
	s.noWait = true
	s.run(100 * time.Millisecond)
	st1 := s.p.State()
	if !st1.Buffering || !st1.Playing {
		t.Fatalf("state while reader stalled: %+v", st1)
	}
	s.run(200 * time.Millisecond)
	if pos := s.p.State().Position; pos != st1.Position {
		t.Fatalf("wall clock moved from %s to %s while stalled", st1.Position, pos)
	}

	g.set(false)
	waitSinkEOF(t, s.p)
	s.run(400 * time.Millisecond)
	st2 := s.p.State()
	if st2.Buffering || st2.Position <= time.Second+200*time.Millisecond {
		t.Fatalf("state after recovery: %+v", st2)
	}
	s.run(2200 * time.Millisecond)
	if end := s.p.State(); !end.Ended || end.Err != nil {
		t.Fatalf("state at end: %+v", end)
	}
}

func TestVideoSinkCloseNoLeak(t *testing.T) {
	before := goroutines()
	func() {
		sink := &fakeVideoSink{
			blockAfter: 1,
			blocked:    make(chan struct{}, 1),
			unblocked:  make(chan struct{}, 1),
		}
		s := openSim(t, webmAV(t), WithVideoSink(sink))
		select {
		case <-sink.blocked:
		case <-time.After(5 * time.Second):
			t.Fatal("SubmitPacket did not block")
		}
		if err := s.p.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		sink.mu.Lock()
		closes := sink.closes
		sink.mu.Unlock()
		if closes != 1 {
			t.Fatalf("sink.Close called %d times, want 1", closes)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for goroutines() > before {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines before, %d after Close", before, goroutines())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
