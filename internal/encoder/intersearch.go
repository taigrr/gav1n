package encoder

import (
	"github.com/taigrr/gav1n/internal/dsp/encdsp"
	"math"

	"github.com/taigrr/gav1n/internal/spec"
)

// searchBlock chooses between inter and intra coding of a block in inter
// frames (intra frames only use intra).
func (fe *frameEnc[P]) searchBlock(r, c, bsize, depth int) int64 {
	fe.setBlockLambda(r, c, bsize)
	if fe.fp.frameIsIntra {
		if fe.fp.allowIntrabc {
			return fe.searchIntraOrIntrabc(r, c, bsize, depth)
		}
		return fe.searchIntraBlock(r, c, bsize, depth)
	}
	sA := &fe.snaps[depth][4]
	sB := &fe.snaps[depth][5]
	sA.save(fe, r, c, bsize, 7, false, nil)
	fe.interPredSSE = math.MaxInt64
	var jInter int64
	if fe.sp.nonrd {
		jInter = fe.nonrdInterBlock(r, c, bsize, depth)
	} else {
		jInter = fe.searchInterBlock(r, c, bsize, depth)
	}
	if fe.sp.skipIntraIfSkip && len(fe.blocks) > 0 && fe.blocks[len(fe.blocks)-1].skip {
		return jInter
	}
	if fe.sp.intraPrune && fe.intraPredSSE(r, c, bsize)*100 > fe.interPredSSE*int64(max(fe.sp.intraPrunePct, 100)) {
		return jInter
	}
	sB.save(fe, r, c, bsize, 7, true, sA)
	sA.restore(fe)
	n := fe.grid.interNbr(r, c)
	cnt := fe.countSink()
	cnt.symbol(0, fe.cdf.IsInter[n.isInterCtx()][:])
	cnt.cost += fe.skipModeRate(r, c, bsize, false)
	jIntra := fe.searchIntraBlock(r, c, bsize, depth) + fe.lambda*int64(cnt.cost)
	if jInter <= jIntra {
		sB.restore(fe)
		return jInter
	}
	return jIntra
}

type interCand struct {
	mode     int
	refMvIdx int
	refs     [2]int
	m        [2]mv
	st       *mvStack
	cmp      compInfo // compound type variant (compound.go)
}

// lumaInterTxPositions lists the luma transform blocks of an inter block
// with a uniform split in decoding (transform_tree) order.
func (fe *frameEnc[P]) lumaInterTx(g *blockGeom, leaf int, fn func(x, y int)) {
	maxRect := int(spec.Max_Tx_Size_Rect[g.miSize])
	uw := int(spec.Tx_Width[maxRect])
	uh := int(spec.Tx_Height[maxRect])
	lw := int(spec.Tx_Width[leaf])
	lh := int(spec.Tx_Height[leaf])
	maxX := fe.miCols * spec.MI_SIZE
	maxY := fe.miRows * spec.MI_SIZE
	if fe.lossless {
		fe.lumaLosslessTx(g, fn)
		return
	}
	var rec func(x, y, w, h int)
	rec = func(x, y, w, h int) {
		if x >= maxX || y >= maxY {
			return
		}
		switch {
		case w <= lw && h <= lh:
			fn(x, y)
		case w > h:
			rec(x, y, w/2, h)
			rec(x+w/2, y, w/2, h)
		case w < h:
			rec(x, y, w, h/2)
			rec(x, y+h/2, w, h/2)
		default:
			rec(x, y, w/2, h/2)
			rec(x+w/2, y, w/2, h/2)
			rec(x, y+h/2, w/2, h/2)
			rec(x+w/2, y+h/2, w/2, h/2)
		}
	}
	bw, bh := blockWidth(g.miSize), blockHeight(g.miSize)
	for y := 0; y < bh; y += uh {
		for x := 0; x < bw; x += uw {
			rec(g.miCol*4+x, g.miRow*4+y, uw, uh)
		}
	}
}

func (fe *frameEnc[P]) codeInterLuma(g *blockGeom, b *blockCtx, leaf int) (int64, int) {
	var dist int64
	rate := 0
	fe.lumaInterTx(g, leaf, func(x, y int) {
		d, r := fe.codeTx(g, b, 0, x, y, leaf, 0, 0, nil, 0, -1)
		dist += d
		rate += r
	})
	return dist, rate
}

