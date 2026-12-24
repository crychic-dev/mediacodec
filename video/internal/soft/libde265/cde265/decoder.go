//go:build (linux || darwin || windows) && (amd64 || arm64) && !mediacodec_nolibde265

package cde265

import (
	"errors"
	"fmt"
	"sync"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/soft/goasm/h26x"
	"github.com/crychic-dev/mediacodec/video/internal/soft/goasm/host"
)

var Backend = h26x.Engine{ID: "libde265", Codec: codec.HEVC, Host: rt, Open: open, Close: closeDecoder, Decode: decode}

// The single-thread libc++ build stubs out the mutexes around library init and the shared PPS scan cache.
var libraryMu sync.Mutex

func open(sp uintptr) uintptr {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	return go_de265_open(sp)
}

func closeDecoder(sp, d uintptr) {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	go_de265_close(sp, d)
}

func decode(sp, d uintptr, data []byte, pts int64, emit h26x.Emit) error {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	if data != nil {
		n := uintptr(len(data))
		buf := go_de265_buf(sp, d, n)
		if buf == 0 {
			return errors.New("input allocation failed")
		}
		copy(host.Bytes(buf, len(data)), data)
		if r := int32(go_de265_push(sp, d, n, uintptr(pts))); r != 0 {
			return fmt.Errorf("input: %#x", r)
		}
	} else if r := int32(go_de265_flush(sp, d)); r != 0 {
		return fmt.Errorf("flush: %d", r)
	}
	const waitingForInput = 13
	for {
		r := int32(go_de265_decode(sp, d))
		if r == waitingForInput {
			return nil
		}
		if r != 0 {
			return fmt.Errorf("decode: %d", r)
		}
		if go_de265_ready(sp, d) != 0 {
			info, planes := sp, sp+64
			go_de265_pic(sp+128, d, info, planes)
			a := (*[7]int64)(host.At(info))
			if a[2] != 1 || a[3] != 8 {
				return errors.New("unexpected picture format")
			}
			if err := emit(info, planes, a[6], int(a[4]), int(a[5])); err != nil {
				return err
			}
		} else if go_de265_more(sp, d) == 0 {
			return nil
		}
	}
}
