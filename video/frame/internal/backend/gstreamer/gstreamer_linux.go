//go:build linux && !android

package gstreamer

import (
	"context"
	"errors"
	"fmt"
	"image"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/crychic-dev/mediacodec/video/frame/internal/core"
	"github.com/ebitengine/purego"
)

const Name = "gstreamer"

// Backend uses GStreamer, which reads what the distribution's plugins read.
var Backend = core.Backend{Name: Name, Extract: Extract}

const (
	gstStateNull   = 1
	gstStatePaused = 3

	gstStateChangeFailure   = 0
	gstStateChangeSuccess   = 1
	gstStateChangeNoPreroll = 3

	gstFormatTime = 3

	gstSeekFlush      = 1 << 0
	gstSeekKeyUnit    = 1 << 2
	gstSeekSnapBefore = 1 << 5

	gstMessageEOS   = 1 << 0
	gstMessageError = 1 << 1

	gstIteratorOK = 1

	gTypeString = 16 << 2

	// gstTimeout bounds a decode whose context has no deadline.
	gstTimeout = 30 * time.Second
)

// gstBuffer is the start of a GstBuffer: a GstMiniObject (64 bytes on
// 64-bit targets) and the pool pointer, then the timestamps.
type gstBuffer struct {
	_                  [72]byte
	pts, dts, duration uint64
}

// gError is a GError.
type gError struct {
	domain  uint32
	code    int32
	message *byte
}

// gValue is a GValue: the type and two words of data.
type gValue struct {
	typ  uintptr
	data [2]uint64
}

var gst struct {
	once sync.Once
	err  error

	initCheck          func(argc, argv, gerr uintptr) int32
	parseLaunch        func(description string, gerr **gError) uintptr
	binGetByName       func(bin uintptr, name string) uintptr
	binIterateRecurse  func(bin uintptr) uintptr
	iteratorNext       func(it uintptr, v *gValue) int32
	iteratorFree       func(it uintptr)
	objectUnref        func(object uintptr)
	objectGetName      func(object uintptr) *byte
	miniObjectUnref    func(object uintptr)
	elementSetState    func(element uintptr, state int32) int32
	elementGetState    func(element uintptr, state, pending *int32, timeout uint64) int32
	elementGetBus      func(element uintptr) uintptr
	elementQueryDur    func(element uintptr, format int32, duration *int64) int32
	elementSeekSimple  func(element uintptr, format int32, flags int32, position int64) int32
	elementGetFactory  func(element uintptr) uintptr
	factoryGetMetadata func(factory uintptr, key string) *byte
	busPopFiltered     func(bus uintptr, types int32) uintptr
	messageParseError  func(message uintptr, gerr **gError, debug uintptr)
	sampleGetCaps      func(sample uintptr) uintptr
	sampleGetBuffer    func(sample uintptr) *gstBuffer
	sampleGetSegment   func(sample uintptr) uintptr
	segmentStreamTime  func(segment uintptr, format int32, position uint64) uint64
	capsGetStructure   func(caps uintptr, index uint32) uintptr
	structureGetInt    func(structure uintptr, field string, value *int32) int32
	bufferGetSize      func(buffer *gstBuffer) uintptr
	bufferExtract      func(buffer *gstBuffer, offset uintptr, dest unsafe.Pointer, size uintptr) uintptr
	appSinkPullPreroll func(sink uintptr, timeout uint64) uintptr
	valueInit          func(v *gValue, typ uintptr) *gValue
	valueSetString     func(v *gValue, s string)
	valueGetObject     func(v *gValue) uintptr
	valueUnset         func(v *gValue)
	objectSetProperty  func(object uintptr, name string, v *gValue)
	errorFree          func(gerr *gError)
	free               func(p unsafe.Pointer)
}

