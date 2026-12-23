package annexb

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// DecoderConfig is a parsed AVCDecoderConfigurationRecord (avcC) or
// HEVCDecoderConfigurationRecord (hvcC), the codec configuration that MP4
// sample entries and Matroska CodecPrivate carry for length-prefixed
// samples.
type DecoderConfig struct {
	// LengthSize is the size in bytes of the NAL unit lengths in front of
	// every NAL unit of a sample: 1, 2 or 4.
	LengthSize int
	// ParamSets are the parameter-set NAL units without start codes in
	// the order a decoder wants them (VPS, SPS, PPS).
	ParamSets [][]byte
}

// configReader reads the fields of a configuration record and remembers
// the first read past its end.
type configReader struct {
	b   []byte
	err error
}

func (r *configReader) take(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n > len(r.b) {
		r.err = errors.New("record is truncated")
		return nil
	}
	v := r.b[:n:n]
	r.b = r.b[n:]
	return v
}

func (r *configReader) u8() uint8 {
	if b := r.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (r *configReader) u16() uint16 {
	if b := r.take(2); b != nil {
		return binary.BigEndian.Uint16(b)
	}
	return 0
}

// ParseAVCDecoderConfig parses an avcC record (the box payload, without
// the box header).
func ParseAVCDecoderConfig(b []byte) (DecoderConfig, error) {
	r := configReader{b: b}
	if r.u8() != 1 {
		return DecoderConfig{}, errors.New("avcC: unknown version")
	}
	r.take(3)
	c := DecoderConfig{LengthSize: int(r.u8()&3) + 1}
	nsps := int(r.u8() & 0x1F)
	for range nsps {
		c.ParamSets = append(c.ParamSets, r.take(int(r.u16())))
	}
	npps := int(r.u8())
	for range npps {
		c.ParamSets = append(c.ParamSets, r.take(int(r.u16())))
	}
	if r.err != nil {
		return DecoderConfig{}, fmt.Errorf("avcC: %w", r.err)
	}
	if c.LengthSize == 3 {
		return DecoderConfig{}, errors.New("avcC: 3-byte NAL unit lengths")
	}
	return c, nil
}

// ParseHEVCDecoderConfig parses an hvcC record (the box payload, without
// the box header).
func ParseHEVCDecoderConfig(b []byte) (DecoderConfig, error) {
	r := configReader{b: b}
	if r.u8() != 1 {
		return DecoderConfig{}, errors.New("hvcC: unknown version")
	}
	r.take(20)
	c := DecoderConfig{LengthSize: int(r.u8()&3) + 1}
	arrays := int(r.u8())
	byType := map[uint8][][]byte{}
	for range arrays {
		t := r.u8() & 0x3F
		n := int(r.u16())
		for range n {
			nal := r.take(int(r.u16()))
			if r.err != nil {
				break
			}
			byType[t] = append(byType[t], nal)
		}
	}
	if r.err != nil {
		return DecoderConfig{}, fmt.Errorf("hvcC: %w", r.err)
	}
	if c.LengthSize == 3 {
		return DecoderConfig{}, errors.New("hvcC: 3-byte NAL unit lengths")
	}
	for _, t := range []uint8{HEVCNALVPS, HEVCNALSPS, HEVCNALPPS} {
		c.ParamSets = append(c.ParamSets, byType[t]...)
	}
	return c, nil
}
