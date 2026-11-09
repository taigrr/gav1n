package encoder

import (
	"github.com/taigrr/gav1n/internal/dsp/encdsp"
	"math"
	"sync"

	"github.com/taigrr/gav1n/internal/dsp/mc"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

const meBorder = 192

// refPic is a reconstructed reference frame.
type refPic[P pixel.Pixel] struct {
	done       chan struct{} // closed once the frame is reconstructed
	planes     [3]planeBuf[P]
	padY       planeBuf[P] // luma padded by meBorder for motion search
	orderHint  int
	frameType  int
	cdf        CDFContext
	motion     *savedMotion
	savedOrder [spec.TOTAL_REFS_PER_FRAME]int
	lfRef      [spec.TOTAL_REFS_PER_FRAME]int
	lfMode     [2]int
	aq         *aqRef
	gm         [spec.TOTAL_REFS_PER_FRAME][6]int // SavedGmParams
	upW, h     int                               // RefUpscaledWidth, RefFrameHeight
	spMu       sync.Mutex
	scaled     []*scaledRefPad[P] // motion search planes resampled to other frame sizes
}

// makeRef snapshots the current reconstruction as a reference.
func (fe *frameEnc[P]) makeRef(dst *refPic[P]) {
	for p := 0; p < fe.numPlanes; p++ {
		src := &fe.rec[p]
		if len(dst.planes[p].pix) != len(src.pix) {
			dst.planes[p] = newPlane[P](src.w, src.h)
		}
		copy(dst.planes[p].pix, src.pix)
	}
	w, h := fe.visW[0], fe.visH[0]
	pw, ph := w+2*meBorder, h+2*meBorder
	if dst.padY.w != pw || dst.padY.h != ph {
		dst.padY = newPlane[P](pw, ph)
	}
	s := &fe.rec[0]
	for y := 0; y < ph; y++ {
		sy := min(max(y-meBorder, 0), h-1)
		row := dst.padY.pix[y*pw : (y+1)*pw]
		srow := s.pix[sy*s.stride : sy*s.stride+w]
		left := srow[0]
		right := srow[w-1]
		for x := 0; x < meBorder; x++ {
			row[x] = left
			row[meBorder+w+x] = right
		}
		copy(row[meBorder:meBorder+w], srow)
	}
}

// interPredictPlane builds the inter prediction of one plane of the block
// into the reconstruction (mirrors the decoder's predict_inter driver for
// single and compound-average prediction).
func (fe *frameEnc[P]) interPredictPlane(g *blockGeom, plane int) {
	subX, subY := fe.planeSub(plane)
	planeSz := int(spec.Subsampled_Size[g.miSize][subX][subY])
	num4x4W := int(spec.Num_4x4_Blocks_Wide[planeSz])
	num4x4H := int(spec.Num_4x4_Blocks_High[planeSz])
	baseX := (g.miCol >> uint(subX)) * spec.MI_SIZE
	baseY := (g.miRow >> uint(subY)) * spec.MI_SIZE
	candRow := (g.miRow >> uint(subY)) << uint(subY)
	candCol := (g.miCol >> uint(subX)) << uint(subX)
	fe.cs.cur, fe.cs.g = fe.grid.at(g.miRow, g.miCol), g
	predW := blockWidth(g.miSize) >> uint(subX)
	predH := blockHeight(g.miSize) >> uint(subY)
	someUseIntra := false
	for rr := 0; rr < num4x4H<<uint(subY); rr++ {
		for cc := 0; cc < num4x4W<<uint(subX); cc++ {
			if candRow+rr >= fe.miRows || candCol+cc >= fe.miCols {
				continue
			}
			if fe.grid.at(candRow+rr, candCol+cc).refFrame[0] == spec.INTRA_FRAME {
				someUseIntra = true
			}
		}
	}
	if someUseIntra {
		predW = num4x4W * 4
		predH = num4x4H * 4
		candRow = g.miRow
		candCol = g.miCol
	}
	rr := 0
	for y := 0; y < num4x4H*4; y += predH {
		cc := 0
		for x := 0; x < num4x4W*4; x += predW {
			fe.predictInter(plane, baseX+x, baseY+y, predW, predH, candRow+rr, candCol+cc)
			cc++
		}
		rr++
	}
}

func (fe *frameEnc[P]) refPlane(refFrame, plane int) (*refPic[P], []P, int, int, int) {
	rp := fe.refs[fe.fp.refFrameIdx[refFrame-spec.LAST_FRAME]]
	subX, subY := fe.planeSub(plane)
	pb := &rp.planes[plane]
	return rp, pb.pix, pb.stride, ((rp.upW + subX) >> uint(subX)) - 1, ((rp.h + subY) >> uint(subY)) - 1
}

// scaleMV is the spec motion vector scaling process (7.11.3.3) for a
// prediction from refFrame into the current frame.
func (fe *frameEnc[P]) scaleMV(x, y, mvRow, mvCol, subX, subY, refFrame int) (int, int, int, int) {
	rp := fe.refs[fe.fp.refFrameIdx[refFrame-spec.LAST_FRAME]]
	return mc.ScaleMV(x, y, mvRow, mvCol, subX, subY, fe.visW[0], fe.visH[0], rp.upW, rp.h)
}

// refScaled reports whether refFrame has a different size than the
// current frame (is_scaled in the spec).
func (fe *frameEnc[P]) refScaled(refFrame int) bool {
	rp := fe.refs[fe.fp.refFrameIdx[refFrame-spec.LAST_FRAME]]
	fw, fh := fe.visW[0], fe.visH[0]
	xs := ((rp.upW << spec.REF_SCALE_SHIFT) + fw/2) / fw
	ys := ((rp.h << spec.REF_SCALE_SHIFT) + fh/2) / fh
	return xs != 1<<spec.REF_SCALE_SHIFT || ys != 1<<spec.REF_SCALE_SHIFT
}

func (fe *frameEnc[P]) predictInter(plane, x, y, w, h, candRow, candCol int) {
	cand := fe.grid.at(candRow, candCol)
	isCompound := cand.refFrame[1] > spec.INTRA_FRAME
	rnd := mc.RoundingVars(fe.bitDepth, isCompound)
	subX, subY := fe.planeSub(plane)
	dstp := &fe.rec[plane]
	dst := dstp.pix[y*dstp.stride+x:]
	nref := 1 + b2i(isCompound)
	const ps = mc.MaxBlock
	ii := !isCompound && fe.interIntraPredict(plane, x, y, dst, dstp.stride)
	for refList := 0; refList < nref; refList++ {
		refFrame := int(cand.refFrame[refList])
		m := cand.mv[refList]
		_, ref, refStride, lastX, lastY := fe.refPlane(refFrame, plane)
		if wp := fe.warpFor(cand, refFrame, w, h); wp != nil {
			mc.BlockWarp(fe.interPreds[refList][:], ps, ref, refStride, lastX, lastY, wp, x, y, w, h, subX, subY, rnd)
			if !isCompound && !ii {
				mc.Put(dst, dstp.stride, fe.interPreds[0][:], ps, w, h, fe.bitDepth)
				return
			}
			continue
		}
		sx, sy, stepX, stepY := fe.scaleMV(x, y, int(m[0]), int(m[1]), subX, subY, refFrame)
		if !isCompound && !ii {
			mc.PredictSingle(dst, dstp.stride, ref, refStride, lastX, lastY, sx, sy, stepX, stepY, w, h,
				int(cand.interp[1]), int(cand.interp[0]), fe.bitDepth, rnd)
			if cand.motionMode == spec.OBMC {
				fe.overlappedMC(plane, candRow, candCol, int(cand.miSize), w, h)
			}
			return
		}
		mc.BlockInterPred(fe.interPreds[refList][:], ps, ref, refStride, lastX, lastY, sx, sy, stepX, stepY, w, h,
			int(cand.interp[1]), int(cand.interp[0]), rnd)
	}
	if ii {
		fe.interIntraBlend(dst, dstp.stride, plane, w, h, rnd)
		return
	}
	fe.compoundBlend(dst, dstp.stride, plane, w, h, cand, rnd)
}

// sadPadded computes the luma SAD of the block at (x, y) against the padded
// reference at full-pel offset (dx, dy).
func (fe *frameEnc[P]) sadPadded(rp *refPic[P], x, y, w, h, dx, dy int) int64 {
	s := &fe.src[0]
	pr := fe.mePad(rp)
	ox := x + dx + meBorder
	oy := y + dy + meBorder
	return encdsp.SAD(s.pix[y*s.stride+x:], s.stride, pr.pix[oy*pr.stride+ox:], pr.stride, w, h)
}

const mvCostMax = 1 << 14

// buildMvCosts tabulates the rate of every mv component value from the
// current CDFs (approximation used during the search).
func (fe *frameEnc[P]) buildMvCosts() {
	for comp := 0; comp < 2; comp++ {
		if len(fe.mvCost[comp]) != 2*mvCostMax+1 {
			fe.mvCost[comp] = make([]int32, 2*mvCostMax+1)
		}
		t := fe.mvCost[comp]
		c := &fe.cdf
		hp, forceInt := fe.fp.highPrecMv, fe.fp.forceIntMv
		var signC [2]int32
		var classC [spec.MV_CLASSES]int32
		var c0C, c0HpC, hpC [2]int32
		var c0FrC [2][4]int32
		var frC [4]int32
		var bitC [spec.MV_CLASSES][2]int32
		for i := range 2 {
			signC[i] = int32(symCost(c.MvSign[0][comp][:], i, 2))
			c0C[i] = int32(symCost(c.MvClass0Bit[0][comp][:], i, 2))
			c0HpC[i] = int32(symCost(c.MvClass0Hp[0][comp][:], i, 2))
			hpC[i] = int32(symCost(c.MvHp[0][comp][:], i, 2))
			for f := range 4 {
				c0FrC[i][f] = int32(symCost(c.MvClass0Fr[0][comp][i][:], f, 4))
			}
			for b := range len(c.MvBit[0][comp]) {
				bitC[b][i] = int32(symCost(c.MvBit[0][comp][b][:], i, 2))
			}
		}
		for f := range 4 {
			frC[f] = int32(symCost(c.MvFr[0][comp][:], f, 4))
		}
		for k := range spec.MV_CLASSES {
			classC[k] = int32(symCost(c.MvClass[0][comp][:], k, spec.MV_CLASSES))
		}
		for v := -mvCostMax; v <= mvCostMax; v++ {
			if v == 0 {
				t[mvCostMax] = 0
				continue
			}
			sign, class, c0, d, fr, h := mvComponentParts(v)
			cost := signC[sign] + classC[class]
			if class == spec.MV_CLASS_0 {
				cost += c0C[c0]
				if !forceInt {
					cost += c0FrC[c0][fr]
				}
				if hp {
					cost += c0HpC[h]
				}
			} else {
				for i := 0; i < class; i++ {
					cost += bitC[i][(d>>uint(i))&1]
				}
				if !forceInt {
					cost += frC[fr]
				}
				if hp {
					cost += hpC[h]
				}
			}
			t[v+mvCostMax] = cost
		}
	}
	for j := 0; j < 4; j++ {
		fe.mvJointCost[j] = int32(symCost(fe.cdf.MvJoint[0][:], j, 4))
	}
}

// mvRate estimates the rate of coding mv against pred (1/512 bit units).
func (fe *frameEnc[P]) mvRate(m, pred mv) int {
	d := mv{m[0] - pred[0], m[1] - pred[1]}
	if fe.mvCost[0] == nil || d[0] <= -mvCostMax || d[0] >= mvCostMax || d[1] <= -mvCostMax || d[1] >= mvCostMax {
		s := fe.countSink()
		writeMv(&s, &fe.cdf, d, fe.fp.highPrecMv, fe.fp.forceIntMv, 0)
		return s.cost
	}
	return int(fe.mvJointCost[mvJoint(d)] + fe.mvCost[0][int(d[0])+mvCostMax] + fe.mvCost[1][int(d[1])+mvCostMax])
}

func mvValid(m mv) bool {
	const lim = (1 << 14) - 1
	return m[0] > -lim && m[0] < lim && m[1] > -lim && m[1] < lim
}

// motionSearch finds a motion vector for the block against refFrame.
func (fe *frameEnc[P]) motionSearch(g *blockGeom, refFrame int, st *mvStack) mv {
	rp := fe.refs[fe.fp.refFrameIdx[refFrame-spec.LAST_FRAME]]
	bw := blockWidth(g.miSize)
	bh := blockHeight(g.miSize)
	x, y := g.miCol*4, g.miRow*4
	w := min(bw, fe.visW[0]-x)
	h := min(bh, fe.visH[0]-y)
	if w <= 0 || h <= 0 {
		return mv{}
	}
	pred := st.refStackMv[0][0]
	if st.numMvFound == 0 {
		pred = st.globalMvs[0]
	}
	lamSad := math.Sqrt(float64(fe.frameLambda) / 16)
	rateCost := func(m mv) int64 {
		return int64(lamSad * float64(fe.mvRate(m, pred)) / costOne)
	}
	minX := -x - meBorder + 8
	maxX := fe.visW[0] - x + meBorder - w - 8
	minY := -y - meBorder + 8
	maxY := fe.visH[0] - y + meBorder - h - 8
	inRange := func(dx, dy int) bool { return dx >= minX && dx <= maxX && dy >= minY && dy <= maxY }
	cost := func(dx, dy int) int64 {
		return fe.sadPadded(rp, x, y, w, h, dx, dy) + rateCost(mv{int32(dy * 8), int32(dx * 8)})
	}
	// starting points
	bestDx, bestDy := 0, 0
	best := int64(math.MaxInt64)
	tryStart := func(m mv) {
		dx := int((m[1] + 4) >> 3)
		dy := int((m[0] + 4) >> 3)
		if !inRange(dx, dy) {
			return
		}
		if c := cost(dx, dy); c < best {
			best, bestDx, bestDy = c, dx, dy
		}
	}
	tryStart(mv{})
	for i := 0; i < min(st.numMvFound, 4); i++ {
		tryStart(st.refStackMv[i][0])
	}
	rng := fe.sp.meRange
	dist := abs(fe.relDist(fe.mvp.refOrderHint[refFrame], fe.fp.orderHint))
	for k := 1; k < dist && rng < 128; k <<= 1 {
		rng <<= 1
	}
	cx, cy := bestDx, bestDy
	for step := rng; step >= 1; step >>= 1 {
		for {
			moved := false
			for _, d := range [8][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}, {-1, -1}, {1, 1}, {-1, 1}, {1, -1}} {
				dx, dy := cx+d[0]*step, cy+d[1]*step
				if !inRange(dx, dy) || abs(dx-bestDx) > 4*rng || abs(dy-bestDy) > 4*rng {
					continue
				}
				if c := cost(dx, dy); c < best {
					best, cx, cy, moved = c, dx, dy, true
				}
			}
			if !moved {
				break
			}
		}
	}
	bestMv := mv{int32(cy * 8), int32(cx * 8)}
	if fe.sp.lateSubpel {
		return bestMv
	}
	return fe.subpelRefine(g, refFrame, st, bestMv)
}

