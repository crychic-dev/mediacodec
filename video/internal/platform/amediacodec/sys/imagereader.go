//go:build android || mediacodec_typecheck

package sys

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/ebitengine/purego"
)

// AImageReader and AHardwareBuffer bindings (API 26), loaded only for
// decoders that hand out GPU buffers.
var (
	AImageReader_newWithUsage     func(width, height, format int32, usage uint64, maxImages int32, reader *uintptr) int32
	AImageReader_getWindow        func(reader uintptr, window *uintptr) int32
	AImageReader_acquireNextImage func(reader uintptr, image *uintptr) int32
	AImageReader_delete           func(reader uintptr)
	AImage_delete                 func(image uintptr)
	AImage_getHardwareBuffer      func(image uintptr, buffer *uintptr) int32
	AImage_getTimestamp           func(image uintptr, ns *int64) int32
	AImage_getCropRect            func(image uintptr, rect *ImageCropRect) int32
	AHardwareBuffer_describe      func(buffer uintptr, desc *HardwareBufferDesc)
	imageReaderOnce               sync.Once
	imageReaderErr                error
)

// LoadImageReader binds the AImageReader and AHardwareBuffer functions. It
// is safe to call repeatedly; the result is cached.
func LoadImageReader() error {
	imageReaderOnce.Do(func() { imageReaderErr = loadImageReader() })
	return imageReaderErr
}

func loadImageReader() error {
	if err := Load(); err != nil {
		return err
	}
	media, err := purego.Dlopen("libmediandk.so", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return fmt.Errorf("mediacodec: dlopen libmediandk.so: %w", err)
	}
	window, err := purego.Dlopen("libnativewindow.so", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return fmt.Errorf("mediacodec: dlopen libnativewindow.so: %w", err)
	}
	m, n := &binder{handle: media}, &binder{handle: window}
	m.fn(&AImageReader_newWithUsage, "AImageReader_newWithUsage")
	m.fn(&AImageReader_getWindow, "AImageReader_getWindow")
	m.fn(&AImageReader_acquireNextImage, "AImageReader_acquireNextImage")
	m.fn(&AImageReader_delete, "AImageReader_delete")
	m.fn(&AImage_delete, "AImage_delete")
	m.fn(&AImage_getHardwareBuffer, "AImage_getHardwareBuffer")
	m.fn(&AImage_getTimestamp, "AImage_getTimestamp")
	m.fn(&AImage_getCropRect, "AImage_getCropRect")
	n.fn(&AHardwareBuffer_describe, "AHardwareBuffer_describe")
	if errs := append(m.errs, n.errs...); len(errs) > 0 {
		return errors.New("mediacodec: missing " + strings.Join(errs, ", "))
	}
	return nil
}