func (fe *frameEnc[P]) codeInterChroma(g *blockGeom, b *blockCtx) (int64, int) {
	txSz := spec.TX_4X4
	if !fe.lossless {
		txSz = fe.getTxSizeUV(g.miSize)
	}
	stepX := int(spec.Tx_Width[txSz]) >> 2
	stepY := int(spec.Tx_Height[txSz]) >> 2
	planeSz := int(spec.Subsampled_Size[g.miSize][fe.subX][fe.subY])
	num4x4W := int(spec.Num_4x4_Blocks_Wide[planeSz])
	num4x4H := int(spec.Num_4x4_Blocks_High[planeSz])
	maxX := (fe.miCols * spec.MI_SIZE) >> uint(fe.subX)
	maxY := (fe.miRows * spec.MI_SIZE) >> uint(fe.subY)
	baseX := (g.miCol >> uint(fe.subX)) * spec.MI_SIZE
	baseY := (g.miRow >> uint(fe.subY)) * spec.MI_SIZE
	set := getTxSet(txSz, true, fe.fp.reducedTxSet)
	var dist int64
	rate := 0
	for plane := 1; plane < 3; plane++ {
		for y := 0; y < num4x4H; y += stepY {
			for x := 0; x < num4x4W; x += stepX {
				startX := baseX + 4*x
				startY := baseY + 4*y
				if startX >= maxX || startY >= maxY {
					continue
				}
				txType := spec.DCT_DCT
				if !fe.lossless && spec.Tx_Size_Sqr_Up[txSz] <= spec.TX_32X32 {
					x4 := max(g.miCol, (startX>>2)<<uint(fe.subX))
					y4 := max(g.miRow, (startY>>2)<<uint(fe.subY))
					t := int(fe.txTypes[y4*fe.miCols+x4])
					if txTypeInSet(set, t, true) {
						txType = t
					}
				}
				d, r := fe.codeTx(g, b, plane, startX, startY, txSz, x, y, nil, 0, txType)
				dist += d
				rate += r
			}
		}
	}
	return dist, rate
}

// predSSE returns the SSE of the current prediction (in rec) of a block.
func (fe *frameEnc[P]) blockSSE(g *blockGeom, planes int) int64 {
	var d int64
	for p := 0; p < planes; p++ {
		x, y, w, h := fe.planeRegion(p, g.miRow, g.miCol, g.miSize)
		if p > 0 && !g.hasChroma {
			continue
		}
		rp := &fe.rec[p]
		d += fe.sseClip(p, x, y, w, h, rp.pix[y*rp.stride+x:], rp.stride)
	}
	return d
}

// interModeRate costs is_inter, references, the mode, drl and mv.
func (fe *frameEnc[P]) interModeRate(blk *blockInfo, st *mvStack, n *interNbr) int {
	s := fe.countSink()
	s.symbol(1, fe.cdf.IsInter[n.isInterCtx()][:])
	bw4 := int(spec.Num_4x4_Blocks_Wide[blk.miSize])
	bh4 := int(spec.Num_4x4_Blocks_High[blk.miSize])
	writeRefFrames(&s, &fe.cdf, n, fe.fp.referenceSel, bw4, bh4, blk.refFrame)
	compound := blk.refFrame[1] > spec.INTRA_FRAME
	writeInterMode(&s, &fe.cdf, st, blk.yMode, blk.refMvIdx, compound)
	for i := 0; i < 1+b2i(compound); i++ {
		if getMode(blk.yMode, i) == spec.NEWMV {
			p := predMvFor(st, blk.yMode, blk.refMvIdx, i)
			writeMv(&s, &fe.cdf, mv{blk.mv[i][0] - p[0], blk.mv[i][1] - p[1]}, fe.fp.highPrecMv, fe.fp.forceIntMv, 0)
		}
	}
	fe.writeInterIntra(&s, &fe.cdf, blk)
	writeMotionMode(&s, &fe.cdf, blk)
	fe.writeCompoundType(&s, &fe.cdf, blk, n)
	fe.writeInterpFilter(&s, &fe.cdf, blk)
	return s.cost
}

// storeInterMI writes the block's inter mode info into the grid.
func (fe *frameEnc[P]) storeInterMI(blk *blockInfo, txSize int) {
	bw4 := int(spec.Num_4x4_Blocks_Wide[blk.miSize])
	bh4 := int(spec.Num_4x4_Blocks_High[blk.miSize])
	rows := min(bh4, fe.miRows-blk.miRow)
	cols := min(bw4, fe.miCols-blk.miCol)
	for y := 0; y < rows; y++ {
		row := fe.grid.mi[(blk.miRow+y)*fe.grid.stride+blk.miCol:]
		for x := 0; x < cols; x++ {
			mi := &row[x]
			*mi = miInfo{
				mv:       blk.mv,
				refFrame: [2]int8{int8(blk.refFrame[0]), int8(blk.refFrame[1])},
				miSize:   uint8(blk.miSize),
				yMode:    uint8(blk.yMode),
				uvMode:   mi.uvMode,
				txSize:   uint8(txSize),
				interp:   [2]uint8{uint8(blk.interp[0]), uint8(blk.interp[1])},
				skip:     blk.skip,
				skipMode: blk.skipMode,
				isInter:  true,
				cmp:      blk.cmp,

				compGroupIdx: blk.cmp.groupIdx(),
				compoundIdx:  blk.cmp.compIdx(),
				isInterIntra: blk.cmp.ii,
				motionMode:   uint8(blk.motionMode),
			}
			if blk.cmp.ii {
				mi.refFrame[1] = spec.INTRA_FRAME
			}
			if blk.refFrame[1] <= spec.INTRA_FRAME {
				mi.mv[1] = mv{}
			}
		}
	}
}