// subpelRefine refines a full-pel motion vector to sub-pel precision.
func (fe *frameEnc[P]) subpelRefine(g *blockGeom, refFrame int, st *mvStack, bestMv mv) mv {
	if fe.fp.forceIntMv {
		return bestMv
	}
	bw := blockWidth(g.miSize)
	bh := blockHeight(g.miSize)
	x, y := g.miCol*4, g.miRow*4
	w := min(bw, fe.visW[0]-x)
	h := min(bh, fe.visH[0]-y)
	if w <= 0 || h <= 0 {
		return bestMv
	}
	pred := st.refStackMv[0][0]
	if st.numMvFound == 0 {
		pred = st.globalMvs[0]
	}
	lamSad := math.Sqrt(float64(fe.frameLambda) / 16)
	rateCost := func(m mv) int64 {
		return int64(lamSad * float64(fe.mvRate(m, pred)) / costOne)
	}
	// sub-pel refinement with the actual interpolation filter
	tmp := fe.tmpBuf[:bw*bh]
	_, ref, refStride, lastX, lastY := fe.refPlane(refFrame, 0)
	rnd := mc.RoundingVars(fe.bitDepth, false)
	subCost := func(m mv) int64 {
		sx, sy, stepX, stepY := fe.scaleMV(x, y, int(m[0]), int(m[1]), 0, 0, refFrame)
		mc.PredictSingle(tmp, bw, ref, refStride, lastX, lastY, sx, sy, stepX, stepY, bw, bh, fe.fp.interpFilterOr(), fe.fp.interpFilterOr(), fe.bitDepth, rnd)
		if fe.sp.nonrd {
			s := &fe.src[0]
			return encdsp.SAD(s.pix[y*s.stride+x:], s.stride, tmp, bw, w, h) + rateCost(m)
		}
		return fe.satd(0, x, y, (w+3)&^3, (h+3)&^3, tmp, bw) + rateCost(m)
	}
	bestSub := subCost(bestMv)
	steps := []int32{4, 2}
	if fe.fp.highPrecMv {
		steps = append(steps, 1)
	}
	if fe.sp.subpelSteps < len(steps) {
		steps = steps[:fe.sp.subpelSteps]
	}
	for _, s := range steps {
		c := bestMv
		var cost4 [4]int64
		for i, d := range [4][2]int32{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
			m := mv{c[0] + d[0]*s, c[1] + d[1]*s}
			cost4[i] = math.MaxInt64
			if !mvValid(m) {
				continue
			}
			cost4[i] = subCost(m)
			if cost4[i] < bestSub {
				bestSub, bestMv = cost4[i], m
			}
		}
		// diagonal towards the better vertical and horizontal neighbours
		dy, dx := int32(-1), int32(-1)
		if cost4[1] < cost4[0] {
			dy = 1
		}
		if cost4[3] < cost4[2] {
			dx = 1
		}
		m := mv{c[0] + dy*s, c[1] + dx*s}
		if mvValid(m) {
			if v := subCost(m); v < bestSub {
				bestSub, bestMv = v, m
			}
		}
	}
	return bestMv
}

