package decoder

import (
	"github.com/taigrr/gav1n/internal/dsp/ipred"
	"github.com/taigrr/gav1n/internal/dsp/itx"
	"github.com/taigrr/gav1n/internal/dsp/mc"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
	"time"
)

const bdStride = 34 // BlockDecoded rows/cols: -1..32 inclusive

type reconImpl[P pixel.Pixel] struct {
	planes [3][]P
	stride [3]int

	blockDecoded [3][bdStride * bdStride]bool

	above [2*64 + 32]P
	left  [2*64 + 32]P

	preds  [2][mc.MaxBlock * mc.MaxBlock]int32
	mask   [mc.MaxBlock * mc.MaxBlock]uint8
	obmc   [mc.MaxBlock * 64]P
	obmcP  [mc.MaxBlock * 64]int32
	cflAC  [32 * 32]int16
	params ipred.Params
}

func planeData[P pixel.Pixel](f *Frame, p int) []P {
	var z P
	switch any(z).(type) {
	case uint8:
		return any(f.Pix8[p]).([]P)
	default:
		return any(f.Pix16[p]).([]P)
	}
}

func newRecon[P pixel.Pixel](f *Frame) *reconImpl[P] {
	r := &reconImpl[P]{}
	r.bind(f)
	return r
}

func (r *reconImpl[P]) bind(f *Frame) {
	for p := 0; p < f.NumPlanes; p++ {
		r.planes[p] = planeData[P](f, p)
		r.stride[p] = f.Stride[p]
	}
}

func (r *reconImpl[P]) bd(plane, y, x int) *bool {
	return &r.blockDecoded[plane][(y+1)*bdStride+x+1]
}

func (r *reconImpl[P]) clearBlockDecoded(t *tileState, row, col, sbSize4 int) {
	for plane := 0; plane < t.seq.NumPlanes; plane++ {
		subX, subY := 0, 0
		if plane > 0 {
			subX, subY = t.seq.SubsamplingX, t.seq.SubsamplingY
		}
		sbWidth4 := (t.miColEnd - col) >> uint(subX)
		sbHeight4 := (t.miRowEnd - row) >> uint(subY)
		for y := -1; y <= sbSize4>>uint(subY); y++ {
			for x := -1; x <= sbSize4>>uint(subX); x++ {
				v := false
				if y < 0 && x < sbWidth4 {
					v = true
				} else if x < 0 && y < sbHeight4 {
					v = true
				}
				*r.bd(plane, y, x) = v
			}
		}
		*r.bd(plane, sbSize4>>uint(subY), -1) = false
	}
}

func (r *reconImpl[P]) markDecoded(t *tileState, plane, sbRow4, sbCol4, stepX, stepY int) {
	for i := 0; i < stepY; i++ {
		for j := 0; j < stepX; j++ {
			y, x := sbRow4+i, sbCol4+j
			if y < bdStride-1 && x < bdStride-1 {
				*r.bd(plane, y, x) = true
			}
		}
	}
}

func isSmoothMode(m int) bool {
	return m == spec.SMOOTH_PRED || m == spec.SMOOTH_V_PRED || m == spec.SMOOTH_H_PRED
}

func (t *tileState) isSmooth(row, col, plane int) bool {
	mi := t.fmi.At(row, col)
	if plane == 0 {
		return isSmoothMode(int(mi.YMode))
	}
	if mi.RefFrame[0] > spec.INTRA_FRAME {
		return false
	}
	return isSmoothMode(int(mi.UVMode))
}

func (t *tileState) getFilterType(plane int) bool {
	b := &t.b
	subX, subY := t.seq.SubsamplingX, t.seq.SubsamplingY
	aboveSmooth, leftSmooth := false, false
	availU, availL := b.availU, b.availL
	if plane > 0 {
		availU, availL = b.availUChroma, b.availLChroma
	}
	if availU {
		r, c := b.miRow-1, b.miCol
		if plane > 0 {
			if subX != 0 && b.miCol&1 == 0 {
				c++
			}
			if subY != 0 && b.miRow&1 != 0 {
				r--
			}
		}
		aboveSmooth = t.isSmooth(r, c, plane)
	}
	if availL {
		r, c := b.miRow, b.miCol-1
		if plane > 0 {
			if subX != 0 && b.miCol&1 != 0 {
				c--
			}
			if subY != 0 && b.miRow&1 == 0 {
				r++
			}
		}
		leftSmooth = t.isSmooth(r, c, plane)
	}
	return aboveSmooth || leftSmooth
}

