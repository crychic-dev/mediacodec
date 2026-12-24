//go:build (linux || darwin || windows) && (amd64 || arm64) && !mediacodec_noopenh264

package copenh264

import (
	"errors"
	"fmt"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/soft/goasm/h26x"
	"github.com/crychic-dev/mediacodec/video/internal/soft/goasm/host"
)

var Backend = h26x.Engine{ID: "openh264", Codec: codec.H264, Host: rt, Open: go_h264_open, Close: go_h264_close, Decode: decode}

func decode(sp, d uintptr, data []byte, pts int64, emit h26x.Emit) error {
	if data != nil {
		n := uintptr(len(data))
		buf := go_h264_buf(sp, d, n)
		if buf == 0 {
			return errors.New("input allocation failed")
		}
		copy(host.Bytes(buf, len(data)), data)
		if r := int32(go_h264_decode(sp, d, n, uintptr(pts))); r != 0 {
			return fmt.Errorf("input: %#x", r)
		}
		return picture(sp, d, emit)
	}
	for n := int32(go_h264_end(sp, d)); n > 0; n-- {
		if r := int32(go_h264_flush(sp, d)); r != 0 {
			return fmt.Errorf("flush: %#x", r)
		}
		if err := picture(sp, d, emit); err != nil {
			return err
		}
	}
	return nil
}

func picture(sp, d uintptr, emit h26x.Emit) error {
	if go_h264_ready(sp, d) == 0 {
		return nil
	}
	info, planes := sp, sp+64
	go_h264_pic(sp+128, d, info, planes)
	a := (*[5]int64)(host.At(info))
	return emit(info, planes, a[4], int(a[2]), int(a[3]))
}