func (f *frameParams) interpFilterOr() int {
	if f.interpFilter == spec.SWITCHABLE {
		return spec.EIGHTTAP
	}
	return f.interpFilter
}

func (fe *frameEnc[P]) relDist(a, b int) int {
	if !fe.seq.orderHint {
		return 0
	}
	bitsN := fe.seq.orderHintBits
	diff := a - b
	m := 1 << uint(bitsN-1)
	return (diff & (m - 1)) - (diff & m)
}

// setupRefs prepares per-frame reference state: grid reset, CDF loading
// from the primary reference and MV prediction inputs.
func (fe *frameEnc[P]) setupRefs(fp *frameParams, frameCDF *CDFContext) {
	for i := range fe.grid.mi {
		fe.grid.mi[i] = miInfo{refFrame: [2]int8{refNone, refNone}}
	}
	if len(fe.txTypes) != fe.miRows*fe.miCols {
		fe.txTypes = make([]uint8, fe.miRows*fe.miCols)
	}
	clear(fe.txTypes)
	for i := range fe.part {
		clear(fe.part[i])
	}
	fe.activeRefs = fe.activeRefs[:0]
	if fp.frameIsIntra {
		fe.mvp = mvPredFrame{grid: &fe.grid, miRows: fe.miRows, miCols: fe.miCols, forceIntegerMv: true,
			orderHint: fp.orderHint, orderHintBits: fe.seq.orderHintBits, enableOrderHint: fe.seq.orderHint}
		return
	}
	if fp.primaryRef != spec.PRIMARY_REF_NONE {
		*frameCDF = fe.refs[fp.refFrameIdx[fp.primaryRef]].cdf
		frameCDF.ResetCounts()
	}
	m := &fe.mvp
	*m = mvPredFrame{grid: &fe.grid, miRows: fe.miRows, miCols: fe.miCols, allowHP: fp.highPrecMv, forceIntegerMv: fp.forceIntMv,
		orderHint: fp.orderHint, orderHintBits: fe.seq.orderHintBits, enableOrderHint: fe.seq.orderHint}
	for i := 0; i < spec.REFS_PER_FRAME; i++ {
		ref := spec.LAST_FRAME + i
		h := fe.refs[fp.refFrameIdx[i]].orderHint
		m.refOrderHint[ref] = h
		if fe.relDist(h, fp.orderHint) > 0 {
			m.refFrameSignBias[ref] = 1
		}
	}
	fe.activeRefs = append(fe.activeRefs, fp.activeRefs...)
	if fp.useRefMvs {
		m.useRefFrameMvs = true
		var sm [spec.REFS_PER_FRAME]*savedMotion
		for i := 0; i < spec.REFS_PER_FRAME; i++ {
			sm[i] = fe.refs[fp.refFrameIdx[i]].motion
		}
		m.motionFieldEstimation(sm)
	}
}

