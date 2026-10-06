package mc

// Literal transcriptions of the AV1 specification pseudo-code (7.11.3),
// used as the bit-exactness oracle for the optimized kernels.

import (
	"github.com/taigrr/gav1n/internal/spec"
)

func refRound2(x, n int) int {
	if n == 0 {
		return x
	}
	return (x + (1 << (n - 1))) >> n
}

func refRound2Signed(x, n int) int {
	if x >= 0 {
		return refRound2(x, n)
	}
	return -refRound2(-x, n)
}

func refClip3(lo, hi, v int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func refAbs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func refFloorLog2(x int) int {
	s := 0
	for x > 1 {
		x >>= 1
		s++
	}
	return s
}

type refRounding struct{ InterRound0, InterRound1, InterPostRound int }

func refRoundingVars(bitDepth int, isCompound bool) refRounding {
	var r refRounding
	r.InterRound0 = 3
	if isCompound {
		r.InterRound1 = 7
	} else {
		r.InterRound1 = 11
	}
	if bitDepth == 12 {
		r.InterRound0 = r.InterRound0 + 2
	}
	if bitDepth == 12 && !isCompound {
		r.InterRound1 = r.InterRound1 - 2
	}
	r.InterPostRound = 2*spec.FILTER_BITS - (r.InterRound0 + r.InterRound1)
	return r
}

// refBlockInterPred: 7.11.3.4. ref is indexed ref[row][col].
func refBlockInterPred(ref [][]int, lastX, lastY, x, y, xStep, yStep, w, h int, interpFilter [2]int, rr refRounding) [][]int {
	intermediateHeight := (((h-1)*yStep + (1 << spec.SCALE_SUBPEL_BITS) - 1) >> spec.SCALE_SUBPEL_BITS) + 8
	intermediate := make([][]int, intermediateHeight)
	f := interpFilter[1]
	if w <= 4 {
		if f == spec.EIGHTTAP || f == spec.EIGHTTAP_SHARP {
			f = 4
		} else if f == spec.EIGHTTAP_SMOOTH {
			f = 5
		}
	}
	for r := 0; r < intermediateHeight; r++ {
		intermediate[r] = make([]int, w)
		for c := 0; c < w; c++ {
			s := 0
			p := x + xStep*c
			for t := 0; t < 8; t++ {
				s += int(spec.Subpel_Filters[f][(p>>6)&spec.SUBPEL_MASK][t]) *
					ref[refClip3(0, lastY, (y>>10)+r-3)][refClip3(0, lastX, (p>>10)+t-3)]
			}
			intermediate[r][c] = refRound2(s, rr.InterRound0)
		}
	}
	f = interpFilter[0]
	if h <= 4 {
		if f == spec.EIGHTTAP || f == spec.EIGHTTAP_SHARP {
			f = 4
		} else if f == spec.EIGHTTAP_SMOOTH {
			f = 5
		}
	}
	pred := make([][]int, h)
	for r := 0; r < h; r++ {
		pred[r] = make([]int, w)
		for c := 0; c < w; c++ {
			s := 0
			p := (y & 1023) + yStep*r
			for t := 0; t < 8; t++ {
				s += int(spec.Subpel_Filters[f][(p>>6)&spec.SUBPEL_MASK][t]) * intermediate[(p>>10)+t][c]
			}
			pred[r][c] = refRound2(s, rr.InterRound1)
		}
	}
	return pred
}

func refResolveDivisor(d int) (divShift, divFactor int) {
	n := refFloorLog2(refAbs(d))
	e := refAbs(d) - (1 << n)
	var f int
	if n > spec.DIV_LUT_BITS {
		f = refRound2(e, n-spec.DIV_LUT_BITS)
	} else {
		f = e << (spec.DIV_LUT_BITS - n)
	}
	divShift = n + spec.DIV_LUT_PREC_BITS
	if d < 0 {
		divFactor = -int(spec.Div_Lut[f])
	} else {
		divFactor = int(spec.Div_Lut[f])
	}
	return
}

func refSetupShear(warpParams [6]int) (warpValid bool, alpha, beta, gamma, delta int) {
	alpha0 := refClip3(-32768, 32767, warpParams[2]-(1<<spec.WARPEDMODEL_PREC_BITS))
	beta0 := refClip3(-32768, 32767, warpParams[3])
	divShift, divFactor := refResolveDivisor(warpParams[2])
	v := warpParams[4] << spec.WARPEDMODEL_PREC_BITS
	gamma0 := refClip3(-32768, 32767, refRound2Signed(v*divFactor, divShift))
	w := warpParams[3] * warpParams[4]
	delta0 := refClip3(-32768, 32767, warpParams[5]-refRound2Signed(w*divFactor, divShift)-(1<<spec.WARPEDMODEL_PREC_BITS))
	alpha = refRound2Signed(alpha0, spec.WARP_PARAM_REDUCE_BITS) << spec.WARP_PARAM_REDUCE_BITS
	beta = refRound2Signed(beta0, spec.WARP_PARAM_REDUCE_BITS) << spec.WARP_PARAM_REDUCE_BITS
	gamma = refRound2Signed(gamma0, spec.WARP_PARAM_REDUCE_BITS) << spec.WARP_PARAM_REDUCE_BITS
	delta = refRound2Signed(delta0, spec.WARP_PARAM_REDUCE_BITS) << spec.WARP_PARAM_REDUCE_BITS
	warpValid = true
	if 4*refAbs(alpha)+7*refAbs(beta) >= (1 << spec.WARPEDMODEL_PREC_BITS) {
		warpValid = false
	}
	if 4*refAbs(gamma)+4*refAbs(delta) >= (1 << spec.WARPEDMODEL_PREC_BITS) {
		warpValid = false
	}
	return
}

func refLsProduct(a, b int) int { return ((a * b) >> 2) + (a + b) }

func refWarpEstimation(candList [][4]int, mv [2]int, miRow, miCol, w4, h4 int) (localWarpParams [6]int, localValid bool) {
	var A [2][2]int
	var Bx, By [2]int
	midY := miRow*4 + h4*2 - 1
	midX := miCol*4 + w4*2 - 1
	suy := midY * 8
	sux := midX * 8
	duy := suy + mv[0]
	dux := sux + mv[1]
	for i := 0; i < len(candList); i++ {
		sy := candList[i][0] - suy
		sx := candList[i][1] - sux
		dy := candList[i][2] - duy
		dx := candList[i][3] - dux
		if refAbs(sx-dx) < spec.LS_MV_MAX && refAbs(sy-dy) < spec.LS_MV_MAX {
			A[0][0] += refLsProduct(sx, sx) + 8
			A[0][1] += refLsProduct(sx, sy) + 4
			A[1][1] += refLsProduct(sy, sy) + 8
			Bx[0] += refLsProduct(sx, dx) + 8
			Bx[1] += refLsProduct(sy, dx) + 4
			By[0] += refLsProduct(sx, dy) + 4
			By[1] += refLsProduct(sy, dy) + 8
		}
	}
	det := A[0][0]*A[1][1] - A[0][1]*A[0][1]
	if det == 0 {
		return localWarpParams, false
	}
	localValid = true
	divShift, divFactor := refResolveDivisor(det)
	divShift -= spec.WARPEDMODEL_PREC_BITS
	if divShift < 0 {
		divFactor = divFactor << (-divShift)
		divShift = 0
	}
	nondiag := func(v int) int {
		return refClip3(-spec.WARPEDMODEL_NONDIAGAFFINE_CLAMP+1, spec.WARPEDMODEL_NONDIAGAFFINE_CLAMP-1,
			refRound2Signed(v*divFactor, divShift))
	}
	diag := func(v int) int {
		return refClip3((1<<spec.WARPEDMODEL_PREC_BITS)-spec.WARPEDMODEL_NONDIAGAFFINE_CLAMP+1,
			(1<<spec.WARPEDMODEL_PREC_BITS)+spec.WARPEDMODEL_NONDIAGAFFINE_CLAMP-1,
			refRound2Signed(v*divFactor, divShift))
	}
	localWarpParams[2] = diag(A[1][1]*Bx[0] - A[0][1]*Bx[1])
	localWarpParams[3] = nondiag(-A[0][1]*Bx[0] + A[0][0]*Bx[1])
	localWarpParams[4] = nondiag(A[1][1]*By[0] - A[0][1]*By[1])
	localWarpParams[5] = diag(-A[0][1]*By[0] + A[0][0]*By[1])
	mvx := mv[1]
	mvy := mv[0]
	vx := mvx*(1<<(spec.WARPEDMODEL_PREC_BITS-3)) -
		(midX*(localWarpParams[2]-(1<<spec.WARPEDMODEL_PREC_BITS)) + midY*localWarpParams[3])
	vy := mvy*(1<<(spec.WARPEDMODEL_PREC_BITS-3)) -
		(midX*localWarpParams[4] + midY*(localWarpParams[5]-(1<<spec.WARPEDMODEL_PREC_BITS)))
	localWarpParams[0] = refClip3(-spec.WARPEDMODEL_TRANS_CLAMP, spec.WARPEDMODEL_TRANS_CLAMP-1, vx)
	localWarpParams[1] = refClip3(-spec.WARPEDMODEL_TRANS_CLAMP, spec.WARPEDMODEL_TRANS_CLAMP-1, vy)
	return
}

// refBlockWarp: 7.11.3.5 for one (i8, j8), merged into pred.
func refBlockWarp(pred [][]int, ref [][]int, lastX, lastY int, warpParams [6]int, x, y, i8, j8, w, h, subX, subY int, rr refRounding) {
	srcX := (x + j8*8 + 4) << subX
	srcY := (y + i8*8 + 4) << subY
	dstX := warpParams[2]*srcX + warpParams[3]*srcY + warpParams[0]
	dstY := warpParams[4]*srcX + warpParams[5]*srcY + warpParams[1]
	_, alpha, beta, gamma, delta := refSetupShear(warpParams)
	var intermediate [15][8]int
	x4 := dstX >> subX
	y4 := dstY >> subY
	ix4 := x4 >> spec.WARPEDMODEL_PREC_BITS
	sx4 := x4 & ((1 << spec.WARPEDMODEL_PREC_BITS) - 1)
	iy4 := y4 >> spec.WARPEDMODEL_PREC_BITS
	sy4 := y4 & ((1 << spec.WARPEDMODEL_PREC_BITS) - 1)
	for i1 := -7; i1 < 8; i1++ {
		for i2 := -4; i2 < 4; i2++ {
			sx := sx4 + alpha*i2 + beta*i1
			offs := refRound2(sx, spec.WARPEDDIFF_PREC_BITS) + spec.WARPEDPIXEL_PREC_SHIFTS
			s := 0
			for i3 := 0; i3 < 8; i3++ {
				s += int(spec.Warped_Filters[offs][i3]) *
					ref[refClip3(0, lastY, iy4+i1)][refClip3(0, lastX, ix4+i2-3+i3)]
			}
			intermediate[(i1 + 7)][(i2 + 4)] = refRound2(s, rr.InterRound0)
		}
	}
	for i1 := -4; i1 < min(4, h-i8*8-4); i1++ {
		for i2 := -4; i2 < min(4, w-j8*8-4); i2++ {
			sy := sy4 + gamma*i2 + delta*i1
			offs := refRound2(sy, spec.WARPEDDIFF_PREC_BITS) + spec.WARPEDPIXEL_PREC_SHIFTS
			s := 0
			for i3 := 0; i3 < 8; i3++ {
				s += int(spec.Warped_Filters[offs][i3]) * intermediate[(i1 + i3 + 4)][(i2+4)]
			}
			pred[i8*8+i1+4][j8*8+i2+4] = refRound2(s, rr.InterRound1)
		}
	}
}

func refInitWedgeMasks() (wedgeMasks [spec.BLOCK_SIZES][2][spec.WEDGE_TYPES][][]int) {
	var MasterMask [6][spec.MASK_MASTER_SIZE][spec.MASK_MASTER_SIZE]int
	w := spec.MASK_MASTER_SIZE
	h := spec.MASK_MASTER_SIZE
	for j := 0; j < w; j++ {
		shift := spec.MASK_MASTER_SIZE / 4
		for i := 0; i < h; i += 2 {
			MasterMask[spec.WEDGE_OBLIQUE63][i][j] = int(spec.Wedge_Master_Oblique_Even[refClip3(0, spec.MASK_MASTER_SIZE-1, j-shift)])
			shift -= 1
			MasterMask[spec.WEDGE_OBLIQUE63][i+1][j] = int(spec.Wedge_Master_Oblique_Odd[refClip3(0, spec.MASK_MASTER_SIZE-1, j-shift)])
			MasterMask[spec.WEDGE_VERTICAL][i][j] = int(spec.Wedge_Master_Vertical[j])
			MasterMask[spec.WEDGE_VERTICAL][i+1][j] = int(spec.Wedge_Master_Vertical[j])
		}
	}
	for i := 0; i < h; i++ {
		for j := 0; j < w; j++ {
			msk := MasterMask[spec.WEDGE_OBLIQUE63][i][j]
			MasterMask[spec.WEDGE_OBLIQUE27][j][i] = msk
			MasterMask[spec.WEDGE_OBLIQUE117][i][w-1-j] = 64 - msk
			MasterMask[spec.WEDGE_OBLIQUE153][w-1-j][i] = 64 - msk
			MasterMask[spec.WEDGE_HORIZONTAL][j][i] = MasterMask[spec.WEDGE_VERTICAL][i][j]
		}
	}
	blockShapeRef := func(bsize int) int {
		w4 := spec.Num_4x4_Blocks_Wide[bsize]
		h4 := spec.Num_4x4_Blocks_High[bsize]
		if h4 > w4 {
			return 0
		} else if h4 < w4 {
			return 1
		}
		return 2
	}
	for bsize := spec.BLOCK_8X8; bsize < spec.BLOCK_SIZES; bsize++ {
		if spec.Wedge_Bits[bsize] > 0 {
			w = 4 * int(spec.Num_4x4_Blocks_Wide[bsize])
			h = 4 * int(spec.Num_4x4_Blocks_High[bsize])
			for wedge := 0; wedge < spec.WEDGE_TYPES; wedge++ {
				dir := int(spec.Wedge_Codebook[blockShapeRef(bsize)][wedge][0])
				xoff := spec.MASK_MASTER_SIZE/2 - ((int(spec.Wedge_Codebook[blockShapeRef(bsize)][wedge][1]) * w) >> 3)
				yoff := spec.MASK_MASTER_SIZE/2 - ((int(spec.Wedge_Codebook[blockShapeRef(bsize)][wedge][2]) * h) >> 3)
				sum := 0
				for i := 0; i < w; i++ {
					sum += MasterMask[dir][yoff][xoff+i]
				}
				for i := 1; i < h; i++ {
					sum += MasterMask[dir][yoff+i][xoff]
				}
				avg := (sum + (w+h-1)/2) / (w + h - 1)
				flipSign := 0
				if avg < 32 {
					flipSign = 1
				}
				a := make([][]int, h)
				b := make([][]int, h)
				for i := 0; i < h; i++ {
					a[i] = make([]int, w)
					b[i] = make([]int, w)
					for j := 0; j < w; j++ {
						a[i][j] = MasterMask[dir][yoff+i][xoff+j]
						b[i][j] = 64 - MasterMask[dir][yoff+i][xoff+j]
					}
				}
				wedgeMasks[bsize][flipSign][wedge] = a
				wedgeMasks[bsize][1-flipSign][wedge] = b
			}
		}
	}
	return
}

func refDiffWeightMask(preds [2][][]int, w, h int, maskType bool, bitDepth int, rr refRounding) [][]int {
	Mask := make([][]int, h)
	for i := 0; i < h; i++ {
		Mask[i] = make([]int, w)
		for j := 0; j < w; j++ {
			diff := refAbs(preds[0][i][j] - preds[1][i][j])
			diff = refRound2(diff, (bitDepth-8)+rr.InterPostRound)
			m := refClip3(0, 64, 38+diff/16)
			if maskType {
				Mask[i][j] = 64 - m
			} else {
				Mask[i][j] = m
			}
		}
	}
	return Mask
}

func refIIMask(w, h, interintraMode int) [][]int {
	Mask := make([][]int, h)
	sizeScale := spec.MAX_SB_SIZE / max(h, w)
	for i := 0; i < h; i++ {
		Mask[i] = make([]int, w)
		for j := 0; j < w; j++ {
			if interintraMode == spec.II_V_PRED {
				Mask[i][j] = int(spec.Ii_Weights_1d[i*sizeScale])
			} else if interintraMode == spec.II_H_PRED {
				Mask[i][j] = int(spec.Ii_Weights_1d[j*sizeScale])
			} else if interintraMode == spec.II_SMOOTH_PRED {
				Mask[i][j] = int(spec.Ii_Weights_1d[min(i, j)*sizeScale])
			} else {
				Mask[i][j] = 32
			}
		}
	}
	return Mask
}

func refClip1(v, bitDepth int) int { return refClip3(0, (1<<bitDepth)-1, v) }

// refMaskBlend: 7.11.3.14, CurrFrame is cur (indexed from dstX/dstY = 0).
func refMaskBlend(cur [][]int, preds [2][][]int, Mask [][]int, w, h, subX, subY int, interintra, wedgeInterintra bool, bitDepth int, rr refRounding) {
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var m int
			if (subX == 0 && subY == 0) || (interintra && !wedgeInterintra) {
				m = Mask[y][x]
			} else if subX != 0 && subY == 0 {
				m = refRound2(Mask[y][2*x]+Mask[y][2*x+1], 1)
			} else {
				m = refRound2(Mask[2*y][2*x]+Mask[2*y][2*x+1]+Mask[2*y+1][2*x]+Mask[2*y+1][2*x+1], 2)
			}
			if interintra {
				pred0 := refClip1(refRound2(preds[0][y][x], rr.InterPostRound), bitDepth)
				pred1 := cur[y][x]
				cur[y][x] = refRound2(m*pred1+(64-m)*pred0, 6)
			} else {
				pred0 := preds[0][y][x]
				pred1 := preds[1][y][x]
				cur[y][x] = refClip1(refRound2(m*pred0+(64-m)*pred1, 6+rr.InterPostRound), bitDepth)
			}
		}
	}
}

