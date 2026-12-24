package vorbis_test

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"github.com/crychic-dev/mediacodec/mediaformat"
	"github.com/crychic-dev/mediacodec/mediaformat/vorbis"
)

func TestXiphLacing(t *testing.T) {
	packets := [][]byte{bytes.Repeat([]byte{1}, 30), bytes.Repeat([]byte{3}, 600), bytes.Repeat([]byte{5}, 3000)}
	b := vorbis.JoinXiph(packets...)
	if b[0] != 2 || len(b) != 1+1+3+30+600+3000 {
		t.Fatalf("lacing of %d bytes", len(b))
	}
	got, err := vorbis.SplitXiph(b)
	if err != nil || !slices.EqualFunc(got, packets, bytes.Equal) {
		t.Fatalf("split: %v", err)
	}
	for _, bad := range [][]byte{nil, {2, 255}, {1, 9, 1}} {
		if _, err := vorbis.SplitXiph(bad); !errors.Is(err, mediaformat.ErrInvalidData) {
			t.Errorf("% x: %v, want ErrInvalidData", bad, err)
		}
	}
}

func TestParseHeadersRejects(t *testing.T) {
	ident := append([]byte("\x01vorbis"), make([]byte, 23)...)
	if _, err := vorbis.ParseHeaders(ident, []byte("\x05vorbis")); !errors.Is(err, mediaformat.ErrInvalidData) {
		t.Errorf("zero channels: %v", err)
	}
	if _, err := vorbis.ParseHeaders([]byte("OpusHead"), nil); !errors.Is(err, mediaformat.ErrInvalidData) {
		t.Errorf("not vorbis: %v", err)
	}
}
