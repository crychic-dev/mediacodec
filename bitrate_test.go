package mediacodec

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/crychic-dev/mediacodec/internal/codec"
)

// lagSession codes every frame into a packet with the frame's PTS, one
// frame late (the last one comes out on Flush), like an encoder with a
// frame of look-ahead.
type lagSession struct {
	id      int
	native  bool
	bitrate int
	held    *Packet
	out     []Packet
	flushed bool
	closed  bool
}

func (s *lagSession) Send(_ context.Context, f *Frame) error {
	if s.held != nil {
		s.out = append(s.out, *s.held)
	}
	s.held = &Packet{PTS: f.PTS, Keyframe: f.ForceKeyframe, Data: []byte{byte(s.id)}}
	s.flushed = false
	return nil
}

func (s *lagSession) Receive(context.Context) (Packet, error) {
	if len(s.out) > 0 {
		p := s.out[0]
		s.out = s.out[1:]
		return p, nil
	}
	if s.flushed {
		return Packet{}, io.EOF
	}
	return Packet{}, ErrAgain
}

func (s *lagSession) Flush(context.Context) error {
	if s.held != nil {
		s.out = append(s.out, *s.held)
		s.held = nil
	}
	s.flushed = true
	return nil
}

func (s *lagSession) Close() error { s.closed = true; return nil }

func (s *lagSession) SetBitrate(bps int) error {
	if !s.native {
		return ErrUnsupported
	}
	s.bitrate = bps
	return nil
}

func (s *lagSession) Backend() BackendInfo {
	return BackendInfo{Name: "lag", Device: string(rune('0' + s.id))}
}

// sessionBackend opens lagSessions and records their configurations.
type sessionBackend struct {
	namedBackend
	native   bool
	failNext bool
	asked    []codec.EncoderConfig
	sessions []*lagSession
}

func (b *sessionBackend) NewEncoder(_ context.Context, cfg codec.EncoderConfig) (codec.Encoder, error) {
	b.asked = append(b.asked, cfg)
	if b.failNext && len(b.sessions) > 0 {
		return nil, &BackendError{Backend: b.Name(), Op: "open", Status: -1}
	}
	s := &lagSession{id: len(b.sessions), native: b.native, bitrate: cfg.Bitrate}
	b.sessions = append(b.sessions, s)
	return s, nil
}

func openLag(t *testing.T, b *sessionBackend) Encoder {
	t.Helper()
	cfg := codec.EncoderConfig{Codec: H264, Width: 64, Height: 48, InputFormat: NV12, TimeScale: DefaultTimeScale, RateControl: CBR, Bitrate: 1_000_000}
	enc, err := newEncoder(context.Background(), platformOnly(b), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

func sendPTS(t *testing.T, enc Encoder, pts ...int64) {
	t.Helper()
	for _, p := range pts {
		if err := enc.Send(context.Background(), &Frame{PTS: p}); err != nil {
			t.Fatal(err)
		}
	}
}

func receiveAll(enc Encoder) []Packet {
	var out []Packet
	for {
		p, err := enc.Receive(context.Background())
		if err != nil {
			return out
		}
		out = append(out, p)
	}
}

// TestSetBitrateNative checks that a backend that changes the target of a
// running session keeps it.
func TestSetBitrateNative(t *testing.T) {
	b := &sessionBackend{namedBackend: "lag", native: true}
	enc := openLag(t, b)
	if err := enc.SetBitrate(500_000); err != nil {
		t.Fatal(err)
	}
	if len(b.sessions) != 1 || b.sessions[0].bitrate != 500_000 {
		t.Errorf("sessions %d, bitrate %d; want the one session at 500000", len(b.sessions), b.sessions[0].bitrate)
	}
}

// TestSetBitrateReopens checks the switch to a new session: the running
// one encodes until the next frame, its last packets come out first, and
// the new session starts with a keyframe.
func TestSetBitrateReopens(t *testing.T) {
	ctx := context.Background()
	b := &sessionBackend{namedBackend: "lag"}
	enc := openLag(t, b)
	sendPTS(t, enc, 0, 1, 2)
	if err := enc.SetBitrate(2_000_000); err != nil {
		t.Fatal(err)
	}
	if len(b.asked) != 2 || b.asked[1].Bitrate != 2_000_000 || b.asked[1].RateControl != CBR {
		t.Fatalf("backend was asked %+v, want a second CBR session at 2000000", b.asked)
	}
	if old := b.sessions[0]; old.closed {
		t.Fatal("the running session was closed before the next frame")
	}
	sendPTS(t, enc, 3, 4)
	if !b.sessions[0].closed {
		t.Error("the replaced session is still open")
	}
	if err := enc.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	got := receiveAll(enc)
	want := []struct {
		pts     int64
		session byte
		key     bool
	}{{0, 0, false}, {1, 0, false}, {2, 0, false}, {3, 1, true}, {4, 1, false}}
	if len(got) != len(want) {
		t.Fatalf("got %d packets, want %d", len(got), len(want))
	}
	for i, w := range want {
		if p := got[i]; p.PTS != w.pts || p.Data[0] != w.session || p.Keyframe != w.key {
			t.Errorf("packet %d: PTS %d from session %d key %v, want %d from %d key %v", i, p.PTS, p.Data[0], p.Keyframe, w.pts, w.session, w.key)
		}
	}
	if d := enc.Backend().Device; d != "1" {
		t.Errorf("Backend().Device = %q, want the new session's", d)
	}
}

// TestSetBitrateKeepsSessionOnFailure checks that a session that does not
// open leaves the running one as it is.
func TestSetBitrateKeepsSessionOnFailure(t *testing.T) {
	b := &sessionBackend{namedBackend: "lag", failNext: true}
	enc := openLag(t, b)
	sendPTS(t, enc, 0)
	var be *BackendError
	if err := enc.SetBitrate(2_000_000); !errors.As(err, &be) {
		t.Fatalf("err = %v, want the backend's failure", err)
	}
	sendPTS(t, enc, 1)
	if b.sessions[0].closed || len(b.sessions) != 1 {
		t.Error("the running session did not survive the failed switch")
	}
	if err := enc.SetBitrate(0); err == nil || errors.Is(err, ErrUnsupported) {
		t.Errorf("SetBitrate(0) = %v, want a range error", err)
	}
}
