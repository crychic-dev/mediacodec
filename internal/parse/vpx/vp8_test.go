package vpx

import "testing"

func TestVP8FirstPartitionLimits(t *testing.T) {
	var state VP8State
	key := append([]byte{0x10, 2, 0, 0x9d, 1, 0x2a, 64, 0, 64, 0}, make([]byte, 16)...)
	for n := 0; n < len(key); n++ {
		if _, err := state.Parse(key[:n]); err != ErrInvalid {
			t.Errorf("prefix %d: %v", n, err)
		}
	}
	f, err := state.Parse(key)
	if err != nil || f.Partitions != 2 || !f.RefreshLast || f.Range < 128 || f.Count > 7 {
		t.Fatalf("first partition: %v, partitions %d, range %d count %d", err, f.Partitions, f.Range, f.Count)
	}
	before := state
	key[1] = 0
	key[0] = 0x30
	if _, err := state.Parse(key); err != ErrInvalid || state != before {
		t.Fatal("accepted exhausted boolean decoder or changed state")
	}
	f.Partitions = 9
	if err := f.partitions(key, 1); err != ErrInvalid {
		t.Fatal("accepted truncated size table")
	}
	f.Partitions = 3
	key[11] = 255
	if err := f.partitions(key, 1); err != ErrInvalid {
		t.Fatal("accepted overflowing token partition")
	}
}
