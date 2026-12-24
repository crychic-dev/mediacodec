//go:build (linux || darwin || windows) && (amd64 || arm64)

package mediacodec_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/crychic-dev/mediacodec"
	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/testkit/testutil"
	"github.com/crychic-dev/mediacodec/mediaformat/annexb"
)

func TestGoH264ConstrainedBaseline(t *testing.T) {
	t.Setenv("MEDIACODEC_BACKENDS", "openh264")
	requireDecoder(t, mediacodec.H264)
	path := testutil.GenerateH264(t, 160, 120, 8, "-profile:v", "baseline", "-level:v", "3.1")
	data := testutil.ReadFile(t, path)
	// x264 signals 42c01f. Set constraint_set2_flag as in calls negotiated with 42e01f.
	for _, nal := range annexb.Split(data) {
		if annexb.NALUnitType(mediacodec.H264, nal) == annexb.H264NALSPS {
			nal[2] |= 0x20
			if !bytes.Equal(nal[1:4], []byte{0x42, 0xe0, 0x1f}) {
				t.Fatalf("profile-level-id %x", nal[1:4])
			}
		}
	}
	dec := newDecoderOrSkip(t, mediacodec.H264)
	defer dec.Close()
	got, _ := decodeAll(t, dec, mediacodec.H264, data)
	compareChecksums(t, got, testutil.ReferenceNV12(t, path, mediacodec.H264, 160, 120))
}

// Each case turns on one x264 B-frame tool; internal/openh264/patches fix
// the B-slice paths where OpenH264 2.7.0 differs from ffmpeg.
func TestGoH264BSlices(t *testing.T) {
	t.Setenv("MEDIACODEC_BACKENDS", "openh264")
	requireDecoder(t, mediacodec.H264)
	for _, params := range []string{
		"bframes=1:b-pyramid=none",
		"bframes=3:b-pyramid=strict",
		"bframes=8:b-pyramid=normal",
		"bframes=3:weightb=0",
		"bframes=3:direct=temporal",
		"bframes=3:direct=temporal:cabac=0",
		"bframes=3:cabac=0",
		"bframes=3:8x8dct=0",
		"bframes=3:ref=6",
		"bframes=3:open-gop=1:keyint=20",
		"bframes=4:partitions=all:subme=9",
	} {
		t.Run(params, func(t *testing.T) {
			path := testutil.GenerateH264(t, 320, 240, 60, "-x264-params", params)
			dec := newDecoderOrSkip(t, mediacodec.H264)
			defer dec.Close()
			got, _ := decodeAll(t, dec, mediacodec.H264, testutil.ReadFile(t, path))
			compareChecksums(t, got, testutil.ReferenceNV12(t, path, mediacodec.H264, 320, 240))
		})
	}
}

// libde265 needed a patch for SAO on chroma in later slices (issue 547).
func TestGoH26xMultiSlice(t *testing.T) {
	for backend, c := range map[string]string{"openh264": mediacodec.H264, "libde265": mediacodec.HEVC} {
		t.Run(backend, func(t *testing.T) {
			t.Setenv("MEDIACODEC_BACKENDS", backend)
			requireDecoder(t, c)
			var path string
			if c == mediacodec.H264 {
				path = testutil.GenerateH264(t, 352, 288, 12, "-profile:v", "baseline", "-x264-params", "slices=3")
			} else {
				path = testutil.GenerateHEVC(t, 352, 288, 12, "slices=3")
			}
			dec := newDecoderOrSkip(t, c)
			defer dec.Close()
			got, _ := decodeAll(t, dec, c, testutil.ReadFile(t, path))
			compareChecksums(t, got, testutil.ReferenceNV12(t, path, c, 352, 288))
		})
	}
}