// predictIntra implements the intra prediction process general section.
func (r *reconImpl[P]) predictIntra(t *tileState, plane, x, y int, haveLeft, haveAbove, haveAboveRight, haveBelowLeft bool, mode, log2W, log2H int) {
	b := &t.b
	fh := t.fh
	bitDepth := t.seq.BitDepth
	w := 1 << uint(log2W)
	h := 1 << uint(log2H)
	maxX := fh.MiCols*spec.MI_SIZE - 1
	maxY := fh.MiRows*spec.MI_SIZE - 1
	if plane > 0 {
		maxX = ((fh.MiCols * spec.MI_SIZE) >> uint(t.seq.SubsamplingX)) - 1
		maxY = ((fh.MiRows * spec.MI_SIZE) >> uint(t.seq.SubsamplingY)) - 1
	}
	pix := r.planes[plane]
	st := r.stride[plane]
	n := w + h
	above := r.above[:n]
	left := r.left[:n]
	switch {
	case !haveAbove && haveLeft:
		v := pix[y*st+x-1]
		for i := range above {
			above[i] = v
		}
	case !haveAbove && !haveLeft:
		v := P((1 << uint(bitDepth-1)) - 1)
		for i := range above {
			above[i] = v
		}
	default:
		ar := w
		if haveAboveRight {
			ar = 2 * w
		}
		aboveLimit := min(maxX, x+ar-1)
		row := pix[(y-1)*st:]
		for i := range above {
			above[i] = row[min(aboveLimit, x+i)]
		}
	}
	switch {
	case !haveLeft && haveAbove:
		v := pix[(y-1)*st+x]
		for i := range left {
			left[i] = v
		}
	case !haveLeft && !haveAbove:
		v := P((1 << uint(bitDepth-1)) + 1)
		for i := range left {
			left[i] = v
		}
	default:
		bl := h
		if haveBelowLeft {
			bl = 2 * h
		}
		leftLimit := min(maxY, y+bl-1)
		for i := range left {
			left[i] = pix[min(leftLimit, y+i)*st+x-1]
		}
	}
	var topLeft P
	switch {
	case haveAbove && haveLeft:
		topLeft = pix[(y-1)*st+x-1]
	case haveAbove:
		topLeft = pix[(y-1)*st+x]
	case haveLeft:
		topLeft = pix[y*st+x-1]
	default:
		topLeft = P(1 << uint(bitDepth-1))
	}
	p := &r.params
	p.HaveLeft, p.HaveAbove = haveLeft, haveAbove
	if plane == 0 {
		p.AngleDelta = b.angleDeltaY
		p.UseFilterIntra = b.useFilterIntra
	} else {
		p.AngleDelta = b.angleDeltaUV
		p.UseFilterIntra = false
	}
	p.FilterIntraMode = b.filterIntraMode
	p.EnableEdgeFilter = t.seq.EnableIntraEdgeFilter
	if p.EnableEdgeFilter && isDirectionalMode(mode) {
		p.SmoothNeighbor = t.getFilterType(plane)
	} else {
		p.SmoothNeighbor = false
	}
	p.AboveInFrame = maxX - x + 1
	p.LeftInFrame = maxY - y + 1
	ipred.Predict(pix[y*st+x:], st, mode, w, h, above, left, topLeft, p, bitDepth)
}