// searchInterBlock evaluates single reference inter modes for a block.
func (fe *frameEnc[P]) searchInterBlock(r, c, bsize, depth int) int64 {
	fe.tmpStackN = 0
	var g blockGeom
	fe.setupGeom(&g, r, c, bsize)
	s0 := &fe.snaps[depth][6]
	sb := &fe.snaps[depth][7]
	sp := &fe.snaps[depth][3]
	s0.save(fe, r, c, bsize, 7, false, nil)
	txbStart := s0.nTxbs
	n := fe.grid.interNbr(r, c)
	planes := 1
	if g.hasChroma {
		planes = 3
	}
	bestJ := int64(math.MaxInt64)
	var best blockInfo
	maxSplit := 0
	if fe.cfg.txModeSelect && bsize > spec.BLOCK_4X4 && !fe.lossless {
		maxSplit = min(fe.sp.interTxSplit, spec.MAX_VARTX_DEPTH)
	}
	skCtx := fe.grid.skipCtx(r, c)
	fe.mvp.scanNeighbours(r, c, bsize, &fe.nbScratch)
	cands := fe.candBuf[:0]
	defer func() { fe.candBuf = cands[:0] }()
	var meMv [spec.TOTAL_REFS_PER_FRAME]mv
	var singleStack [spec.TOTAL_REFS_PER_FRAME]*mvStack
	var refScore [spec.TOTAL_REFS_PER_FRAME]int64
	var meDone [spec.TOTAL_REFS_PER_FRAME]bool
	minScore := int64(math.MaxInt64)
	px, py, pw, ph := fe.planeRegion(0, r, c, bsize)
	for _, ref := range fe.activeRefs {
		stp := fe.tmpStack()
		fe.mvp.findMvStackFrom(&fe.nbScratch, [2]int{ref, spec.NONE}, stp)
		refs := [2]int{ref, spec.NONE}
		first := len(cands)
		add := func(mode, idx int) {
			cands = append(cands, interCand{mode: mode, refMvIdx: idx, refs: refs, st: stp,
				m: [2]mv{predMvFor(stp, mode, idx, 0)}})
		}
		add(spec.NEARESTMV, 0)
		add(spec.NEARMV, 1)
		for idx := 2; idx < 4 && stp.numMvFound > idx; idx++ {
			add(spec.NEARMV, idx)
		}
		add(spec.GLOBALMV, 0)
		singleStack[ref] = stp
		if fe.sp.refPrunePct > 0 {
			sc := int64(math.MaxInt64)
			for i := first; i < len(cands); i++ {
				if mvValid(cands[i].m[0]) {
					sc = min(sc, fe.fullpelSSE(px, py, pw, ph, ref, cands[i].m[0]))
				}
			}
			refScore[ref] = sc
			minScore = min(minScore, sc)
		}
	}
	for _, ref := range fe.activeRefs {
		if fe.sp.refPrunePct > 0 && refScore[ref] > minScore && refScore[ref]*100 > minScore*int64(fe.sp.refPrunePct) {
			continue
		}
		stp := singleStack[ref]
		refs := [2]int{ref, spec.NONE}
		me := fe.motionSearch(&g, ref, stp)
		meMv[ref] = me
		meDone[ref] = true
		bestIdx, bestR := 0, math.MaxInt
		for idx := 0; idx < 3 && (idx == 0 || stp.numMvFound > idx); idx++ {
			p := predMvFor(stp, spec.NEWMV, idx, 0)
			if rr := fe.mvRate(me, p); rr < bestR {
				bestIdx, bestR = idx, rr
			}
		}
		cands = append(cands, interCand{mode: spec.NEWMV, refMvIdx: bestIdx, refs: refs, st: stp, m: [2]mv{me}})
	}
	if fe.fp.referenceSel && min(g.bw4, g.bh4) >= 2 && fe.sp.compound {
		for _, r0 := range fe.activeRefs {
			if r0 >= spec.BWDREF_FRAME {
				continue
			}
			if fe.sp.compoundLastOnly && r0 != spec.LAST_FRAME {
				continue
			}
			for _, r1 := range fe.activeRefs {
				if r1 < spec.BWDREF_FRAME {
					continue
				}
				refs := [2]int{r0, r1}
				stp := fe.tmpStack()
				fe.mvp.findMvStackFrom(&fe.nbScratch, refs, stp)
				add := func(mode, idx int) {
					cands = append(cands, interCand{mode: mode, refMvIdx: idx, refs: refs, st: stp,
						m: [2]mv{predMvFor(stp, mode, idx, 0), predMvFor(stp, mode, idx, 1)}})
				}
				add(spec.NEAREST_NEARESTMV, 0)
				add(spec.NEAR_NEARMV, 1)
				add(spec.GLOBAL_GLOBALMV, 0)
				if !meDone[r0] || !meDone[r1] {
					continue
				}
				bestIdx, bestR := 0, math.MaxInt
				for idx := 0; idx < 2 && (idx == 0 || stp.numMvFound > idx+1); idx++ {
					rr := fe.mvRate(meMv[r0], predMvFor(stp, spec.NEW_NEWMV, idx, 0)) +
						fe.mvRate(meMv[r1], predMvFor(stp, spec.NEW_NEWMV, idx, 1))
					if rr < bestR {
						bestIdx, bestR = idx, rr
					}
				}
				cands = append(cands, interCand{mode: spec.NEW_NEWMV, refMvIdx: bestIdx, refs: refs, st: stp,
					m: [2]mv{meMv[r0], meMv[r1]}})
			}
		}
	}
	cands = fe.segFilterCands(cands)
	seen := fe.seenBuf[:0]
	defer func() { fe.seenBuf = seen[:0] }()
	isSeen := func(cd *interCand) bool {
		for i := range seen {
			if seen[i].refs == cd.refs && seen[i].m == cd.m && seen[i].cmp == cd.cmp {
				return true
			}
		}
		return false
	}
	k := fe.sp.interFullRD
	if fe.sp.fullRDSmall > 0 && blockWidth(bsize)*blockHeight(bsize) <= 64 {
		k = fe.sp.fullRDSmall
	}
	if k > 0 && len(cands) > k {
		cands = fe.pruneInterCands(&g, r, c, bsize, cands, s0, &n, k)
	}
	if fe.sp.lateSubpel {
		var refined [spec.TOTAL_REFS_PER_FRAME]bool
		var rm [spec.TOTAL_REFS_PER_FRAME]mv
		refine := func(ref int) mv {
			if !refined[ref] {
				refined[ref] = true
				rm[ref] = fe.subpelRefine(&g, ref, singleStack[ref], meMv[ref])
			}
			return rm[ref]
		}
		for i := range cands {
			cd := &cands[i]
			switch cd.mode {
			case spec.NEWMV:
				cd.m[0] = refine(cd.refs[0])
			case spec.NEW_NEWMV:
				cd.m[0] = refine(cd.refs[0])
				cd.m[1] = refine(cd.refs[1])
			}
		}
	}
	// passes: 0 main candidate RD; 1 late tx-type search of the winner;
	// then switchable interpolation filter trials of the winner.
	type passSpec struct {
		late   bool
		filter int
		dual   int // dual filter trial: 1 varies interp[0], 2 interp[1] of the winner
		comp   int // 1: compound type search, 2: inter-intra search
		motion int // motion mode trial of the winner (OBMC, LOCALWARP)
	}
	cands = fe.addCompVariants(&g, cands, s0, &n)
	var passBuf [8]passSpec
	passes := append(passBuf[:0], passSpec{filter: fe.fp.interpFilterOr()})
	if fe.compTypesOn() && !fe.sp.compPerCand {
		passes = append(passes, passSpec{comp: 1, filter: fe.fp.interpFilterOr()})
	}
	if fe.interIntraOn() {
		passes = append(passes, passSpec{comp: 2, filter: fe.fp.interpFilterOr()})
	}
	fe.cs.resetTrack()
	if fe.sp.lateTxType {
		passes = append(passes, passSpec{late: true, filter: -1})
	}
	if fe.fp.interpFilter == spec.SWITCHABLE && fe.sp.interpSearch && blockWidth(bsize)*blockHeight(bsize) >= fe.sp.interpMinPix {
		passes = append(passes, passSpec{filter: spec.EIGHTTAP_SMOOTH}, passSpec{filter: spec.EIGHTTAP_SHARP})
		if fe.seq.dualFilter && fe.sp.dualFilterSearch {
			for _, f := range [3]int{spec.EIGHTTAP, spec.EIGHTTAP_SMOOTH, spec.EIGHTTAP_SHARP} {
				passes = append(passes, passSpec{filter: f, dual: 1}, passSpec{filter: f, dual: 2})
			}
		}
	}
	if fe.fp.motionSwitch && fe.sp.obmc {
		passes = append(passes, passSpec{filter: -1, motion: spec.OBMC})
	}
	if fe.fp.allowWarped && fe.sp.localWarp {
		passes = append(passes, passSpec{filter: -1, motion: spec.LOCALWARP})
	}
	bestCand, bestCandCur, bestAny := -1, 0, -1
	bestLumaSSE := int64(math.MaxInt64)
	for pass, ps := range passes {
		fe.dctOnly = (pass == 0 || ps.comp != 0) && fe.sp.lateTxType
		list := cands
		filter := ps.filter
		filter2 := filter
		var cmpOv compInfo
		if ps.comp != 0 {
			s0.restore(fe)
			idx, ci, ok := fe.compSearch(ps.comp, &g, cands, &n, filter)
			if !ok {
				continue
			}
			list, cmpOv, bestCandCur = cands[idx:idx+1], ci, idx
		} else if pass > 0 {
			cmpOv = best.cmp
			idx := bestAny
			if ps.late {
				idx = bestCand
				if best.skip {
					idx = -1
				}
			}
			if idx < 0 {
				continue
			}
			switch {
			case filter < 0:
				filter, filter2 = best.interp[0], best.interp[1]
			case !fe.needsInterpFilter(&best):
				continue
			case ps.dual == 1:
				filter2 = best.interp[1]
				if filter == best.interp[0] {
					continue
				}
			case ps.dual == 2:
				filter, filter2 = best.interp[0], filter
				if filter2 == best.interp[1] {
					continue
				}
			}
			list = cands[idx : idx+1]
		}
		for ci, cd := range list {
			if pass == 0 {
				bestCandCur = ci
			}
			newMode := cd.mode == spec.NEWMV || cd.mode == spec.NEW_NEWMV
			if pass > 0 {
			} else if !newMode {
				if isSeen(&cd) {
					continue
				}
				seen = append(seen, cd)
			} else if fe.sp.skipDupNew && isSeen(&cd) {
				continue
			}
			if !mvValid(cd.m[0]) || !mvValid(cd.m[1]) {
				continue
			}
			s0.restore(fe)
			blk := blockInfo{miRow: r, miCol: c, miSize: bsize, isInter: true,
				refFrame: cd.refs, yMode: cd.mode, refMvIdx: cd.refMvIdx,
				interp: [2]int{filter, filter2}}
			blk.mv = cd.m
			blk.stack = cd.st
			blk.cmp = cmpOv
			if pass == 0 {
				blk.cmp = cd.cmp
			}
			if testForceComp != nil {
				blk.cmp = testForceComp(blk)
			}
			if !fe.setupMotionMode(&g, &blk, ps.motion) {
				continue
			}
			if !fe.needsInterpFilter(&blk) {
				blk.interp = [2]int{spec.EIGHTTAP, spec.EIGHTTAP}
			}
			st := *cd.st
			blk.txSize = int(spec.Max_Tx_Size_Rect[bsize])
			fe.storeInterMI(&blk, blk.txSize)
			for p := 0; p < planes; p++ {
				fe.interPredictPlane(&g, p)
			}
			modeRate := fe.interModeRate(&blk, &st, &n) + fe.skipModeRate(r, c, bsize, false)
			predDist := fe.blockSSE(&g, planes)
			if ps.motion != spec.SIMPLE && fe.blockSSE(&g, 1)*100 >= fe.interPredSSE*int64(fe.sp.motionPrunePct) {
				continue
			}
			lumaSSE := fe.blockSSE(&g, 1)
			if pct := fe.sp.interpPrunePct; pct > 0 && pass > 0 && ps.comp == 0 && !ps.late && ps.motion == spec.SIMPLE &&
				lumaSSE*100 >= bestLumaSSE*int64(pct) {
				continue
			}
			if lumaSSE < fe.interPredSSE {
				fe.interPredSSE = lumaSSE
			}
			// skip candidate: prediction only
			cnt := fe.countSink()
			cnt.symbol(1, fe.cdf.Skip[skCtx][:])
			jSkip := fe.rd(modeRate+cnt.cost, predDist)
			sp.save(fe, r, c, bsize, 7, false, nil)
			bc := fe.blockCtxFor(&g, true, cd.mode, nil)
			candBestJ := jSkip
			candSplit := -1
			resOK := true
			if k := fe.sp.skipResDiv; k > 0 {
				stepSq := float64(fe.lambda) / (16 * lambdaScale)
				n := float64(blockWidth(bsize) * blockHeight(bsize) * (2 + planes) / 3)
				resOK = float64(predDist)*float64(k) >= n*stepSq
			}
			for split := 0; split <= maxSplit && resOK; split++ {
				leaf := varTxLeaf(bsize, split)
				if fe.lossless {
					leaf = spec.TX_4X4
				}
				if split > 0 && leaf == varTxLeaf(bsize, split-1) {
					break
				}
				sp.restore(fe)
				blk.txSplit = split
				blk.txSize = leaf
				fe.storeInterMI(&blk, leaf)
				dist, rate := fe.codeInterLuma(&g, &bc, leaf)
				if t := fe.sp.rdBreak; t > 0 {
					lj, bj := fe.rd(rate+modeRate, dist), min(bestJ, candBestJ)
					if bj < math.MaxInt64 && lj*100 >= bj*int64(100-t+1) {
						continue
					}
				}
				if g.hasChroma {
					d2, r2 := fe.codeInterChroma(&g, &bc)
					dist += d2
					rate += r2
				}
				cnt := fe.countSink()
				cnt.symbol(0, fe.cdf.Skip[skCtx][:])
				if maxSplit > 0 || (fe.cfg.txModeSelect && bsize > spec.BLOCK_4X4 && !fe.lossless) {
					writeVarTx(&cnt, &fe.cdf, &fe.grid, &blk)
				}
				j := fe.rd(rate+modeRate+cnt.cost, dist)
				allZero := true
				for i := txbStart; i < len(fe.txbs); i++ {
					if fe.txbs[i].eob != 0 {
						allZero = false
						break
					}
				}
				if !allZero && j < candBestJ {
					candBestJ, candSplit = j, split
					if candBestJ < bestJ {
						blk.skip = false
						blk.txbStart, blk.txbEnd = txbStart, len(fe.txbs)
						bestJ, best = candBestJ, blk
						bestLumaSSE = lumaSSE
						if pass == 0 || ps.comp != 0 {
							bestCand, bestAny = bestCandCur, bestCandCur
						}
						sb.save(fe, r, c, bsize, 7, true, s0)
					}
				}
			}
			if pass == 0 {
				fe.cs.track(ci, cd.refs, candBestJ)
			}
			if candSplit < 0 && jSkip < bestJ {
				// skipped block: prediction only, maximal transform size
				sp.restore(fe)
				blk.skip = true
				blk.txSplit = 0
				blk.txSize = int(spec.Max_Tx_Size_Rect[bsize])
				fe.storeInterMI(&blk, blk.txSize)
				fe.appendSkipTxbs(&g)
				blk.txbStart, blk.txbEnd = txbStart, len(fe.txbs)
				bestJ, best = jSkip, blk
				bestLumaSSE = lumaSSE
				if pass == 0 || ps.comp != 0 {
					bestCand, bestAny = -1, bestCandCur
				}
				sb.save(fe, r, c, bsize, 7, true, s0)
			}
		}
	}
	fe.dctOnly = false
	if fe.skipModeOK(bsize) {
		s0.restore(fe)
		refs := fe.fp.skipModeFrame
		stp := fe.tmpStack()
		fe.mvp.findMvStackFrom(&fe.nbScratch, refs, stp)
		blk := blockInfo{miRow: r, miCol: c, miSize: bsize, isInter: true, skip: true, skipMode: true,
			refFrame: refs, yMode: spec.NEAREST_NEARESTMV,
			interp: [2]int{fe.fp.interpFilterOr(), fe.fp.interpFilterOr()}, stack: stp}
		blk.mv = [2]mv{stp.refStackMv[0][0], stp.refStackMv[0][1]}
		blk.txSize = int(spec.Max_Tx_Size_Rect[bsize])
		if mvValid(blk.mv[0]) && mvValid(blk.mv[1]) {
			fe.storeInterMI(&blk, blk.txSize)
			for p := 0; p < planes; p++ {
				fe.interPredictPlane(&g, p)
			}
			j := fe.rd(fe.skipModeRate(r, c, bsize, true), fe.blockSSE(&g, planes))
			if j < bestJ {
				fe.appendSkipTxbs(&g)
				blk.txbStart, blk.txbEnd = txbStart, len(fe.txbs)
				bestJ, best = j, blk
				sb.save(fe, r, c, bsize, 7, true, s0)
			}
		}
	}
	sb.restore(fe)
	if best.stack != nil {
		p := fe.newStack()
		*p = *best.stack
		best.stack = p
	}
	fe.blocks = append(fe.blocks, best)
	return bestJ
}

