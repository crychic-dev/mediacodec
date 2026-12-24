//go:build (linux || darwin || windows) && (amd64 || arm64)

package mediacodec

import (
	"context"
	"slices"
	"testing"

	"github.com/crychic-dev/mediacodec/internal/codec"
)

// TestBackendsEnvSelectsDav1d checks that dav1d is the Go backend after
// govpx and that MEDIACODEC_BACKENDS selects it alone for AV1 decoding.
func TestBackendsEnvSelectsDav1d(t *testing.T) {
	var names []string
	for _, b := range codec.GoBackends() {
		names = append(names, b.Name())
	}
	want := []string{"govpx", "dav1d"}
	for _, name := range []string{"openh264", "libde265"} {
		if slices.Contains(names, name) {
			want = append(want, name)
		}
	}
	if !slices.Equal(names, want) {
		t.Fatalf("Go backends %v, want %v", names, want)
	}
	t.Setenv(backendsEnv, "dav1d")
	ctx := context.Background()
	caps, err := Probe(ctx)
	if err != nil || len(caps) != 1 || caps[0] != (Capability{Backend: "dav1d", Codec: AV1, Direction: Decode, MaxWidth: 8192, MaxHeight: 8192}) {
		t.Fatalf("Probe = %+v, %v; want dav1d's AV1 decoding", caps, err)
	}
	dec, err := NewDecoder(ctx, AV1, WithOutputFormat(RGBA))
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()
	if b := dec.Backend(); b.Name != "dav1d" || b.Hardware {
		t.Errorf("decoder backend %+v, want dav1d in software", b)
	}
	if _, err := NewEncoder(ctx, AV1, 64, 48); !isRefusal(err, "dav1d", "only av1 decoding is implemented") {
		t.Errorf("AV1 encoder with dav1d alone: %v, want dav1d's refusal", err)
	}
}