func (r *reconImpl[P]) predictTx(t *tileState, plane, startX, startY, txSz, x, y int) {
	b := &t.b
	subX, subY := 0, 0
	if plane > 0 {
		subX, subY = t.seq.SubsamplingX, t.seq.SubsamplingY
	}
	pix := r.planes[plane]
	st := r.stride[plane]
	w := int(spec.Tx_Width[txSz])
	h := int(spec.Tx_Height[txSz])
	if (plane == 0 && b.paletteSizeY > 0) || (plane != 0 && b.paletteSizeUV > 0) {
		var pal []uint16
		var cmap []uint8
		switch plane {
		case 0:
			pal, cmap = b.paletteColorsY[:], t.pal.colorMapY[:]
		case 1:
			pal, cmap = b.paletteColorsU[:], t.pal.colorMapUV[:]
		default:
			pal, cmap = b.paletteColorsV[:], t.pal.colorMapUV[:]
		}
		ipred.Palette(pix[startY*st+startX:], st, w, h, pal, cmap[(y*4)*64+x*4:], 64)
		return
	}
	isCfl := plane > 0 && b.uvMode == spec.UV_CFL_PRED
	mode := b.yMode
	if plane > 0 {
		mode = b.uvMode
		if isCfl {
			mode = spec.DC_PRED
		}
	}
	row := (startY << uint(subY)) >> spec.MI_SIZE_LOG2
	col := (startX << uint(subX)) >> spec.MI_SIZE_LOG2
	sbMask := 15
	if t.seq.Use128x128 {
		sbMask = 31
	}
	sbr := (row & sbMask) >> uint(subY)
	sbc := (col & sbMask) >> uint(subX)
	stepX := w >> 2
	stepY := h >> 2
	availL, availU := b.availL, b.availU
	if plane > 0 {
		availL, availU = b.availLChroma, b.availUChroma
	}
	haveAboveRight := *r.bd(plane, sbr-1, sbc+stepX)
	haveBelowLeft := *r.bd(plane, sbr+stepY, sbc-1)
	r.predictIntra(t, plane, startX, startY, availL || x > 0, availU || y > 0,
		haveAboveRight, haveBelowLeft, mode, int(spec.Tx_Width_Log2[txSz]), int(spec.Tx_Height_Log2[txSz]))
	if isCfl {
		alpha := b.cflAlphaU
		if plane == 2 {
			alpha = b.cflAlphaV
		}
		lx := startX << uint(subX)
		ly := startY << uint(subY)
		luma := r.planes[0]
		lst := r.stride[0]
		ac := r.cflAC[:w*h]
		ipred.CflAC(ac, luma[ly*lst+lx:], lst, w, h, subX, subY, b.maxLumaW-lx, b.maxLumaH-ly)
		ipred.CflPredict(pix[startY*st+startX:], st, w, h, ac, alpha, t.seq.BitDepth)
	}
}

func (r *reconImpl[P]) reconstruct(t *tileState, plane, startX, startY, txSz, txType, eob int) {
	pix := r.planes[plane]
	st := r.stride[plane]
	itx.InvTxfmAdd(pix[startY*st+startX:], st, t.dequant[:], txSz, txType, eob, t.b.lossless, t.seq.BitDepth)
}

