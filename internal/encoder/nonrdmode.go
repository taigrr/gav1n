package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/spec"
)

// nonrdInterBlock is the real-time inter mode decision (libaom
// nonrd_pickmode.c): single reference NEAREST/NEAR/GLOBAL/NEW candidates are
// ranked by a model RD on the luma prediction, and only the winner is
// predicted and transform coded, once, without snapshots. The block is coded
// as skip when the model predicts no residual or coding yields none.
func (fe *frameEnc[P]) nonrdInterBlock(r, c, bsize, depth int) int64 {
	if fe.lossless || (fe.fp.aq != nil && fe.fp.aq.segEnabled) || fe.fp.referenceSel || fe.skipModeOK(bsize) {
		return fe.searchInterBlock(r, c, bsize, depth)
	}
	fe.tmpStackN = 0
	var g blockGeom
	fe.setupGeom(&g, r, c, bsize)
	n := fe.grid.interNbr(r, c)
	planes := 1
	if g.hasChroma {
		planes = 3
	}
	fe.mvp.scanNeighbours(r, c, bsize, &fe.nbScratch)
	x, y, w, h := fe.planeRegion(0, r, c, bsize)
	npix := min(w, fe.visW[0]-x) * min(h, fe.visH[0]-y)
	filter := fe.fp.interpFilterOr()

	bestJ := int64(math.MaxInt64)
	var best blockInfo
	var bestSSE int64
	eval := func(mode, idx, ref int, m mv, st *mvStack) {
		if !mvValid(m) {
			return
		}
		blk := blockInfo{miRow: r, miCol: c, miSize: bsize, isInter: true,
			refFrame: [2]int{ref, spec.NONE}, yMode: mode, refMvIdx: idx,
			interp: [2]int{filter, filter}, mv: [2]mv{m}, stack: st}
		blk.txSize = int(spec.Max_Tx_Size_Rect[bsize])
		if !fe.needsInterpFilter(&blk) {
			blk.interp = [2]int{spec.EIGHTTAP, spec.EIGHTTAP}
		}
		var sse int64
		if m[0]&7 == 0 && m[1]&7 == 0 && !(isGlobalMode(mode) && fe.mt.gmWarp[ref]) {
			sse = fe.fullpelSSE(x, y, w, h, ref, m)
		} else {
			fe.storeInterMI(&blk, blk.txSize)
			fe.interPredictPlane(&g, 0)
			rp := &fe.rec[0]
			sse = fe.sseClip(0, x, y, w, h, rp.pix[y*rp.stride+x:], rp.stride)
		}
		j := fe.modelRD(sse, npix, fe.acQ[0]) + fe.lambda*int64(fe.interModeRate(&blk, st, &n))
		if j < bestJ {
			bestJ, best, bestSSE = j, blk, sse
		}
	}
	for _, ref := range fe.activeRefs {
		st := fe.tmpStack()
		fe.mvp.findMvStackFrom(&fe.nbScratch, [2]int{ref, spec.NONE}, st)
		var seen [4]mv
		ns := 0
		try := func(mode, idx int) {
			m := predMvFor(st, mode, idx, 0)
			for i := 0; i < ns; i++ {
				if seen[i] == m {
					return
				}
			}
			seen[ns] = m
			ns++
			eval(mode, idx, ref, m, st)
		}
		try(spec.NEARESTMV, 0)
		try(spec.NEARMV, 1)
		try(spec.GLOBALMV, 0)
		me := fe.motionSearch(&g, ref, st)
		if fe.sp.lateSubpel {
			me = fe.subpelRefine(&g, ref, st, me)
		}
		dup := false
		for i := 0; i < ns; i++ {
			dup = dup || seen[i] == me
		}
		if !dup {
			bestIdx, bestR := 0, math.MaxInt
			for idx := 0; idx < 3 && (idx == 0 || st.numMvFound > idx); idx++ {
				if rr := fe.mvRate(me, predMvFor(st, spec.NEWMV, idx, 0)); rr < bestR {
					bestIdx, bestR = idx, rr
				}
			}
			eval(spec.NEWMV, bestIdx, ref, me, st)
		}
	}
	if bestJ == math.MaxInt64 {
		return fe.searchInterBlock(r, c, bsize, depth)
	}
	fe.interPredSSE = bestSSE
	blk := best
	txbStart, coefStart := len(fe.txbs), len(fe.coefs)
	fe.storeInterMI(&blk, blk.txSize)
	for p := 0; p < planes; p++ {
		fe.interPredictPlane(&g, p)
	}
	skCtx := fe.grid.skipCtx(r, c)
	modeRate := fe.interModeRate(&blk, blk.stack, &n) + fe.skipModeRate(r, c, bsize, false)
	predDist := fe.blockSSE(&g, planes)
	cnt := fe.countSink()
	cnt.symbol(1, fe.cdf.Skip[skCtx][:])
	jSkip := fe.rd(modeRate+cnt.cost, predDist)

	stepSq := float64(fe.lambda) / (16 * lambdaScale)
	area := float64(blockWidth(bsize) * blockHeight(bsize) * (2 + planes) / 3)
	coded := float64(predDist)*float64(fe.nonrdSkipDiv()) >= area*stepSq
	j := jSkip
	if coded {
		bc := fe.blockCtxFor(&g, true, blk.yMode, nil)
		dist, rate := fe.codeInterLuma(&g, &bc, blk.txSize)
		if g.hasChroma {
			d2, r2 := fe.codeInterChroma(&g, &bc)
			dist += d2
			rate += r2
		}
		cnt := fe.countSink()
		cnt.symbol(0, fe.cdf.Skip[skCtx][:])
		if fe.cfg.txModeSelect && bsize > spec.BLOCK_4X4 {
			writeVarTx(&cnt, &fe.cdf, &fe.grid, &blk)
		}
		jc := fe.rd(rate+modeRate+cnt.cost, dist)
		allZero := true
		for i := txbStart; i < len(fe.txbs); i++ {
			if fe.txbs[i].eob != 0 {
				allZero = false
				break
			}
		}
		if !allZero && jc < jSkip {
			j = jc
		} else {
			coded = false
			fe.txbs = fe.txbs[:txbStart]
			fe.coefs = fe.coefs[:coefStart]
			for p := 0; p < planes; p++ {
				fe.interPredictPlane(&g, p)
			}
		}
	}
	if !coded {
		blk.skip = true
		fe.storeInterMI(&blk, blk.txSize)
		fe.appendSkipTxbs(&g)
	}
	blk.txbStart, blk.txbEnd = txbStart, len(fe.txbs)
	p := fe.newStack()
	*p = *blk.stack
	blk.stack = p
	fe.blocks = append(fe.blocks, blk)
	return j
}

// nonrdSkipDiv is the skip-txfm estimate divisor: blocks whose prediction
// SSE is below area*qstep^2/div are coded as skip without a transform pass.
func (fe *frameEnc[P]) nonrdSkipDiv() int {
	if fe.sp.skipResDiv > 0 {
		return fe.sp.skipResDiv
	}
	if fe.sp.rtSpeed >= 9 {
		return 32
	}
	return 64
}
