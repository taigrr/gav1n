package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/spec"
)

const (
	ibcMaxChecks  = 256 // hash chain entries examined per block
	ibcMaxMatches = 2   // hash matches kept (lowest DV rate) for full RD
)

// ibcBlockOK reports whether intrabc is searched for the block.
func (fe *frameEnc[P]) ibcBlockOK(r, c, bsize int) bool {
	if !fe.fp.allowIntrabc || fe.ibc == nil {
		return false
	}
	bw, bh := blockWidth(bsize), blockHeight(bsize)
	if bw < 8 || bh < 8 || bw > 64 || bh > 64 {
		return false
	}
	if r+bh/4 > fe.miRows || c+bw/4 > fe.miCols {
		return false
	}
	if a := fe.fp.aq; a != nil && a.segEnabled {
		seg := fe.curSeg
		if a.active(seg, spec.SEG_LVL_SKIP) {
			return false
		}
	}
	return true
}

// ibcCandidates returns DVs worth a full RD trial: the DV predictor and the
// cheapest exact source matches found through the hash table.
func (fe *frameEnc[P]) ibcCandidates(r, c, bsize int, hasChroma bool, pred mv, out []mv) []mv {
	if fe.dvValid(r, c, bsize, pred, hasChroma) {
		out = append(out, pred)
	}
	t := fe.ibc
	bw, bh := blockWidth(bsize), blockHeight(bsize)
	x0, y0 := c*spec.MI_SIZE, r*spec.MI_SIZE
	if t.hw == 0 || x0+bw > t.w || y0+bh > t.h || fe.ibcFlat(x0, y0) {
		return out
	}
	hsh := t.hashes[y0*t.hw+x0]
	sbBottom := (r/fe.sbSize4 + 1) * fe.sbSize4 * spec.MI_SIZE
	var best [ibcMaxMatches]mv
	var bestR [ibcMaxMatches]int
	nBest := 0
	checks, walked := 0, 0
	for p := t.head[hsh&t.mask]; p >= 0 && checks < ibcMaxChecks && walked < 16*ibcMaxChecks; p = t.next[p] {
		walked++
		py, px := int(p)/t.hw, int(p)%t.hw
		if py+bh > sbBottom {
			break
		}
		if t.hashes[p] != hsh || px+bw > t.w || py+bh > t.h {
			continue
		}
		dv := mv{int32((py - y0) * 8), int32((px - x0) * 8)}
		if dv == pred || !fe.dvValid(r, c, bsize, dv, hasChroma) {
			continue
		}
		checks++
		if !fe.srcEqual(x0, y0, px, py, bw, bh) {
			continue
		}
		rate := fe.dvRate(dv, pred)
		if nBest == ibcMaxMatches && rate >= bestR[nBest-1] {
			continue
		}
		if nBest < ibcMaxMatches {
			nBest++
		}
		k := nBest - 1
		for k > 0 && bestR[k-1] > rate {
			best[k], bestR[k] = best[k-1], bestR[k-1]
			k--
		}
		best[k], bestR[k] = dv, rate
	}
	return append(out, best[:nBest]...)
}

// srcEqual compares two luma source regions.
func (fe *frameEnc[P]) srcEqual(x0, y0, x1, y1, w, h int) bool {
	s := &fe.src[0]
	for y := 0; y < h; y++ {
		a := s.pix[(y0+y)*s.stride+x0 : (y0+y)*s.stride+x0+w]
		b := s.pix[(y1+y)*s.stride+x1 : (y1+y)*s.stride+x1+w]
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
	}
	return true
}

// searchIntraOrIntrabc searches intra modes and intra block copy for a
// block of an intrabc frame.
func (fe *frameEnc[P]) searchIntraOrIntrabc(r, c, bsize, depth int) int64 {
	noIbc := fe.lambda * int64(symCost(fe.cdf.Intrabc[:], 0, 2))
	if !fe.ibcBlockOK(r, c, bsize) {
		return fe.searchIntraBlock(r, c, bsize, depth) + noIbc
	}
	var g blockGeom
	fe.setupGeom(&g, r, c, bsize)
	fe.tmpStackN = 0
	fe.mvp.scanNeighbours(r, c, bsize, &fe.nbScratch)
	st := fe.tmpStack()
	fe.mvp.findMvStackFrom(&fe.nbScratch, [2]int{spec.INTRA_FRAME, spec.NONE}, st)
	pred := fe.dvPredictor(r, st)
	var buf [1 + ibcMaxMatches]mv
	cands := fe.ibcCandidates(r, c, bsize, g.hasChroma, pred, buf[:0])
	if len(cands) == 0 {
		return fe.searchIntraBlock(r, c, bsize, depth) + noIbc
	}
	sA := &fe.snaps[depth][4]
	sB := &fe.snaps[depth][5]
	sA.save(fe, r, c, bsize, 7, false, nil)
	jIntra := fe.searchIntraBlock(r, c, bsize, depth) + noIbc
	sB.save(fe, r, c, bsize, 7, true, sA)
	sA.restore(fe)
	jIbc, ok := fe.searchIntrabcBlock(&g, depth, pred, cands)
	if ok && jIbc < jIntra {
		return jIbc
	}
	sB.restore(fe)
	return jIntra
}