func (r *reconImpl[P]) computePrediction(t *tileState) {
	b := &t.b
	seq := t.seq
	sbMask := 15
	if seq.Use128x128 {
		sbMask = 31
	}
	subBlockMiRow := b.miRow & sbMask
	subBlockMiCol := b.miCol & sbMask
	planes := 1
	if b.hasChroma {
		planes = 3
	}
	for plane := 0; plane < planes; plane++ {
		planeSz := t.planeResidualSize(b.miSize, plane)
		num4x4W := int(spec.Num_4x4_Blocks_Wide[planeSz])
		num4x4H := int(spec.Num_4x4_Blocks_High[planeSz])
		log2W := spec.MI_SIZE_LOG2 + int(spec.Mi_Width_Log2[planeSz])
		log2H := spec.MI_SIZE_LOG2 + int(spec.Mi_Height_Log2[planeSz])
		subX, subY := 0, 0
		if plane > 0 {
			subX, subY = seq.SubsamplingX, seq.SubsamplingY
		}
		baseX := (b.miCol >> uint(subX)) * spec.MI_SIZE
		baseY := (b.miRow >> uint(subY)) * spec.MI_SIZE
		candRow := (b.miRow >> uint(subY)) << uint(subY)
		candCol := (b.miCol >> uint(subX)) << uint(subX)
		isII := b.isInter && b.refFrame[1] == spec.INTRA_FRAME
		if isII {
			var mode int
			switch b.interintraMode {
			case spec.II_DC_PRED:
				mode = spec.DC_PRED
			case spec.II_V_PRED:
				mode = spec.V_PRED
			case spec.II_H_PRED:
				mode = spec.H_PRED
			default:
				mode = spec.SMOOTH_PRED
			}
			availL, availU := b.availL, b.availU
			if plane > 0 {
				availL, availU = b.availLChroma, b.availUChroma
			}
			r.predictIntra(t, plane, baseX, baseY, availL, availU,
				*r.bd(plane, (subBlockMiRow>>uint(subY))-1, (subBlockMiCol>>uint(subX))+num4x4W),
				*r.bd(plane, (subBlockMiRow>>uint(subY))+num4x4H, (subBlockMiCol>>uint(subX))-1),
				mode, log2W, log2H)
		}
		if b.isInter {
			predW := blockWidth(b.miSize) >> uint(subX)
			predH := blockHeight(b.miSize) >> uint(subY)
			someUseIntra := false
			// When the plane block starts at the block itself, every
			// position scanned below belongs to this block and either
			// outcome gives the same prediction size; only sub-8x8 chroma
			// (which covers earlier blocks) needs the scan.
			ownBlock := candRow == b.miRow && candCol == b.miCol
			for rr := 0; !ownBlock && rr < num4x4H<<uint(subY); rr++ {
				for cc := 0; cc < num4x4W<<uint(subX); cc++ {
					if candRow+rr >= t.fh.MiRows || candCol+cc >= t.fh.MiCols {
						continue
					}
					if t.fmi.At(candRow+rr, candCol+cc).RefFrame[0] == spec.INTRA_FRAME {
						someUseIntra = true
					}
				}
			}
			if someUseIntra {
				predW = num4x4W * 4
				predH = num4x4H * 4
				candRow = b.miRow
				candCol = b.miCol
			}
			rr := 0
			for y := 0; y < num4x4H*4; y += predH {
				cc := 0
				for x := 0; x < num4x4W*4; x += predW {
					r.predictInter(t, plane, baseX+x, baseY+y, predW, predH, candRow+rr, candCol+cc)
					cc++
				}
				rr++
			}
		}
	}
}

func (r *reconImpl[P]) refPlane(t *tileState, refFrame, plane int) (ref []P, refStride, lastX, lastY, refUpW, refH int) {
	fh := t.fh
	subX, subY := 0, 0
	if plane > 0 {
		subX, subY = t.seq.SubsamplingX, t.seq.SubsamplingY
	}
	if t.b.useIntrabc {
		w := fh.MiCols * spec.MI_SIZE
		h := fh.MiRows * spec.MI_SIZE
		return r.planes[plane], r.stride[plane], ((w + subX) >> uint(subX)) - 1, ((h + subY) >> uint(subY)) - 1, fh.UpscaledWidth, fh.FrameHeight
	}
	slot := &t.d.refs[fh.RefFrameIdx[refFrame-spec.LAST_FRAME]]
	f := slot.frame
	return planeData[P](f, plane), f.Stride[plane],
		((slot.upscaledWidth + subX) >> uint(subX)) - 1,
		((slot.frameHeight + subY) >> uint(subY)) - 1,
		slot.upscaledWidth, slot.frameHeight
}