// loadGStreamer opens GStreamer and its app library once.
func loadGStreamer() error {
	gst.once.Do(func() {
		core, err := dlopenFirst("libgstreamer-1.0.so.0", "libgstreamer-1.0.so")
		if err != nil {
			gst.err = err
			return
		}
		app, err := dlopenFirst("libgstapp-1.0.so.0", "libgstapp-1.0.so")
		if err != nil {
			gst.err = err
			return
		}
		for _, f := range []struct {
			fn   any
			lib  uintptr
			name string
		}{
			{&gst.initCheck, core, "gst_init_check"},
			{&gst.parseLaunch, core, "gst_parse_launch"},
			{&gst.binGetByName, core, "gst_bin_get_by_name"},
			{&gst.binIterateRecurse, core, "gst_bin_iterate_recurse"},
			{&gst.iteratorNext, core, "gst_iterator_next"},
			{&gst.iteratorFree, core, "gst_iterator_free"},
			{&gst.objectUnref, core, "gst_object_unref"},
			{&gst.objectGetName, core, "gst_object_get_name"},
			{&gst.miniObjectUnref, core, "gst_mini_object_unref"},
			{&gst.elementSetState, core, "gst_element_set_state"},
			{&gst.elementGetState, core, "gst_element_get_state"},
			{&gst.elementGetBus, core, "gst_element_get_bus"},
			{&gst.elementQueryDur, core, "gst_element_query_duration"},
			{&gst.elementSeekSimple, core, "gst_element_seek_simple"},
			{&gst.elementGetFactory, core, "gst_element_get_factory"},
			{&gst.factoryGetMetadata, core, "gst_element_factory_get_metadata"},
			{&gst.busPopFiltered, core, "gst_bus_pop_filtered"},
			{&gst.messageParseError, core, "gst_message_parse_error"},
			{&gst.sampleGetCaps, core, "gst_sample_get_caps"},
			{&gst.sampleGetBuffer, core, "gst_sample_get_buffer"},
			{&gst.sampleGetSegment, core, "gst_sample_get_segment"},
			{&gst.segmentStreamTime, core, "gst_segment_to_stream_time"},
			{&gst.capsGetStructure, core, "gst_caps_get_structure"},
			{&gst.structureGetInt, core, "gst_structure_get_int"},
			{&gst.bufferGetSize, core, "gst_buffer_get_size"},
			{&gst.bufferExtract, core, "gst_buffer_extract"},
			{&gst.appSinkPullPreroll, app, "gst_app_sink_try_pull_preroll"},
			// GLib and GObject, which GStreamer links.
			{&gst.valueInit, core, "g_value_init"},
			{&gst.valueSetString, core, "g_value_set_string"},
			{&gst.valueGetObject, core, "g_value_get_object"},
			{&gst.valueUnset, core, "g_value_unset"},
			{&gst.objectSetProperty, core, "g_object_set_property"},
			{&gst.errorFree, core, "g_error_free"},
			{&gst.free, core, "g_free"},
		} {
			if _, err := purego.Dlsym(f.lib, f.name); err != nil {
				gst.err = fmt.Errorf("GStreamer lacks %s: %w", f.name, err)
				return
			}
			purego.RegisterLibFunc(f.fn, f.lib, f.name)
		}
		if gst.initCheck(0, 0, 0) == 0 {
			gst.err = errors.New("gst_init_check failed")
		}
	})
	return gst.err
}

func dlopenFirst(names ...string) (uintptr, error) {
	var err error
	for _, name := range names {
		var h uintptr
		if h, err = purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_GLOBAL); err == nil {
			return h, nil
		}
	}
	return 0, fmt.Errorf("%s is not installed: %w", names[0], err)
}

// extractGStreamer prerolls a paused pipeline, seeks it to the keyframe
// at or before a tenth of the video and copies the frame its sink holds.
// videoflip turns the frame upright by the stream's orientation tag.
func Extract(ctx context.Context, path string, req core.Request) (core.Picture, error) {
	if err := loadGStreamer(); err != nil {
		return core.Picture{}, err
	}
	var gerr *gError
	pipeline := gst.parseLaunch("filesrc name=src ! decodebin ! videoflip video-direction=auto ! videoconvert ! video/x-raw,format=RGBA ! appsink name=sink sync=false max-buffers=1", &gerr)
	if gerr != nil {
		if pipeline != 0 {
			gst.objectUnref(pipeline)
		}
		return core.Picture{}, errors.New(gerrorText(gerr))
	}
	if pipeline == 0 {
		return core.Picture{}, errors.New("GStreamer made no pipeline")
	}
	defer func() {
		gst.elementSetState(pipeline, gstStateNull)
		gst.objectUnref(pipeline)
	}()
	src, sink, bus := gst.binGetByName(pipeline, "src"), gst.binGetByName(pipeline, "sink"), gst.elementGetBus(pipeline)
	defer func() {
		for _, o := range []uintptr{src, sink, bus} {
			if o != 0 {
				gst.objectUnref(o)
			}
		}
	}()
	if src == 0 || sink == 0 || bus == 0 {
		return core.Picture{}, errors.New("GStreamer made the pipeline without its elements")
	}
	var location gValue
	gst.valueInit(&location, gTypeString)
	gst.valueSetString(&location, path)
	gst.objectSetProperty(src, "location", &location)
	gst.valueUnset(&location)

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(gstTimeout)
	}
	if gst.elementSetState(pipeline, gstStatePaused) == gstStateChangeFailure {
		return core.Picture{}, busFailure(bus)
	}
	if err := preroll(ctx, pipeline, bus, deadline); err != nil {
		return core.Picture{}, err
	}
	var p core.Picture
	var length int64
	if gst.elementQueryDur(pipeline, gstFormatTime, &length) != 0 && length > 0 {
		p.Duration = time.Duration(length)
		at := core.Target(p.Duration)
		if at > 0 && gst.elementSeekSimple(pipeline, gstFormatTime, gstSeekFlush|gstSeekKeyUnit|gstSeekSnapBefore, int64(at)) != 0 {
			if err := preroll(ctx, pipeline, bus, deadline); err != nil {
				return core.Picture{}, err
			}
		}
	}
	sample := gst.appSinkPullPreroll(sink, uint64(time.Second))
	if sample == 0 {
		return core.Picture{}, busFailure(bus)
	}
	defer gst.miniObjectUnref(sample)
	img, pts, err := sampleRGBA(sample, req)
	if err != nil {
		return core.Picture{}, err
	}
	p.Img, p.At = img, time.Duration(pts)
	p.Info = core.BackendInfo{Name: Name}
	p.Info.Device, p.Info.Hardware = videoDecoder(pipeline)
	return p, nil
}