// updateRefs stores the reconstructed frame into the refreshed slots.
func (fe *frameEnc[P]) updateRefs(fp *frameParams, frameCDF *CDFContext) {
	if fp.outRef == nil {
		return
	}
	shared := fp.outRef.(*refPic[P])
	if fp.superresDenom != 0 {
		fe.makeRefUpscaled(shared)
	} else {
		fe.makeRef(shared)
	}
	shared.upW, shared.h = fe.upW, fe.visH[0]
	shared.orderHint = fp.orderHint
	shared.frameType = fp.frameType
	shared.gm = fp.gm.params
	if fp.frameIsIntra {
		fe.mvp = mvPredFrame{grid: &fe.grid, miRows: fe.miRows, miCols: fe.miCols,
			orderHint: fp.orderHint, orderHintBits: fe.seq.orderHintBits, enableOrderHint: fe.seq.orderHint}
	}
	shared.motion = fe.mvp.storeMotion(fp.frameType)
	fe.saveAQRef(shared)
	if fp.disableEndUpd || fp.disableCDFUpd {
		shared.cdf = *frameCDF
	} else {
		shared.cdf = fe.endCDF
	}
	close(shared.done)
}

func (fe *frameEnc[P]) newRef() any { return &refPic[P]{done: make(chan struct{})} }

func (fe *frameEnc[P]) refReconPlane(ref any, p int) []uint16 {
	r := ref.(*refPic[P])
	<-r.done
	pb := &r.planes[p]
	sx, sy := fe.planeSub(p)
	w, h := (r.upW+sx)>>uint(sx), (r.h+sy)>>uint(sy)
	out := make([]uint16, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			out[y*w+x] = uint16(pb.pix[y*pb.stride+x])
		}
	}
	return out
}
