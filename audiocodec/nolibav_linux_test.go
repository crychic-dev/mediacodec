//go:build linux && !android && mediacodec_nolibav

package audiocodec

import (
	"slices"
	"testing"

	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
)

// TestNoLibavcodec checks that the build tag mediacodec_nolibav leaves
// libavcodec out of the platform backends.
func TestNoLibavcodec(t *testing.T) {
	var names []string
	for _, b := range codec.AudioBackends() {
		names = append(names, b.Name())
	}
	if want := []string{"libopus", "fdk-aac"}; !slices.Equal(names, want) {
		t.Errorf("platform backends %v, want %v", names, want)
	}
}