func (r *reconImpl[P]) predictInter(t *tileState, plane, x, y, w, h, candRow, candCol int) {
	b := &t.b
	fh := t.fh
	bitDepth := t.seq.BitDepth
	cand := t.fmi.At(candRow, candCol)
	isCompound := cand.RefFrame[1] > spec.INTRA_FRAME
	rnd := mc.RoundingVars(bitDepth, isCompound)
	subX, subY := 0, 0
	if plane > 0 {
		subX, subY = t.seq.SubsamplingX, t.seq.SubsamplingY
	}
	if plane == 0 && b.motionMode == spec.LOCALWARP && !b.warpPrecomputed {
		b.localWarpParams, b.localValid = mc.WarpEstimation(b.candList[:b.numSamples], int(b.mv[0][0]), int(b.mv[0][1]),
			b.miRow, b.miCol, b.bw4, b.bh4)
		if b.localValid {
			_, b.localValid = mc.SetupShear(&b.localWarpParams)
		}
	}
	nref := 1
	if isCompound {
		nref = 2
	}
	const ps = mc.MaxBlock
	singleDirect := !isCompound && !(b.isInter && b.refFrame[1] == spec.INTRA_FRAME)
	usedDirect := false
	// compound average of two whole-pixel predictions is (a+b+1)>>1 of the
	// reference pixels (Round2(a<<s + b<<s, s+1) with s = InterPostRound):
	// defer them and average directly, skipping the int32 intermediates
	avgDirect := isCompound && b.compoundType == spec.COMPOUND_AVERAGE
	type fullpel struct {
		ok                   bool
		src, ref             []P
		stride               int
		sx, sy, stepX, stepY int
		lastX, lastY, fx, fy int
	}
	var fp [2]fullpel
	for refList := 0; refList < nref; refList++ {
		refFrame := int(cand.RefFrame[refList])
		globalValid := false
		isGlobal := b.yMode == spec.GLOBALMV || b.yMode == spec.GLOBAL_GLOBALMV
		if isGlobal && fh.GmType[refFrame] > spec.TRANSLATION {
			gm := fh.GmParams[refFrame]
			_, globalValid = mc.SetupShear(&gm)
		}
		useWarp := 0
		switch {
		case w < 8 || h < 8:
		case fh.ForceIntegerMv != 0:
		case b.motionMode == spec.LOCALWARP && b.localValid:
			useWarp = 1
		case isGlobal && fh.GmType[refFrame] > spec.TRANSLATION && !t.isScaled(refFrame) && globalValid:
			useWarp = 2
		}
		mv := cand.Mv[refList]
		ref, refStride, lastX, lastY, refUpW, refH := r.refPlane(t, refFrame, plane)
		pred := r.preds[refList][:]
		if useWarp != 0 {
			var params *[6]int
			if useWarp == 1 {
				params = &b.localWarpParams
			} else {
				gm := fh.GmParams[refFrame]
				params = &gm
			}
			r.waitRef(t, refFrame, 1<<30)
			mc.BlockWarp(pred, ps, ref, refStride, lastX, lastY, params, x, y, w, h, subX, subY, rnd)
		} else {
			frameW, frameH := fh.FrameWidth, fh.FrameHeight
			if b.useIntrabc {
				refUpW, refH = fh.UpscaledWidth, fh.FrameHeight
			}
			sx, sy, stepX, stepY := mc.ScaleMV(x, y, int(mv[0]), int(mv[1]), subX, subY, frameW, frameH, refUpW, refH)
			if !b.useIntrabc {
				r.waitRef(t, refFrame, (((sy+(h-1)*stepY)>>10)+6)<<uint(subY))
			}
			if avgDirect && stepX == 1<<10 && stepY == 1<<10 && sx&(1<<10-1) < 64 && sy&(1<<10-1) < 64 {
				x0, y0 := sx>>10, sy>>10
				if x0 >= 0 && x0+w-1 <= lastX && y0 >= 0 && y0+h-1 <= lastY {
					fp[refList] = fullpel{ok: true, src: ref[y0*refStride+x0:], ref: ref, stride: refStride, sx: sx, sy: sy, stepX: stepX, stepY: stepY,
						lastX: lastX, lastY: lastY, fx: int(cand.InterpFilter[1]), fy: int(cand.InterpFilter[0])}
					continue
				}
			}
			if singleDirect {
				mc.PredictSingle(r.planes[plane][y*r.stride[plane]+x:], r.stride[plane], ref, refStride, lastX, lastY, sx, sy, stepX, stepY, w, h,
					int(cand.InterpFilter[1]), int(cand.InterpFilter[0]), bitDepth, rnd)
				usedDirect = true
				continue
			}
			mc.BlockInterPred(pred, ps, ref, refStride, lastX, lastY, sx, sy, stepX, stepY, w, h,
				int(cand.InterpFilter[1]), int(cand.InterpFilter[0]), rnd)
		}
	}
	pix := r.planes[plane]
	st := r.stride[plane]
	dst := pix[y*st+x:]
	if fp[0].ok && fp[1].ok {
		mc.AvgPixels(dst, st, fp[0].src, fp[0].stride, fp[1].src, fp[1].stride, w, h)
		return
	}
	for i := range fp {
		if f := &fp[i]; f.ok {
			mc.BlockInterPred(r.preds[i][:], ps, f.ref, f.stride, f.lastX, f.lastY, f.sx, f.sy, f.stepX, f.stepY, w, h, f.fx, f.fy, rnd)
		}
	}
	isII := b.isInter && b.refFrame[1] == spec.INTRA_FRAME
	switch {
	case b.compoundType == spec.COMPOUND_WEDGE && plane == 0:
		m := mc.WedgeMask(b.miSize, b.wedgeSign, b.wedgeIndex)
		bw := blockWidth(b.miSize)
		for i := 0; i < blockHeight(b.miSize); i++ {
			copy(r.mask[i*ps:i*ps+bw], m[i*bw:(i+1)*bw])
		}
	case b.compoundType == spec.COMPOUND_INTRA:
		mc.InterIntraMask(r.mask[:], ps, w, h, b.interintraMode)
	case b.compoundType == spec.COMPOUND_DIFFWTD && plane == 0:
		mc.DiffWeightMask(r.mask[:], ps, r.preds[0][:], r.preds[1][:], ps, w, h, b.maskType != 0, bitDepth, rnd)
	}
	switch {
	case !isCompound && !isII:
		if !usedDirect {
			mc.Put(dst, st, r.preds[0][:], ps, w, h, bitDepth)
		}
	case b.compoundType == spec.COMPOUND_AVERAGE:
		mc.Avg(dst, st, r.preds[0][:], r.preds[1][:], ps, w, h, bitDepth, rnd)
	case b.compoundType == spec.COMPOUND_DISTANCE:
		d0 := abs(t.d.getRelativeDist(fh.OrderHints[cand.RefFrame[0]], fh.OrderHint))
		d1 := abs(t.d.getRelativeDist(fh.OrderHints[cand.RefFrame[1]], fh.OrderHint))
		fwd, bck := mc.DistanceWeights(d0, d1)
		mc.DistAvg(dst, st, r.preds[0][:], r.preds[1][:], ps, w, h, fwd, bck, bitDepth, rnd)
	case isII:
		sx, sy := 0, 0
		if b.wedgeInterintra {
			sx, sy = subX, subY
		}
		mc.InterIntraBlend(dst, st, r.preds[0][:], ps, r.mask[:], ps, w, h, sx, sy, bitDepth, rnd)
	default:
		mc.MaskBlend(dst, st, r.preds[0][:], r.preds[1][:], ps, r.mask[:], ps, w, h, subX, subY, bitDepth, rnd)
	}
	if b.motionMode == spec.OBMC {
		r.overlappedMC(t, plane, w, h)
	}
}

