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