func (fe *frameEnc[P]) skipModeOK(bsize int) bool {
	return fe.fp.skipModePres && blockWidth(bsize) >= 8 && blockHeight(bsize) >= 8
}

// skipModeRate is the cost of the skip_mode flag (0 when not coded).
func (fe *frameEnc[P]) skipModeRate(r, c, bsize int, v bool) int {
	if !fe.skipModeOK(bsize) {
		return 0
	}
	return symCost(fe.cdf.SkipMode[fe.grid.skipModeCtx(r, c)][:], b2i(v), 2)
}

// appendSkipTxbs records the (uncoded) transform blocks of a skipped inter
// block so that the loop filter sees the right transform sizes, and resets
// the coefficient contexts like the decoder.
func (fe *frameEnc[P]) appendSkipTxbs(g *blockGeom) {
	leaf := int(spec.Max_Tx_Size_Rect[g.miSize])
	if fe.lossless {
		leaf = spec.TX_4X4
	}
	fe.lumaInterTx(g, leaf, func(x, y int) {
		fe.txbs = append(fe.txbs, txbInfo{plane: 0, x4: x >> 2, y4: y >> 2, txSz: leaf})
		fe.markTx(0, x, y, leaf)
	})
	planes := 1
	if g.hasChroma {
		planes = 3
		txSz := spec.TX_4X4
		if !fe.lossless {
			txSz = fe.getTxSizeUV(g.miSize)
		}
		stepX := int(spec.Tx_Width[txSz]) >> 2
		stepY := int(spec.Tx_Height[txSz]) >> 2
		planeSz := int(spec.Subsampled_Size[g.miSize][fe.subX][fe.subY])
		num4x4W := int(spec.Num_4x4_Blocks_Wide[planeSz])
		num4x4H := int(spec.Num_4x4_Blocks_High[planeSz])
		maxX := (fe.miCols * spec.MI_SIZE) >> uint(fe.subX)
		maxY := (fe.miRows * spec.MI_SIZE) >> uint(fe.subY)
		baseX := (g.miCol >> uint(fe.subX)) * spec.MI_SIZE
		baseY := (g.miRow >> uint(fe.subY)) * spec.MI_SIZE
		for plane := 1; plane < 3; plane++ {
			for y := 0; y < num4x4H; y += stepY {
				for x := 0; x < num4x4W; x += stepX {
					sx, sy := baseX+4*x, baseY+4*y
					if sx >= maxX || sy >= maxY {
						continue
					}
					fe.txbs = append(fe.txbs, txbInfo{plane: plane, x4: sx >> 2, y4: sy >> 2, txSz: txSz})
					fe.markTx(plane, sx, sy, txSz)
				}
			}
		}
	}
	for plane := 0; plane < planes; plane++ {
		subX, subY := fe.planeSub(plane)
		for i := g.miCol >> uint(subX); i < (g.miCol+g.bw4)>>uint(subX); i++ {
			fe.cc.aboveLevel[plane][i] = 0
			fe.cc.aboveDc[plane][i] = 0
		}
		for i := g.miRow >> uint(subY); i < (g.miRow+g.bh4)>>uint(subY); i++ {
			fe.cc.leftLevel[plane][i] = 0
			fe.cc.leftDc[plane][i] = 0
		}
	}
}