func refDistanceWeights(dist [2]int) (FwdWeight, BckWeight int) {
	for i := range dist {
		dist[i] = refClip3(0, spec.MAX_FRAME_DISTANCE, refAbs(dist[i]))
	}
	d0 := dist[1]
	d1 := dist[0]
	order := 0
	if d0 <= d1 {
		order = 1
	}
	if d0 == 0 || d1 == 0 {
		FwdWeight = int(spec.Quant_Dist_Lookup[3][order])
		BckWeight = int(spec.Quant_Dist_Lookup[3][1-order])
		return
	}
	i := 0
	for i = 0; i < 3; i++ {
		c0 := int(spec.Quant_Dist_Weight[i][order])
		c1 := int(spec.Quant_Dist_Weight[i][1-order])
		if order != 0 {
			if d0*c0 > d1*c1 {
				break
			}
		} else {
			if d0*c0 < d1*c1 {
				break
			}
		}
	}
	FwdWeight = int(spec.Quant_Dist_Lookup[i][order])
	BckWeight = int(spec.Quant_Dist_Lookup[i][1-order])
	return
}

func refOverlapBlend(cur [][]int, obmcPred [][]int, predW, predH, pass int, mask []uint8) {
	for i := 0; i < predH; i++ {
		for j := 0; j < predW; j++ {
			var m int
			if pass == 0 {
				m = int(mask[i])
			} else {
				m = int(mask[j])
			}
			cur[i][j] = refRound2(m*cur[i][j]+(64-m)*obmcPred[i][j], 6)
		}
	}
}

