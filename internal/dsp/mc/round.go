package mc

import "github.com/taigrr/gav1n/internal/spec"

// MaxBlock is the largest supported prediction width/height.
const MaxBlock = 128

const (
	scaleOne = 1 << spec.SCALE_SUBPEL_BITS
	// maxInterRows bounds intermediateHeight for h=128 and step<=2048.
	maxInterRows = 2*MaxBlock + 8
)

// Rounding holds the rounding variables of spec 7.11.3.2.
type Rounding struct {
	Round0    int // InterRound0
	Round1    int // InterRound1
	PostRound int // InterPostRound
}

// RoundingVars derives InterRound0, InterRound1 and InterPostRound.
func RoundingVars(bitDepth int, isCompound bool) Rounding {
	r0 := 3
	r1 := 11
	if isCompound {
		r1 = 7
	}
	if bitDepth == 12 {
		r0 += 2
		if !isCompound {
			r1 -= 2
		}
	}
	return Rounding{Round0: r0, Round1: r1, PostRound: 2*spec.FILTER_BITS - (r0 + r1)}
}

func round2(x int32, n int) int32 {
	return (x + int32(1)<<n>>1) >> n
}

func round2i(x, n int) int {
	if n == 0 {
		return x
	}
	return (x + 1<<(n-1)) >> n
}

func round2Signed64(x int64, n int) int64 {
	if n == 0 {
		return x
	}
	if x >= 0 {
		return (x + 1<<(n-1)) >> n
	}
	return -((-x + 1<<(n-1)) >> n)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clip1(v int32, maxv int32) int32 {
	return min(max(v, 0), maxv)
}

// ScaleMV is the motion vector scaling process (7.11.3.3). x, y is the plane
// position of the block, mvRow/mvCol the motion vector (1/8 luma sample),
// subX/subY the plane subsampling, frameW/frameH = FrameWidth/FrameHeight and
// refUpscaledW/refH = RefUpscaledWidth/RefFrameHeight of the reference.
// It returns startX, startY (1/1024 sample) and stepX, stepY.
func ScaleMV(x, y, mvRow, mvCol, subX, subY, frameW, frameH, refUpscaledW, refH int) (startX, startY, stepX, stepY int) {
	xScale := int64((refUpscaledW<<spec.REF_SCALE_SHIFT)+frameW/2) / int64(frameW)
	yScale := int64((refH<<spec.REF_SCALE_SHIFT)+frameH/2) / int64(frameH)
	const halfSample = 1 << (spec.SUBPEL_BITS - 1)
	origX := int64((x << spec.SUBPEL_BITS) + ((2 * mvCol) >> subX) + halfSample)
	origY := int64((y << spec.SUBPEL_BITS) + ((2 * mvRow) >> subY) + halfSample)
	baseX := origX*xScale - (halfSample << spec.REF_SCALE_SHIFT)
	baseY := origY*yScale - (halfSample << spec.REF_SCALE_SHIFT)
	const off = (1 << (spec.SCALE_SUBPEL_BITS - spec.SUBPEL_BITS)) / 2
	const sh = spec.REF_SCALE_SHIFT + spec.SUBPEL_BITS - spec.SCALE_SUBPEL_BITS
	startX = int(round2Signed64(baseX, sh) + off)
	startY = int(round2Signed64(baseY, sh) + off)
	stepX = int(round2Signed64(xScale, spec.REF_SCALE_SHIFT-spec.SCALE_SUBPEL_BITS))
	stepY = int(round2Signed64(yScale, spec.REF_SCALE_SHIFT-spec.SCALE_SUBPEL_BITS))
	return
}