func TestGoH26xRefusesSPS(t *testing.T) {
	for _, tc := range []struct {
		name, backend, c string
		args             []string
	}{
		{"interlaced", "openh264", mediacodec.H264, []string{"-x264-params", "tff=1"}},
		{"high422", "openh264", mediacodec.H264, []string{"-pix_fmt", "yuv422p"}},
		{"high444", "openh264", mediacodec.H264, []string{"-pix_fmt", "yuv444p"}},
		{"high10", "openh264", mediacodec.H264, []string{"-pix_fmt", "yuv420p10le"}},
		{"main10", "libde265", mediacodec.HEVC, []string{"-pix_fmt", "yuv420p10le"}},
		{"rext", "libde265", mediacodec.HEVC, []string{"-pix_fmt", "yuv444p"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MEDIACODEC_BACKENDS", tc.backend)
			requireDecoder(t, tc.c)
			var path string
			if tc.c == mediacodec.H264 {
				path = testutil.GenerateH264(t, 160, 128, 3, tc.args...)
			} else {
				path = testutil.GenerateHEVC(t, 160, 128, 3, "", tc.args...)
			}
			dec := newDecoderOrSkip(t, tc.c)
			defer dec.Close()
			for _, nal := range annexb.Split(testutil.ReadFile(t, path)) {
				kind, _, ok := annexb.ParameterSetID(tc.c, annexb.NALUnitType(tc.c, nal), nal)
				if !ok || kind != annexb.ParamSPS {
					continue
				}
				if err := dec.Send(t.Context(), mediacodec.Packet{Data: annexb.AppendUnit(nil, nal)}); !errors.Is(err, mediacodec.ErrUnsupported) {
					t.Fatalf("SPS: %v", err)
				}
				return
			}
			t.Fatal("missing SPS")
		})
	}
}

func TestGoH26xPTS(t *testing.T) {
	for backend, c := range map[string]string{"openh264": mediacodec.H264, "libde265": mediacodec.HEVC} {
		t.Run(backend, func(t *testing.T) {
			t.Setenv("MEDIACODEC_BACKENDS", backend)
			requireDecoder(t, c)
			s := testutil.GenerateStream(t, c, 160, 120, 6)
			dec := newDecoderOrSkip(t, c)
			defer dec.Close()
			frames := decodeFrames(t, dec, c, testutil.ReadFile(t, s.Path), mediacodec.NV12)
			if len(frames) != 6 {
				t.Fatalf("got %d frames", len(frames))
			}
			for i, f := range frames {
				if f.pts != int64(3000*i) {
					t.Fatalf("frame %d PTS %d", i, f.pts)
				}
			}
		})
	}
}

func FuzzGoH26x(f *testing.F) {
	f.Add([]byte{0, 0, 1, 0x67, 0x42, 0xe0, 0x1f}, []byte{0, 0, 1, 0x65, 0xff})
	f.Add([]byte{0, 0, 1, 0x42, 1, 1, 0xff}, []byte{0, 0, 1, 0x26, 1, 0x80})
	if _, err := testutil.LookPath("ffmpeg"); err == nil {
		for _, c := range []string{codec.H264, codec.HEVC} {
			s := testutil.GenerateStream(f, c, 64, 48, 2)
			data := testutil.ReadFile(f, s.Path)
			var headers, first []byte
			for _, nal := range annexb.Split(data) {
				typ := annexb.NALUnitType(c, nal)
				if annexb.IsParameterSet(c, typ) {
					headers = annexb.AppendUnit(headers, nal)
				}
				if annexb.IsVCL(c, typ) {
					first = annexb.AppendUnit(nil, nal)
					break
				}
			}
			f.Add(headers, first)
			f.Add(headers, first[:len(first)/2])
		}
	}
	f.Fuzz(func(t *testing.T, first, second []byte) {
		for _, b := range codec.GoBackends() {
			var c string
			switch b.Name() {
			case "openh264":
				c = codec.H264
			case "libde265":
				c = codec.HEVC
			default:
				continue
			}
			dec, err := b.NewDecoder(t.Context(), codec.DecoderConfig{Codec: c, OutputFormat: codec.NV12})
			if err != nil {
				t.Fatal(err)
			}
			defer dec.Close()
			for _, p := range [][]byte{first, second, nil} {
				if p == nil {
					err = dec.Flush(t.Context())
				} else {
					err = dec.Send(t.Context(), codec.Packet{Data: p})
				}
				if err != nil {
					var be *codec.BackendError
					if !errors.Is(err, codec.ErrInvalidData) && !errors.Is(err, codec.ErrUnsupported) && !errors.As(err, &be) {
						t.Fatal(err)
					}
					break
				}
			}
		}
	})
}
