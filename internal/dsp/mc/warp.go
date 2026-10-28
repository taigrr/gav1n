package mc

import (
	"math/bits"

	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// Shear holds the outputs alpha, beta, gamma, delta of the setup shear process.
type Shear struct {
	Alpha, Beta, Gamma, Delta int
}

// ResolveDivisor is the resolve divisor process (7.11.3.7). d must be non-zero.
func ResolveDivisor(d int64) (divShift int, divFactor int64) {
	absD := d
	if absD < 0 {
		absD = -absD
	}
	n := bits.Len64(uint64(absD)) - 1
	e := absD - int64(1)<<n
	var f int64
	if n > spec.DIV_LUT_BITS {
		f = (e + int64(1)<<(n-spec.DIV_LUT_BITS-1)) >> (n - spec.DIV_LUT_BITS)
	} else {
		f = e << (spec.DIV_LUT_BITS - n)
	}
	divShift = n + spec.DIV_LUT_PREC_BITS
	divFactor = int64(spec.Div_Lut[f])
	if d < 0 {
		divFactor = -divFactor
	}
	return
}

func clamp64(v, lo, hi int64) int64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// SetupShear is the setup shear process (7.11.3.6) applied to warpParams.
func SetupShear(warpParams *[6]int) (Shear, bool) {
	const one = 1 << spec.WARPEDMODEL_PREC_BITS
	alpha0 := clamp64(int64(warpParams[2]-one), -32768, 32767)
	beta0 := clamp64(int64(warpParams[3]), -32768, 32767)
	divShift, divFactor := ResolveDivisor(int64(warpParams[2]))
	v := int64(warpParams[4]) << spec.WARPEDMODEL_PREC_BITS
	gamma0 := clamp64(round2Signed64(v*divFactor, divShift), -32768, 32767)
	w := int64(warpParams[3]) * int64(warpParams[4])
	delta0 := clamp64(int64(warpParams[5])-round2Signed64(w*divFactor, divShift)-one, -32768, 32767)
	reduce := func(x int64) int {
		return int(round2Signed64(x, spec.WARP_PARAM_REDUCE_BITS) << spec.WARP_PARAM_REDUCE_BITS)
	}
	s := Shear{Alpha: reduce(alpha0), Beta: reduce(beta0), Gamma: reduce(gamma0), Delta: reduce(delta0)}
	valid := true
	if 4*abs(s.Alpha)+7*abs(s.Beta) >= one {
		valid = false
	}
	if 4*abs(s.Gamma)+4*abs(s.Delta) >= one {
		valid = false
	}
	return s, valid
}

// WarpEstimation is the warp estimation process (7.11.3.8). cands holds
// CandList[0..NumSamples) entries {sy, sx, dy, dx}; mvRow/mvCol is Mv[0];
// miRow, miCol, w4, h4 describe the block (w4 = Num_4x4_Blocks_Wide[MiSize]).
// It returns LocalWarpParams and LocalValid.
func WarpEstimation(cands [][4]int, mvRow, mvCol, miRow, miCol, w4, h4 int) ([6]int, bool) {
	var params [6]int
	var a00, a01, a11, bx0, bx1, by0, by1 int64
	midY := miRow*4 + h4*2 - 1
	midX := miCol*4 + w4*2 - 1
	suy := midY * 8
	sux := midX * 8
	duy := suy + mvRow
	dux := sux + mvCol
	lsProduct := func(a, b int64) int64 { return ((a * b) >> 2) + (a + b) }
	for _, cand := range cands {
		sy := int64(cand[0] - suy)
		sx := int64(cand[1] - sux)
		dy := int64(cand[2] - duy)
		dx := int64(cand[3] - dux)
		if abs(int(sx-dx)) < spec.LS_MV_MAX && abs(int(sy-dy)) < spec.LS_MV_MAX {
			a00 += lsProduct(sx, sx) + 8
			a01 += lsProduct(sx, sy) + 4
			a11 += lsProduct(sy, sy) + 8
			bx0 += lsProduct(sx, dx) + 8
			bx1 += lsProduct(sy, dx) + 4
			by0 += lsProduct(sx, dy) + 4
			by1 += lsProduct(sy, dy) + 8
		}
	}
	det := a00*a11 - a01*a01
	if det == 0 {
		return params, false
	}
	divShift, divFactor := ResolveDivisor(det)
	divShift -= spec.WARPEDMODEL_PREC_BITS
	if divShift < 0 {
		divFactor <<= -divShift
		divShift = 0
	}
	const one = 1 << spec.WARPEDMODEL_PREC_BITS
	const nd = spec.WARPEDMODEL_NONDIAGAFFINE_CLAMP
	nondiag := func(v int64) int {
		return int(clamp64(round2Signed64(v*divFactor, divShift), -nd+1, nd-1))
	}
	diag := func(v int64) int {
		return int(clamp64(round2Signed64(v*divFactor, divShift), one-nd+1, one+nd-1))
	}
	params[2] = diag(a11*bx0 - a01*bx1)
	params[3] = nondiag(-a01*bx0 + a00*bx1)
	params[4] = nondiag(a11*by0 - a01*by1)
	params[5] = diag(-a01*by0 + a00*by1)
	vx := int64(mvCol)*(1<<(spec.WARPEDMODEL_PREC_BITS-3)) -
		(int64(midX)*int64(params[2]-one) + int64(midY)*int64(params[3]))
	vy := int64(mvRow)*(1<<(spec.WARPEDMODEL_PREC_BITS-3)) -
		(int64(midX)*int64(params[4]) + int64(midY)*int64(params[5]-one))
	const tc = spec.WARPEDMODEL_TRANS_CLAMP
	params[0] = int(clamp64(vx, -tc, tc-1))
	params[1] = int(clamp64(vy, -tc, tc-1))
	return params, true
}

// BlockWarp runs the block warp process (7.11.3.5) for every 8x8 sub-block
// (i8, j8) of a w x h block (w, h >= 8) at plane position x, y, writing into
// dst (stride dstStride). warpParams is LocalWarpParams or gm_params[ref];
// they must be valid per SetupShear.
func BlockWarp[P pixel.Pixel](dst []int32, dstStride int, ref []P, refStride, lastX, lastY int, warpParams *[6]int, x, y, w, h, subX, subY int, rnd Rounding) {
	shear, _ := SetupShear(warpParams)
	for i8 := 0; i8 <= (h-1)>>3; i8++ {
		for j8 := 0; j8 <= (w-1)>>3; j8++ {
			bw := min(8, w-j8*8)
			bh := min(8, h-i8*8)
			warp8x8(dst[i8*8*dstStride+j8*8:], dstStride, ref, refStride, lastX, lastY, warpParams, shear,
				x+j8*8, y+i8*8, bw, bh, subX, subY, rnd)
		}
	}
}

func warp8x8[P pixel.Pixel](dst []int32, dstStride int, ref []P, refStride, lastX, lastY int, wp *[6]int, sh Shear, bx, by, bw, bh, subX, subY int, rnd Rounding) {
	if warp8x8SIMD(dst, dstStride, ref, refStride, lastX, lastY, wp, sh, bx, by, bw, bh, subX, subY, rnd) {
		return
	}
	srcX := int64((bx + 4) << subX)
	srcY := int64((by + 4) << subY)
	dstX := int64(wp[2])*srcX + int64(wp[3])*srcY + int64(wp[0])
	dstY := int64(wp[4])*srcX + int64(wp[5])*srcY + int64(wp[1])
	x4 := dstX >> subX
	y4 := dstY >> subY
	const precMask = (1 << spec.WARPEDMODEL_PREC_BITS) - 1
	ix4 := int(x4 >> spec.WARPEDMODEL_PREC_BITS)
	sx4 := int(x4 & precMask)
	iy4 := int(y4 >> spec.WARPEDMODEL_PREC_BITS)
	sy4 := int(y4 & precMask)

	var inter [15][8]int32
	var row [15]int32
	r0, r1 := rnd.Round0, rnd.Round1
	for i1 := -7; i1 < 8; i1++ {
		srcRow := ref[clampInt(iy4+i1, 0, lastY)*refStride:]
		loadRow(row[:], srcRow, ix4-7, lastX)
		sxRow := sx4 + sh.Beta*i1
		for i2 := -4; i2 < 4; i2++ {
			sx := sxRow + sh.Alpha*i2
			offs := round2i(sx, spec.WARPEDDIFF_PREC_BITS) + spec.WARPEDPIXEL_PREC_SHIFTS
			f := &spec.Warped_Filters[offs]
			s := row[i2+4 : i2+12 : i2+12]
			sum := int32(f[0])*s[0] + int32(f[1])*s[1] + int32(f[2])*s[2] + int32(f[3])*s[3] +
				int32(f[4])*s[4] + int32(f[5])*s[5] + int32(f[6])*s[6] + int32(f[7])*s[7]
			inter[i1+7][i2+4] = round2(sum, r0)
		}
	}
	for i1 := -4; i1 < bh-4; i1++ {
		d := dst[(i1+4)*dstStride:]
		syRow := sy4 + sh.Delta*i1
		for i2 := -4; i2 < bw-4; i2++ {
			sy := syRow + sh.Gamma*i2
			offs := round2i(sy, spec.WARPEDDIFF_PREC_BITS) + spec.WARPEDPIXEL_PREC_SHIFTS
			f := &spec.Warped_Filters[offs]
			c := i2 + 4
			b := i1 + 4
			sum := int32(f[0])*inter[b][c] + int32(f[1])*inter[b+1][c] + int32(f[2])*inter[b+2][c] +
				int32(f[3])*inter[b+3][c] + int32(f[4])*inter[b+4][c] + int32(f[5])*inter[b+5][c] +
				int32(f[6])*inter[b+6][c] + int32(f[7])*inter[b+7][c]
			d[c] = round2(sum, r1)
		}
	}
}