func (r *reconImpl[P]) overlappedMC(t *tileState, plane, w, h int) {
	b := &t.b
	fh := t.fh
	bitDepth := t.seq.BitDepth
	subX, subY := 0, 0
	if plane > 0 {
		subX, subY = t.seq.SubsamplingX, t.seq.SubsamplingY
	}
	rnd := mc.RoundingVars(bitDepth, false)
	pix := r.planes[plane]
	st := r.stride[plane]
	predictOverlap := func(candRow, candCol, x4, y4, predW, predH, pass int, mask []uint8) {
		cand := t.fmi.At(candRow, candCol)
		mv := cand.Mv[0]
		ref, refStride, lastX, lastY, refUpW, refH := r.refPlaneFor(t, int(cand.RefFrame[0]), plane)
		predX := (x4 * 4) >> uint(subX)
		predY := (y4 * 4) >> uint(subY)
		sx, sy, stepX, stepY := mc.ScaleMV(predX, predY, int(mv[0]), int(mv[1]), subX, subY, fh.FrameWidth, fh.FrameHeight, refUpW, refH)
		r.waitRef(t, int(cand.RefFrame[0]), (((sy+(predH-1)*stepY)>>10)+6)<<uint(subY))
		const os = 128
		mc.BlockInterPred(r.obmcP[:], os, ref, refStride, lastX, lastY, sx, sy, stepX, stepY, predW, predH,
			int(cand.InterpFilter[1]), int(cand.InterpFilter[0]), rnd)
		mc.Put(r.obmc[:], os, r.obmcP[:], os, predW, predH, bitDepth)
		mc.OverlapBlend(pix[predY*st+predX:], st, r.obmc[:], os, predW, predH, mask, pass)
	}
	if b.availU && t.planeResidualSize(b.miSize, plane) >= spec.BLOCK_8X8 {
		w4 := b.bw4
		x4, y4 := b.miCol, b.miRow
		nCount := 0
		nLimit := min(4, int(spec.Mi_Width_Log2[b.miSize]))
		for nCount < nLimit && x4 < min(fh.MiCols, b.miCol+w4) {
			candRow := b.miRow - 1
			candCol := x4 | 1
			candSz := int(t.fmi.At(candRow, candCol).MiSize)
			step4 := clip3(2, 16, int(spec.Num_4x4_Blocks_Wide[candSz]))
			if t.fmi.At(candRow, candCol).RefFrame[0] > spec.INTRA_FRAME {
				nCount++
				predW := min(w, (step4*spec.MI_SIZE)>>uint(subX))
				predH := min(h>>1, 32>>uint(subY))
				predictOverlap(candRow, candCol, x4, y4, predW, predH, 0, mc.ObmcMask(predH))
			}
			x4 += step4
		}
	}
	if b.availL {
		h4 := b.bh4
		x4, y4 := b.miCol, b.miRow
		nCount := 0
		nLimit := min(4, int(spec.Mi_Height_Log2[b.miSize]))
		for nCount < nLimit && y4 < min(fh.MiRows, b.miRow+h4) {
			candCol := b.miCol - 1
			candRow := y4 | 1
			candSz := int(t.fmi.At(candRow, candCol).MiSize)
			step4 := clip3(2, 16, int(spec.Num_4x4_Blocks_High[candSz]))
			if t.fmi.At(candRow, candCol).RefFrame[0] > spec.INTRA_FRAME {
				nCount++
				predW := min(w>>1, 32>>uint(subX))
				predH := min(h, (step4*spec.MI_SIZE)>>uint(subY))
				predictOverlap(candRow, candCol, x4, y4, predW, predH, 1, mc.ObmcMask(predW))
			}
			y4 += step4
		}
	}
}

// refPlaneFor is refPlane for a neighbour (never intrabc).
func (r *reconImpl[P]) refPlaneFor(t *tileState, refFrame, plane int) (ref []P, refStride, lastX, lastY, refUpW, refH int) {
	save := t.b.useIntrabc
	t.b.useIntrabc = false
	ref, refStride, lastX, lastY, refUpW, refH = r.refPlane(t, refFrame, plane)
	t.b.useIntrabc = save
	return
}

// waitRef blocks until luma rows [0, lumaRows) of reference refFrame are
// final (frame threading).
func (r *reconImpl[P]) waitRef(t *tileState, refFrame, lumaRows int) {
	slot := &t.d.refs[t.fh.RefFrameIdx[refFrame-spec.LAST_FRAME]]
	if slot.task == nil {
		return
	}
	n := min(max(lumaRows, 1), slot.frameHeight)
	if tl != nil && int32(n) > slot.task.rows.Load() {
		t0 := time.Now()
		slot.task.waitRows(n)
		tlEvent(t.d.task.num, "waitref", int(time.Since(t0).Microseconds()))
		return
	}
	slot.task.waitRows(n)
}