func refScaleMV(x, y int, mv [2]int, subX, subY, frameWidth, frameHeight, refUpscaledWidth, refFrameHeight int) (startX, startY, stepX, stepY int) {
	xScale := ((refUpscaledWidth << spec.REF_SCALE_SHIFT) + (frameWidth / 2)) / frameWidth
	yScale := ((refFrameHeight << spec.REF_SCALE_SHIFT) + (frameHeight / 2)) / frameHeight
	halfSample := 1 << (spec.SUBPEL_BITS - 1)
	origX := ((x << spec.SUBPEL_BITS) + ((2 * mv[1]) >> subX) + halfSample)
	origY := ((y << spec.SUBPEL_BITS) + ((2 * mv[0]) >> subY) + halfSample)
	baseX := (origX*xScale - (halfSample << spec.REF_SCALE_SHIFT))
	baseY := (origY*yScale - (halfSample << spec.REF_SCALE_SHIFT))
	off := ((1 << (spec.SCALE_SUBPEL_BITS - spec.SUBPEL_BITS)) / 2)
	startX = (refRound2Signed(baseX, spec.REF_SCALE_SHIFT+spec.SUBPEL_BITS-spec.SCALE_SUBPEL_BITS) + off)
	startY = (refRound2Signed(baseY, spec.REF_SCALE_SHIFT+spec.SUBPEL_BITS-spec.SCALE_SUBPEL_BITS) + off)
	stepX = refRound2Signed(xScale, spec.REF_SCALE_SHIFT-spec.SCALE_SUBPEL_BITS)
	stepY = refRound2Signed(yScale, spec.REF_SCALE_SHIFT-spec.SCALE_SUBPEL_BITS)
	return
}
