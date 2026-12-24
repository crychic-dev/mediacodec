package sys

const ProfileVP9Profile0 int32 = 19

// Layouts from va_dec_vp9.h.
type DecPictureParameterBufferVP9 struct {
	Width, Height                                              uint16
	References                                                 [8]uint32
	Fields                                                     uint32
	FilterLevel, Sharpness, TileRows, TileColumns, HeaderBytes uint8
	PartitionSize                                              uint16
	TreeProbs                                                  [7]uint8
	PredProbs                                                  [3]uint8
	Profile, BitDepth                                          uint8
	_                                                          [8]uint32
}
type SegmentParameterVP9 struct {
	Flags                              uint16
	FilterLevel                        [4][2]uint8
	LumaAC, LumaDC, ChromaAC, ChromaDC int16
	_                                  [4]uint32
}
type SliceParameterBufferVP9 struct {
	Size, Offset, Flag uint32
	Segments           [8]SegmentParameterVP9
	_                  [4]uint32
}

const (
	QMatrixBufferType          int32  = 11
	EncPackedHeaderRawData     uint32 = 16
	EncPackedHeaderTypeRawData uint32 = 4
)

// Layouts from va_enc_vp9.h.
type EncSequenceParameterBufferVP9 struct {
	MaxWidth, MaxHeight        uint32
	KeyAuto, KeyMin, KeyMax    uint32
	BitsPerSecond, IntraPeriod uint32
	_                          [4]uint32
}

type EncPictureParameterBufferVP9 struct {
	SourceWidth, SourceHeight, Width, Height                                                      uint32
	Recon                                                                                         uint32
	References                                                                                    [8]uint32
	CodedBuffer, RefFlags, Fields                                                                 uint32
	Refresh, Quant                                                                                uint8
	LumaDC, ChromaAC, ChromaDC                                                                    int8
	FilterLevel, Sharpness                                                                        uint8
	RefDelta                                                                                      [4]int8
	ModeDelta                                                                                     [2]int8
	RefOffset, ModeOffset, FilterOffset, QuantOffset, PartitionOffset, SegmentOffset, SegmentBits uint16
	TileRows, TileColumns, SkipFrame, SkipCount                                                   uint8
	SkipSize                                                                                      uint32
	SegmentBlockSize                                                                              uint8
	_                                                                                             [3]uint8
	_                                                                                             [7]uint32
}

type EncSegmentParamsVP9 struct {
	Segments [8]struct {
		Flags       uint8
		FilterDelta int8
		QuantDelta  int16
		_           [4]uint32
	}
	_ [4]uint32
}
