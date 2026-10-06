// Package fg implements AV1 film grain synthesis (spec 7.18.3): the random
// number process, grain template generation with auto-regressive filtering,
// scaling lookup initialization and the add-noise process with block
// overlap blending and output clipping.
//
// [Apply] runs the whole process for one frame. Output may alias input
// (in-place application is supported). The noise is produced stripe by
// stripe (32 luma rows), keeping only the previous stripe for vertical
// overlap, so memory use is proportional to the frame width.
package fg

// Params mirrors the film_grain_params() syntax elements (spec 5.9.30).
// Only elements used by the synthesis process are present; the *Plus128,
// *Minus8, *Minus6 and offset fields keep their coded (biased) values.
type Params struct {
	GrainSeed             uint16
	NumYPoints            int
	PointYValue           [14]uint8
	PointYScaling         [14]uint8
	ChromaScalingFromLuma bool
	NumCbPoints           int
	PointCbValue          [10]uint8
	PointCbScaling        [10]uint8
	NumCrPoints           int
	PointCrValue          [10]uint8
	PointCrScaling        [10]uint8
	GrainScalingMinus8    int
	ArCoeffLag            int
	ArCoeffsYPlus128      [24]uint8
	ArCoeffsCbPlus128     [25]uint8
	ArCoeffsCrPlus128     [25]uint8
	ArCoeffShiftMinus6    int
	GrainScaleShift       int
	CbMult                int
	CbLumaMult            int
	CbOffset              int
	CrMult                int
	CrLumaMult            int
	CrOffset              int
	OverlapFlag           bool
	ClipToRestrictedRange bool
}
