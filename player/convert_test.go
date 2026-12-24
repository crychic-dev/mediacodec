package player

import (
	"math"
	"testing"
)

// TestConverterResample feeds a 1 kHz sine at 44.1 kHz in uneven chunks and
// checks the 48 kHz output against the same sine computed directly.
func TestConverterResample(t *testing.T) {
	const in, out, seconds = 44100, 48000, 1
	src := make([]float32, in*seconds)
	for i := range src {
		src[i] = float32(math.Sin(2 * math.Pi * 1000 * float64(i) / in))
	}
	c := newConverter(in, 1, out, 2)
	var got []float32
	for off, n := 0, 1; off < len(src); off, n = off+n, n%997+13 {
		got = append(got, c.convert(src[off:min(off+n, len(src))])...)
	}
	got = append(got, c.flush()...)
	if frames := len(got) / 2; frames != out*seconds {
		t.Fatalf("%d output frames for %d s, want %d", frames, seconds, out*seconds)
	}
	var worst float64
	for i := 0; i < len(got)/2-2; i++ {
		want := math.Sin(2 * math.Pi * 1000 * float64(i) / out)
		if got[2*i] != got[2*i+1] {
			t.Fatalf("frame %d: mono spread unevenly: %g %g", i, got[2*i], got[2*i+1])
		}
		worst = max(worst, math.Abs(float64(got[2*i])-want))
	}
	if worst > 2e-3 {
		t.Fatalf("largest error %g", worst)
	}
}

func TestMixMatrix(t *testing.T) {
	// 5.1 to stereo: the low-frequency channel is left out and no row can
	// clip.
	m := mixMatrix(6, 2)
	for row := 0; row < 2; row++ {
		var sum float32
		for _, w := range m[row*6 : row*6+6] {
			sum += w
		}
		if sum > 1.0001 || m[row*6+3] != 0 {
			t.Fatalf("row %d: %v", row, m[row*6:row*6+6])
		}
	}
	if m := mixMatrix(2, 1); m[0] != 0.5 || m[1] != 0.5 {
		t.Fatalf("stereo to mono: %v", m)
	}
}
