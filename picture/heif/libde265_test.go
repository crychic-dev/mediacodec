//go:build (linux || darwin || windows) && (amd64 || arm64) && !mediacodec_nolibde265

package heif_test

import (
	"testing"

	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
	"github.com/crychic-dev/mediacodec/picture/heif"
)

// main.heic is the first IDR of two 64x48 testsrc2 frames encoded by
// libx265 (bframes=0:info=0), packaged with imageitem.hevcItem and writeFile.
func TestDecodeMainWithoutHardware(t *testing.T) {
	t.Setenv("MEDIACODEC_BACKENDS", "libde265")
	data := testutil.ReadFile(t, "testdata/main.heic")
	img, info, err := heif.DecodeBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	if img.Rect.Dx() != 64 || img.Rect.Dy() != 48 || info.Tiles != 1 {
		t.Fatalf("%v %+v", img.Rect, info)
	}
	checkImagePackage(t, data, img, info)
}