// searchIntrabcBlock evaluates intrabc with the candidate DVs; on success
// the best block is appended and the state left as coded.
func (fe *frameEnc[P]) searchIntrabcBlock(g *blockGeom, depth int, pred mv, cands []mv) (int64, bool) {
	r, c, bsize := g.miRow, g.miCol, g.miSize
	s0 := &fe.snaps[depth][6]
	sb := &fe.snaps[depth][7]
	sp := &fe.snaps[depth][3]
	s0.save(fe, r, c, bsize, 7, false, nil)
	txbStart := s0.nTxbs
	planes := 1
	if g.hasChroma {
		planes = 3
	}
	maxSplit := 0
	if fe.cfg.txModeSelect && bsize > spec.BLOCK_4X4 && !fe.lossless {
		maxSplit = min(max(fe.sp.interTxSplit, 1), spec.MAX_VARTX_DEPTH)
	}
	skCtx := fe.grid.skipCtx(r, c)
	ibcRate := symCost(fe.cdf.Intrabc[:], 1, 2)
	bestJ := int64(math.MaxInt64)
	var best blockInfo
	found := false
	for _, dv := range cands {
		s0.restore(fe)
		blk := blockInfo{miRow: r, miCol: c, miSize: bsize, isInter: true, useIntrabc: true,
			refFrame: [2]int{spec.INTRA_FRAME, spec.NONE}, yMode: spec.DC_PRED, uvMode: spec.DC_PRED,
			interp: [2]int{spec.BILINEAR, spec.BILINEAR}, dvPred: pred}
		blk.mv[0] = dv
		blk.txSize = int(spec.Max_Tx_Size_Rect[bsize])
		fe.storeIntrabcMI(&blk, blk.txSize)
		fe.intrabcPredict(g, dv, planes)
		modeRate := ibcRate + fe.dvRate(dv, pred)
		predDist := fe.blockSSE(g, planes)
		cnt := fe.countSink()
		cnt.symbol(1, fe.cdf.Skip[skCtx][:])
		jSkip := fe.rd(modeRate+cnt.cost, predDist)
		sp.save(fe, r, c, bsize, 7, false, nil)
		bc := fe.blockCtxFor(g, true, spec.DC_PRED, nil)
		candSplit := -1
		candBestJ := jSkip
		for split := 0; split <= maxSplit; split++ {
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
			fe.storeIntrabcMI(&blk, leaf)
			dist, rate := fe.codeInterLuma(g, &bc, leaf)
			if g.hasChroma {
				d2, r2 := fe.codeInterChroma(g, &bc)
				dist += d2
				rate += r2
			}
			cnt := fe.countSink()
			cnt.symbol(0, fe.cdf.Skip[skCtx][:])
			if fe.cfg.txModeSelect && bsize > spec.BLOCK_4X4 && !fe.lossless {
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
				if j < bestJ {
					blk.skip = false
					blk.txbStart, blk.txbEnd = txbStart, len(fe.txbs)
					bestJ, best, found = j, blk, true
					sb.save(fe, r, c, bsize, 7, true, s0)
				}
			}
		}
		if candSplit < 0 && jSkip < bestJ {
			sp.restore(fe)
			blk.skip = true
			blk.txSplit = 0
			blk.txSize = int(spec.Max_Tx_Size_Rect[bsize])
			fe.storeIntrabcMI(&blk, blk.txSize)
			fe.appendSkipTxbs(g)
			blk.txbStart, blk.txbEnd = txbStart, len(fe.txbs)
			bestJ, best, found = jSkip, blk, true
			sb.save(fe, r, c, bsize, 7, true, s0)
		}
	}
	if !found {
		s0.restore(fe)
		return 0, false
	}
	sb.restore(fe)
	fe.blocks = append(fe.blocks, best)
	return bestJ, true
}
