//go:build darwin

package videotoolbox

import (
	"bytes"
	"fmt"
	"sync"

	"github.com/crychic-dev/mediacodec/internal/codec"
	"github.com/crychic-dev/mediacodec/internal/parse/vpx"
	"github.com/crychic-dev/mediacodec/video/internal/platform/videotoolbox/sys"
)

// vp9State is the VP9-specific decoder state: the vpcC record and picture
// size the current decompression session was created for.
type vp9State struct {
	record        []byte
	width, height int
}

var registerVP9 sync.Once

// vp9Available reports whether this system has Apple's VP9 decoder (macOS
// 11, iOS 26.2 and later) and registers it, once per process: it is a
// supplemental decoder that VideoToolbox offers only after
// VTRegisterSupplementalVideoDecoderIfAvailable.
func vp9Available() bool {
	if sys.VTRegisterSupplementalVideoDecoderIfAvailable == nil {
		return false
	}
	registerVP9.Do(func() { sys.VTRegisterSupplementalVideoDecoderIfAvailable(sys.CodecTypeVP9) })
	return true
}

// sendVP9 is Send for VP9: a frame or superframe is one sample. A key frame
// whose vpcC record or size differs from the session's (a new stream, a
// size change) replaces the session.
func (d *decoder) sendVP9(p codec.Packet) error {
	h, err := vpx.Parse(codec.VP9, p.Data)
	if err != nil {
		return fmt.Errorf("%w: %v", codec.ErrInvalidData, err)
	}
	if h.Keyframe {
		if h.Profile != 0 {
			return &codec.UnsupportedError{Backend: Name, Codec: codec.VP9, Direction: codec.Decode, Reason: fmt.Sprintf("profile %d; the backend decodes profile 0 (8-bit 4:2:0) only", h.Profile)}
		}
		rec := vpx.VPCodecConfiguration(h)
		if d.session == 0 || !bytes.Equal(rec, d.vp9.record) || h.Width != d.vp9.width || h.Height != d.vp9.height {
			fd, st := vp9FormatDescription(h, rec)
			if st != 0 || fd == 0 {
				return &codec.BackendError{Backend: Name, Op: "CMVideoFormatDescriptionCreate", Status: int64(st), Message: sys.StatusString(st)}
			}
			if err := d.recreateSession(fd); err != nil {
				return err
			}
			d.vp9 = vp9State{record: rec, width: h.Width, height: h.Height}
		}
	}
	if d.session == 0 {
		return nil // no key frame seen yet
	}
	if d.waitKeyframe {
		if !h.Keyframe {
			return nil
		}
		d.waitKeyframe = false
	}
	in := inflightFrame{pts: p.PTS, order: d.PacketOrder()}
	decode := func() error {
		err := d.decodePacket(p.Data, in)
		if err == nil && !h.Show {
			// A frame that only refreshes a reference yields no picture.
			d.outMu.Lock()
			delete(d.inflight, d.seq)
			d.outMu.Unlock()
		}
		return err
	}
	err = decode()
	if err == errSessionInvalid {
		return d.recoverSession(h.Keyframe, decode)
	}
	return err
}

// vp9FormatDescription builds the CMVideoFormatDescription of a VP9 stream:
// codec type 'vp09', the key frame's size and the vpcC record as the
// "vpcC" sample description extension atom. The caller owns the returned
// reference.
func vp9FormatDescription(h vpx.Header, record []byte) (uintptr, int32) {
	data := sys.CFData(record)
	defer sys.Release(data)
	key := sys.CFString("vpcC")
	defer sys.Release(key)
	atoms := sys.NewDictionary()
	defer sys.Release(atoms)
	sys.CFDictionarySetValue(atoms, key, data)
	ext := sys.NewDictionary()
	defer sys.Release(ext)
	sys.CFDictionarySetValue(ext, sys.KCMFormatDescriptionExtensionSampleDescriptionExtensionAtoms, atoms)
	var fd uintptr
	st := sys.CMVideoFormatDescriptionCreate(0, sys.CodecTypeVP9, int32(h.Width), int32(h.Height), ext, &fd)
	return fd, st
}