// markTx marks a transform block as decoded (BlockDecoded).
func (fe *frameEnc[P]) markTx(plane, startX, startY, txSz int) {
	subX, subY := fe.planeSub(plane)
	row := (startY << uint(subY)) >> spec.MI_SIZE_LOG2
	col := (startX << uint(subX)) >> spec.MI_SIZE_LOG2
	fe.markDecoded(plane, (row&fe.sbMask)>>uint(subY), (col&fe.sbMask)>>uint(subX),
		int(spec.Tx_Width[txSz])>>2, int(spec.Tx_Height[txSz])>>2)
}

const stackChunk = 1024

// tmpStack returns a candidate mvStack valid until the next
// searchInterBlock call; the chosen block's stack is copied with newStack.
func (fe *frameEnc[P]) tmpStack() *mvStack {
	if fe.tmpStackN == len(fe.tmpStacks) {
		return fe.newStack()
	}
	st := &fe.tmpStacks[fe.tmpStackN]
	fe.tmpStackN++
	return st
}

// newStack returns an mvStack valid until the end of the frame.
func (fe *frameEnc[P]) newStack() *mvStack {
	if fe.stackUsed == len(fe.stackArena)*stackChunk {
		fe.stackArena = append(fe.stackArena, make([]mvStack, stackChunk))
	}
	st := &fe.stackArena[fe.stackUsed/stackChunk][fe.stackUsed%stackChunk]
	fe.stackUsed++
	return st
}

