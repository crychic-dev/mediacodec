package sys

const (
	ProfileVP8Version0_3  int32 = 14
	ProbabilityBufferType int32 = 13
)

// Layouts from va_dec_vp8.h.
type PictureParameterBufferVP8 struct {
	Width, Height                             uint32
	Last, Golden, Alt, OutOfLoop              uint32
	Fields                                    uint32
	Tree                                      [3]uint8
	Levels                                    [4]uint8
	RefDelta, ModeDelta                       [4]int8
	SkipProb, IntraProb, LastProb, GoldenProb uint8
	Y                                         [4]uint8
	UV                                        [3]uint8
	MV                                        [2][19]uint8
	Range, Value, Count                       uint8
	_                                         [4]uint32
}
type ProbabilityDataBufferVP8 struct {
	Coef [4][8][3][11]uint8
	_    [4]uint32
}
type IQMatrixBufferVP8 struct {
	Quant [4][6]uint16
	_     [4]uint32
}
type SliceParameterBufferVP8 struct {
	Size, Offset, Flag, MacroblockBits uint32
	Partitions                         uint8
	Sizes                              [9]uint32
	_                                  [4]uint32
}
