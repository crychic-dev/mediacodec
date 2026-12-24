//go:build android || mediacodec_typecheck

package sys

import (
	"errors"
	"strings"
	"sync"

	"github.com/ebitengine/purego"
)

// The media extractor (NdkMediaExtractor.h), which demuxes the containers
// Android reads. Bound by LoadExtractor; the AMediaFormat functions it
// hands formats to come from Load.
var (
	AMediaExtractor_new             func() uintptr
	AMediaExtractor_delete          func(ex uintptr) int32
	AMediaExtractor_setDataSourceFd func(ex uintptr, fd int32, offset, length int64) int32
	AMediaExtractor_getTrackCount   func(ex uintptr) uintptr
	AMediaExtractor_getTrackFormat  func(ex uintptr, index uintptr) uintptr
	AMediaExtractor_selectTrack     func(ex uintptr, index uintptr) int32
	AMediaExtractor_seekTo          func(ex uintptr, positionUs int64, mode int32) int32
	AMediaExtractor_getSampleSize   func(ex uintptr) int64
	AMediaExtractor_readSampleData  func(ex uintptr, buffer *byte, capacity uintptr) int64
	AMediaExtractor_getSampleTime   func(ex uintptr) int64
	AMediaExtractor_getSampleFlags  func(ex uintptr) uint32
)

// Seek modes and sample flags of the extractor.
const (
	SeekPreviousSync = 0
	SampleFlagSync   = 1
)

var (
	extractorOnce sync.Once
	extractorErr  error
)

// LoadExtractor binds the extractor after Load. The newest symbol used
// (AMediaExtractor_getSampleSize) exists from API 28.
func LoadExtractor() error {
	extractorOnce.Do(func() {
		if extractorErr = Load(); extractorErr != nil {
			return
		}
		h, err := purego.Dlopen("libmediandk.so", purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			extractorErr = err
			return
		}
		b := &binder{handle: h}
		b.fn(&AMediaExtractor_new, "AMediaExtractor_new")
		b.fn(&AMediaExtractor_delete, "AMediaExtractor_delete")
		b.fn(&AMediaExtractor_setDataSourceFd, "AMediaExtractor_setDataSourceFd")
		b.fn(&AMediaExtractor_getTrackCount, "AMediaExtractor_getTrackCount")
		b.fn(&AMediaExtractor_getTrackFormat, "AMediaExtractor_getTrackFormat")
		b.fn(&AMediaExtractor_selectTrack, "AMediaExtractor_selectTrack")
		b.fn(&AMediaExtractor_seekTo, "AMediaExtractor_seekTo")
		b.fn(&AMediaExtractor_getSampleSize, "AMediaExtractor_getSampleSize")
		b.fn(&AMediaExtractor_readSampleData, "AMediaExtractor_readSampleData")
		b.fn(&AMediaExtractor_getSampleTime, "AMediaExtractor_getSampleTime")
		b.fn(&AMediaExtractor_getSampleFlags, "AMediaExtractor_getSampleFlags")
		if len(b.errs) > 0 {
			extractorErr = errors.New("mediacodec: libmediandk.so lacks " + strings.Join(b.errs, ", ") + " (Android 9 / API 28 or later is required)")
		}
	})
	return extractorErr
}

// FormatInt64 returns an int64 entry of a format and whether it exists.
func FormatInt64(format uintptr, name string) (int64, bool) {
	var v int64
	ok := AMediaFormat_getInt64(format, name, &v)
	return v, ok
}

// FormatStringValue returns a string entry of a format, "" when absent.
func FormatStringValue(format uintptr, name string) string {
	var p *byte
	if !AMediaFormat_getString(format, name, &p) {
		return ""
	}
	return GoString(p)
}
