//go:build darwin

// Package videotoolbox implements the macOS backend on top of Apple's
// VideoToolbox framework, loaded at run time with purego.
package videotoolbox

import (
	"context"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/video/internal/platform/videotoolbox/sys"
)

// Name is the backend identifier reported in Capability.Backend.
const Name = "videotoolbox"

// Backend is the VideoToolbox backend.
type Backend struct{}

// Name implements codec.Backend.
func (Backend) Name() string { return Name }

// Backend implements codec.Decoder. Without AllowSoftware the session
// requires the hardware decoder; with it VideoToolbox may pick either.
func (d *decoder) Backend() codec.BackendInfo {
	info := codec.BackendInfo{Name: Name, Hardware: !d.cfg.AllowSoftware}
	if d.native {
		info.Native = codec.NativeIOSurface
	}
	return info
}

// Backend implements codec.Encoder.
func (e *encoder) Backend() codec.BackendInfo {
	return codec.BackendInfo{Name: Name, Hardware: !e.cfg.AllowSoftware}
}

func vtCodecType(c codec.Codec) (uint32, bool) {
	switch c {
	case codec.H264:
		return sys.CodecTypeH264, true
	case codec.HEVC:
		return sys.CodecTypeHEVC, true
	case codec.AV1:
		return sys.CodecTypeAV1, true
	case codec.VP9:
		return sys.CodecTypeVP9, true
	}
	return 0, false
}

// hasHardwareEncoder reports whether VideoToolbox can select a hardware
// encoder for the codec. It asks for the supported-property dictionary with
// the hardware requirement set, which fails when only software is available.
// iOS before 17.4 has no such key; its encoders are all hardware, so there
// the question is whether an encoder exists at all.
func hasHardwareEncoder(vt uint32) bool {
	spec := sys.NewDictionary()
	defer sys.Release(spec)
	if sys.KVTRequireHardwareEncoder != 0 {
		sys.CFDictionarySetValue(spec, sys.KVTRequireHardwareEncoder, sys.KCFBooleanTrue)
	}
	var id, props uintptr
	st := sys.VTCopySupportedPropertyDictionaryForEncoder(1920, 1080, vt, spec, &id, &props)
	sys.Release(id)
	sys.Release(props)
	return st == 0
}

// Probe implements codec.Backend. It lists hardware decode and encode
// support for the codecs this backend implements. AV1 is decode only: no
// Apple Silicon chip has an AV1 encoder, and the decoder exists from the
// M3 on, which VTIsHardwareDecodeSupported('av01') reports. VP9 is decode
// only too, through the supplemental decoder; VP8 is absent.
func (Backend) Probe(ctx context.Context) ([]codec.Capability, error) {
	if err := sys.Load(); err != nil {
		// The frameworks are part of macOS; failing to load them means this
		// backend is absent on this system, which is not a probe error.
		return nil, nil
	}
	var caps []codec.Capability
	for _, c := range []codec.Codec{codec.H264, codec.HEVC, codec.AV1, codec.VP9} {
		if ctx.Err() != nil {
			return caps, ctx.Err()
		}
		vt, _ := vtCodecType(c)
		if (c != codec.VP9 || vp9Available()) && sys.VTIsHardwareDecodeSupported(vt) != 0 {
			caps = append(caps, codec.Capability{Backend: Name, Codec: c, Direction: codec.Decode, Hardware: true})
		}
		if c != codec.AV1 && c != codec.VP9 && hasHardwareEncoder(vt) {
			caps = append(caps, codec.Capability{Backend: Name, Codec: c, Direction: codec.Encode, Hardware: true})
		}
	}
	return caps, nil
}

// NewDecoder implements codec.Backend.
func (Backend) NewDecoder(ctx context.Context, cfg codec.DecoderConfig) (codec.Decoder, error) {
	vt, ok := vtCodecType(cfg.Codec)
	if !ok {
		reason := "only h264, hevc, av1 and vp9 decoding are implemented"
		if cfg.Codec == codec.VP8 {
			reason = "VideoToolbox has no VP8 decoder"
		}
		return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Decode, Reason: reason}
	}
	if _, ok := vtPixelFormat(cfg.OutputFormat); !ok {
		return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Decode, Reason: "output format " + cfg.OutputFormat.String() + " is not supported; use NV12, RGBA or BGRA"}
	}
	if err := sys.Load(); err != nil {
		return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Decode, Reason: err.Error()}
	}
	if cfg.Codec == codec.VP9 && !vp9Available() {
		return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Decode, Reason: "the VP9 decoder needs macOS 11 or iOS 26.2 and later"}
	}
	if sys.VTIsHardwareDecodeSupported(vt) == 0 {
		switch {
		case cfg.Codec == codec.AV1 && !cfg.AllowSoftware:
			return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Decode, Reason: "no hardware AV1 decoder on this machine (an Apple M3 or newer is required)"}
		case cfg.Codec == codec.AV1 && !av1SessionAvailable(true):
			// VideoToolbox lists a software AV1 decoder but does not let
			// applications create it (see av1SessionAvailable).
			return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Decode, Reason: "no hardware AV1 decoder on this machine (an Apple M3 or newer is required) and VideoToolbox provides no usable software AV1 decoder"}
		case !cfg.AllowSoftware:
			return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Decode, Reason: "no hardware decoder on this machine"}
		}
	}
	return newDecoder(cfg, vt), nil
}

// NewEncoder implements codec.Backend.
func (Backend) NewEncoder(ctx context.Context, cfg codec.EncoderConfig) (codec.Encoder, error) {
	vt, ok := vtCodecType(cfg.Codec)
	if !ok || cfg.Codec == codec.AV1 || cfg.Codec == codec.VP9 {
		reason := "only h264 and hevc encoding are implemented"
		switch cfg.Codec {
		case codec.AV1:
			reason = "VideoToolbox has no AV1 encoder (Apple Silicon has no AV1 encode engine)"
		case codec.VP8, codec.VP9:
			reason = "VideoToolbox has no " + cfg.Codec + " encoder"
		}
		return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Encode, Reason: reason}
	}
	if _, ok := vtPixelFormat(cfg.InputFormat); !ok {
		return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Encode, Reason: "input format " + cfg.InputFormat.String() + " is not supported; use NV12, RGBA or BGRA"}
	}
	if err := sys.Load(); err != nil {
		return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Encode, Reason: err.Error()}
	}
	if !cfg.AllowSoftware && !hasHardwareEncoder(vt) {
		return nil, &codec.UnsupportedError{Backend: Name, Codec: cfg.Codec, Direction: codec.Encode, Reason: "no hardware encoder on this machine"}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return newEncoder(cfg, vt)
}