// preroll waits until the paused pipeline holds a frame, failing on an
// error, the end of the stream, ctx or deadline.
func preroll(ctx context.Context, pipeline, bus uintptr, deadline time.Time) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if msg := busError(bus); msg != "" {
			return errors.New(msg)
		}
		if eos := gst.busPopFiltered(bus, gstMessageEOS); eos != 0 {
			gst.miniObjectUnref(eos)
			return core.ErrNoVideo
		}
		var state, pending int32
		switch gst.elementGetState(pipeline, &state, &pending, uint64(50*time.Millisecond)) {
		case gstStateChangeFailure:
			return busFailure(bus)
		case gstStateChangeSuccess, gstStateChangeNoPreroll:
			if state == gstStatePaused {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return context.DeadlineExceeded
		}
	}
}

// sampleRGBA copies the RGBA picture of a sample and returns its time in
// the stream, which is its PTS less what an edit list cuts off.
func sampleRGBA(sample uintptr, req core.Request) (*image.RGBA, uint64, error) {
	caps := gst.sampleGetCaps(sample)
	buf := gst.sampleGetBuffer(sample)
	if caps == 0 || buf == nil {
		return nil, 0, core.ErrNoVideo
	}
	st := gst.capsGetStructure(caps, 0)
	var w, h int32
	if st == 0 || gst.structureGetInt(st, "width", &w) == 0 || gst.structureGetInt(st, "height", &h) == 0 {
		return nil, 0, core.ErrNoVideo
	}
	if err := req.CheckSize(int(w), int(h)); err != nil {
		return nil, 0, err
	}
	n := int(w) * int(h) * 4
	if int(gst.bufferGetSize(buf)) < n {
		return nil, 0, fmt.Errorf("GStreamer's %dx%d picture has %d bytes", w, h, gst.bufferGetSize(buf))
	}
	img := image.NewRGBA(image.Rect(0, 0, int(w), int(h)))
	if int(gst.bufferExtract(buf, 0, unsafe.Pointer(&img.Pix[0]), uintptr(n))) < n {
		return nil, 0, errors.New("GStreamer's picture could not be read")
	}
	for i := 3; i < n; i += 4 {
		img.Pix[i] = 0xff
	}
	at := buf.pts
	if seg := gst.sampleGetSegment(sample); seg != 0 {
		at = gst.segmentStreamTime(seg, gstFormatTime, at)
	}
	return img, at, nil
}

// videoDecoder names the video decoder decodebin picked and reports
// whether its factory classifies it as hardware.
func videoDecoder(pipeline uintptr) (name string, hardware bool) {
	it := gst.binIterateRecurse(pipeline)
	if it == 0 {
		return "", false
	}
	defer gst.iteratorFree(it)
	for name == "" {
		var v gValue
		if gst.iteratorNext(it, &v) != gstIteratorOK {
			break
		}
		if f := gst.elementGetFactory(gst.valueGetObject(&v)); f != 0 {
			klass := goString(gst.factoryGetMetadata(f, "klass"))
			if strings.Contains(klass, "Decoder") && strings.Contains(klass, "Video") {
				p := gst.objectGetName(f)
				name, hardware = goString(p), strings.Contains(klass, "Hardware")
				gst.free(unsafe.Pointer(p))
			}
		}
		gst.valueUnset(&v)
	}
	return name, hardware
}

// busError is the message of an error on bus, "" without one.
func busError(bus uintptr) string {
	msg := gst.busPopFiltered(bus, gstMessageError)
	if msg == 0 {
		return ""
	}
	defer gst.miniObjectUnref(msg)
	var gerr *gError
	gst.messageParseError(msg, &gerr, 0)
	return gerrorText(gerr)
}

// busFailure is GStreamer's error on bus, or core.ErrNoVideo when it posted
// none.
func busFailure(bus uintptr) error {
	if msg := busError(bus); msg != "" {
		return errors.New(msg)
	}
	return core.ErrNoVideo
}

// gerrorText returns the message of gerr and frees it.
func gerrorText(gerr *gError) string {
	if gerr == nil {
		return "GStreamer failed without saying why"
	}
	defer gst.errorFree(gerr)
	return goString(gerr.message)
}

// goString copies the C string at p.
func goString(p *byte) string {
	if p == nil {
		return ""
	}
	return strings.Clone(unsafe.String(p, strlen(p)))
}

func strlen(p *byte) int {
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return n
}