// modelRD estimates the RD cost of coding a residual with the given SSE
// over npix pixels at quantizer step acQ (Laplacian-ish model).
func (fe *frameEnc[P]) modelRD(sse int64, npix int, acQ int) int64 {
	if npix == 0 {
		return 0
	}
	step := float64(acQ) / 8
	if fe.bitDepth > 8 {
		step /= float64(int(1) << uint(fe.bitDepth-8))
		sse >>= uint(2 * (fe.bitDepth - 8))
	}
	v := float64(sse) / float64(npix)
	q2 := step * step
	if v < q2/16 {
		return fe.rd(0, int64(v*float64(npix))<<uint(2*(fe.bitDepth-8)))
	}
	bits := 0.5 * math.Log2(12*v/q2+1) * float64(npix) * 0.6
	dist := math.Min(v, q2/12) * float64(npix)
	return fe.rd(int(bits*costOne), int64(dist)<<uint(2*(fe.bitDepth-8)))
}

// pruneInterCands ranks inter candidates by a model RD on the luma
// prediction and keeps the best k.
func (fe *frameEnc[P]) pruneInterCands(g *blockGeom, r, c, bsize int, cands []interCand, s0 *snapshot[P], n *interNbr, k int) []interCand {
	type scored struct {
		cd interCand
		j  int64
	}
	var tmp [24]scored
	sc := tmp[:0]
	x, y, w, h := fe.planeRegion(0, r, c, bsize)
	npix := min(w, fe.visW[0]-x) * min(h, fe.visH[0]-y)
	for _, cd := range cands {
		if !mvValid(cd.m[0]) || !mvValid(cd.m[1]) {
			continue
		}
		dup := false
		for _, o := range sc {
			if o.cd.refs == cd.refs && o.cd.m == cd.m {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		s0.restore(fe)
		blk := blockInfo{miRow: r, miCol: c, miSize: bsize, isInter: true,
			refFrame: cd.refs, yMode: cd.mode, refMvIdx: cd.refMvIdx, mv: cd.m,
			interp: [2]int{fe.fp.interpFilterOr(), fe.fp.interpFilterOr()}}
		blk.txSize = int(spec.Max_Tx_Size_Rect[bsize])
		var sse int64
		if fe.sp.fastPrune && cd.refs[1] <= spec.INTRA_FRAME && !(isGlobalMode(cd.mode) && fe.mt.gmWarp[cd.refs[0]]) {
			sse = fe.fullpelSSE(x, y, w, h, cd.refs[0], cd.m[0])
		} else {
			fe.storeInterMI(&blk, blk.txSize)
			fe.interPredictPlane(g, 0)
			rp := &fe.rec[0]
			sse = fe.sseClip(0, x, y, w, h, rp.pix[y*rp.stride+x:], rp.stride)
		}
		j := fe.modelRD(sse, npix, fe.acQ[0]) + fe.lambda*int64(fe.interModeRate(&blk, cd.st, n))
		if len(sc) < cap(sc) {
			sc = append(sc, scored{cd, j})
		}
	}
	s0.restore(fe)
	for i := 1; i < len(sc); i++ {
		for j := i; j > 0 && sc[j].j < sc[j-1].j; j-- {
			sc[j], sc[j-1] = sc[j-1], sc[j]
		}
	}
	out := cands[:0]
	for i := 0; i < len(sc) && i < k; i++ {
		if r := fe.sp.candRatio; i > 0 && r > 0 && sc[i].j > sc[0].j+sc[0].j*int64(r)/100 {
			break
		}
		out = append(out, sc[i].cd)
	}
	return out
}

// intraPredSSE returns the smallest luma SSE of a few block-level intra
// predictions (used to skip the intra search in inter frames).
func (fe *frameEnc[P]) intraPredSSE(r, c, bsize int) int64 {
	var g blockGeom
	fe.setupGeom(&g, r, c, bsize)
	bw, bh := blockWidth(bsize), blockHeight(bsize)
	x, y := c*4, r*4
	sbr, sbc := r&fe.sbMask, c&fe.sbMask
	haveAR := *fe.bd(0, sbr-1, sbc+g.bw4)
	haveBL := *fe.bd(0, sbr+g.bh4, sbc-1)
	pred := fe.predBuf[:bw*bh]
	best := int64(math.MaxInt64)
	for _, mode := range []int{spec.DC_PRED, spec.V_PRED, spec.H_PRED, spec.SMOOTH_PRED} {
		m := intraMode{mode: mode}
		fe.predictIntra(&g, 0, x, y, g.availL, g.availU, haveAR, haveBL, &m,
			int(spec.Mi_Width_Log2[bsize])+2, int(spec.Mi_Height_Log2[bsize])+2, pred, bw)
		if d := fe.sseClip(0, x, y, bw, bh, pred, bw); d < best {
			best = d
		}
	}
	return best
}

// needsInterpFilter mirrors the decoder's needs_interp_filter.
func (fe *frameEnc[P]) needsInterpFilter(blk *blockInfo) bool {
	large := min(blockWidth(blk.miSize), blockHeight(blk.miSize)) >= 8
	switch {
	case blk.skipMode || blk.motionMode == spec.LOCALWARP:
		return false
	case large && blk.yMode == spec.GLOBALMV:
		return fe.mvp.gmType(blk.refFrame[0]) == spec.TRANSLATION
	case large && blk.yMode == spec.GLOBAL_GLOBALMV:
		return fe.mvp.gmType(blk.refFrame[0]) == spec.TRANSLATION || fe.mvp.gmType(blk.refFrame[1]) == spec.TRANSLATION
	}
	return true
}

// writeInterpFilter codes the switchable interpolation filter(s).
func (fe *frameEnc[P]) writeInterpFilter(s *sink, c *CDFContext, blk *blockInfo) {
	if fe.fp.interpFilter != spec.SWITCHABLE || !fe.needsInterpFilter(blk) {
		return
	}
	dirs := 1
	if fe.seq.dualFilter {
		dirs = 2
	}
	for dir := 0; dir < dirs; dir++ {
		ctx := fe.grid.interpFilterCtx(blk.miRow, blk.miCol, dir, blk.refFrame)
		s.symbol(blk.interp[dir], c.InterpFilter[ctx][:])
	}
}

// fullpelSSE is the luma SSE of the block predicted at the nearest
// full-pel position (cheap ranking estimate, no interpolation).
func (fe *frameEnc[P]) fullpelSSE(x, y, w, h, ref int, m mv) int64 {
	rp := fe.refs[fe.fp.refFrameIdx[ref-spec.LAST_FRAME]]
	w = min(w, fe.visW[0]-x)
	h = min(h, fe.visH[0]-y)
	if w <= 0 || h <= 0 {
		return 0
	}
	dx := int((m[1] + 4) >> 3)
	dy := int((m[0] + 4) >> 3)
	ox := min(max(x+dx, -meBorder), fe.visW[0]+meBorder-w) + meBorder
	oy := min(max(y+dy, -meBorder), fe.visH[0]+meBorder-h) + meBorder
	pr := fe.mePad(rp)
	s := &fe.src[0]
	return encdsp.SSE(s.pix[y*s.stride+x:], s.stride, pr.pix[oy*pr.stride+ox:], pr.stride, w, h)
}
