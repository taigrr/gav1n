package encoder

import (
	"sync"

	"github.com/taigrr/gav1n/internal/dsp/encdsp"
	"github.com/taigrr/gav1n/internal/dsp/mc"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// Encoder-local compound kinds (the zero value is COMPOUND_AVERAGE).
const (
	cmpAverage = iota
	cmpDistance
	cmpWedge
	cmpDiffwtd
)

// compInfo carries the compound / inter-intra decision of an inter block.
type compInfo struct {
	typ        uint8
	wedgeIndex uint8
	wedgeSign  uint8
	maskType   uint8
	ii         bool
	iiMode     uint8
	iiWedge    bool
}

func (ci *compInfo) groupIdx() uint8 { return uint8(b2i(ci.typ == cmpWedge || ci.typ == cmpDiffwtd)) }
func (ci *compInfo) compIdx() uint8  { return uint8(b2i(ci.typ != cmpDistance)) }

// compScratch holds per-worker buffers of the compound / inter-intra code.
type compScratch[P pixel.Pixel] struct {
	cur   *miInfo
	g     *blockGeom
	mask  [mc.MaxBlock * mc.MaxBlock]uint8
	blend [mc.MaxBlock * mc.MaxBlock]P
	intra [32 * 32]P
	inter [32 * 32]P
	ra    [mc.MaxBlock * mc.MaxBlock]int32
	rd    [mc.MaxBlock * mc.MaxBlock]int32

	bestSingle, bestComp   int
	bestSingleJ, bestCompJ int64
}

func (cs *compScratch[P]) resetTrack() {
	cs.bestSingle, cs.bestComp = -1, -1
	cs.bestSingleJ, cs.bestCompJ = 1<<62, 1<<62
}

func (cs *compScratch[P]) track(idx int, refs [2]int, j int64) {
	if refs[1] > spec.INTRA_FRAME {
		if j < cs.bestCompJ {
			cs.bestComp, cs.bestCompJ = idx, j
		}
	} else if j < cs.bestSingleJ {
		cs.bestSingle, cs.bestSingleJ = idx, j
	}
}

func wedgeOK(bsize int) bool { return spec.Wedge_Bits[bsize] > 0 }

func interIntraAllowed(bsize int) bool {
	return bsize >= spec.BLOCK_8X8 && bsize <= spec.BLOCK_32X32
}

// writeInterIntra codes read_interintra_mode.
func (fe *frameEnc[P]) writeInterIntra(s *sink, c *CDFContext, blk *blockInfo) {
	if blk.skipMode || !fe.seq.interIntra || blk.refFrame[1] > spec.INTRA_FRAME || !interIntraAllowed(blk.miSize) {
		return
	}
	ci := &blk.cmp
	ctx := int(spec.Size_Group[blk.miSize]) - 1
	s.symbol(b2i(ci.ii), c.InterIntra[ctx][:])
	if !ci.ii {
		return
	}
	if s.counting && testForceComp != nil {
		s.cost -= 1 << 24
	}
	s.symbol(int(ci.iiMode), c.InterIntraMode[ctx][:])
	s.symbol(b2i(ci.iiWedge), c.WedgeInterIntra[blk.miSize][:])
	if ci.iiWedge {
		s.symbol(int(ci.wedgeIndex), c.WedgeIndex[blk.miSize][:])
	}
}

// writeCompoundType codes read_compound_type for compound blocks.
func (fe *frameEnc[P]) writeCompoundType(s *sink, c *CDFContext, blk *blockInfo, n *interNbr) {
	if blk.skipMode || blk.refFrame[1] <= spec.INTRA_FRAME {
		return
	}
	ci := &blk.cmp
	r, col := blk.miRow, blk.miCol
	if s.counting && testForceComp != nil && ci.typ != cmpAverage {
		s.cost -= 1 << 26
	}
	group := ci.groupIdx()
	if fe.seq.masked {
		ctx := 0
		if n.availU {
			if !n.aboveSingle {
				ctx += int(fe.grid.at(r-1, col).compGroupIdx)
			} else if n.aboveRef[0] == spec.ALTREF_FRAME {
				ctx += 3
			}
		}
		if n.availL {
			if !n.leftSingle {
				ctx += int(fe.grid.at(r, col-1).compGroupIdx)
			} else if n.leftRef[0] == spec.ALTREF_FRAME {
				ctx += 3
			}
		}
		s.symbol(int(group), c.CompGroupIdx[min(5, ctx)][:])
	}
	if group == 0 {
		if fe.seq.jntComp {
			fwd := abs(fe.relDist(fe.mvp.refOrderHint[blk.refFrame[0]], fe.fp.orderHint))
			bck := abs(fe.relDist(fe.mvp.refOrderHint[blk.refFrame[1]], fe.fp.orderHint))
			ctx := 0
			if fwd == bck {
				ctx = 3
			}
			if n.availU {
				if !n.aboveSingle {
					ctx += int(fe.grid.at(r-1, col).compoundIdx)
				} else if n.aboveRef[0] == spec.ALTREF_FRAME {
					ctx++
				}
			}
			if n.availL {
				if !n.leftSingle {
					ctx += int(fe.grid.at(r, col-1).compoundIdx)
				} else if n.leftRef[0] == spec.ALTREF_FRAME {
					ctx++
				}
			}
			s.symbol(int(ci.compIdx()), c.CompoundIdx[ctx][:])
		}
		return
	}
	if spec.Wedge_Bits[blk.miSize] > 0 {
		s.symbol(b2i(ci.typ == cmpDiffwtd), c.CompoundType[blk.miSize][:])
	}
	if ci.typ == cmpWedge {
		s.symbol(int(ci.wedgeIndex), c.WedgeIndex[blk.miSize][:])
		s.literal(int(ci.wedgeSign), 1)
	} else {
		s.literal(int(ci.maskType), 1)
	}
}

func copyWedge(mask []uint8, bsize, sign, idx int) {
	m := mc.WedgeMask(bsize, sign, idx)
	bw, bh := blockWidth(bsize), blockHeight(bsize)
	for i := 0; i < bh; i++ {
		copy(mask[i*mc.MaxBlock:i*mc.MaxBlock+bw], m[i*bw:(i+1)*bw])
	}
}

// compoundBlend finishes a compound prediction (fe.interPreds hold both
// predictions) according to the current block's compound type.
func (fe *frameEnc[P]) compoundBlend(dst []P, stride, plane, w, h int, cand *miInfo, rnd mc.Rounding) {
	const ps = mc.MaxBlock
	cur := fe.cs.cur
	typ := uint8(cmpAverage)
	if cur != nil && cur.refFrame[1] > spec.INTRA_FRAME {
		typ = cur.cmp.typ
	}
	p0, p1 := fe.interPreds[0][:], fe.interPreds[1][:]
	subX, subY := fe.planeSub(plane)
	switch typ {
	case cmpDistance:
		d0 := abs(fe.relDist(fe.mvp.refOrderHint[cand.refFrame[0]], fe.fp.orderHint))
		d1 := abs(fe.relDist(fe.mvp.refOrderHint[cand.refFrame[1]], fe.fp.orderHint))
		fwd, bck := mc.DistanceWeights(d0, d1)
		mc.DistAvg(dst, stride, p0, p1, ps, w, h, fwd, bck, fe.bitDepth, rnd)
	case cmpWedge:
		if plane == 0 {
			copyWedge(fe.cs.mask[:], int(cur.miSize), int(cur.cmp.wedgeSign), int(cur.cmp.wedgeIndex))
		}
		mc.MaskBlend(dst, stride, p0, p1, ps, fe.cs.mask[:], ps, w, h, subX, subY, fe.bitDepth, rnd)
	case cmpDiffwtd:
		if plane == 0 {
			mc.DiffWeightMask(fe.cs.mask[:], ps, p0, p1, ps, w, h, cur.cmp.maskType != 0, fe.bitDepth, rnd)
		}
		mc.MaskBlend(dst, stride, p0, p1, ps, fe.cs.mask[:], ps, w, h, subX, subY, fe.bitDepth, rnd)
	default:
		mc.Avg(dst, stride, p0, p1, ps, w, h, fe.bitDepth, rnd)
	}
}

// appendCompPasses adds the compound type (1) and inter-intra (2) search
// passes after the main candidate pass.
func appendCompPasses[T any](passes []T, comp, ii bool, mk func(int) T) []T {
	if comp {
		passes = append(passes, mk(1))
	}
	if ii {
		passes = append(passes, mk(2))
	}
	return passes
}

func (fe *frameEnc[P]) compTypesOn() bool {
	return fe.sp.compound && fe.sp.compTypes && fe.fp.referenceSel && (fe.seq.masked || fe.seq.jntComp)
}

func (fe *frameEnc[P]) interIntraOn() bool { return fe.sp.interIntra && fe.seq.interIntra }

// candBlk builds the blockInfo of an inter candidate.
func (fe *frameEnc[P]) candBlk(g *blockGeom, cd *interCand, filter int) blockInfo {
	blk := blockInfo{miRow: g.miRow, miCol: g.miCol, miSize: g.miSize, isInter: true,
		refFrame: cd.refs, yMode: cd.mode, refMvIdx: cd.refMvIdx, mv: cd.m, stack: cd.st,
		interp: [2]int{filter, filter}}
	if !fe.needsInterpFilter(&blk) {
		blk.interp = [2]int{spec.EIGHTTAP, spec.EIGHTTAP}
	}
	blk.txSize = int(spec.Max_Tx_Size_Rect[g.miSize])
	return blk
}

// compSearch picks the candidate of a compound / inter-intra pass and the
// mode-info to try on it. ok is false when nothing beats the plain mode.
func (fe *frameEnc[P]) compSearch(kind int, g *blockGeom, cands []interCand, n *interNbr, filter int) (int, compInfo, bool) {
	if kind == 1 {
		idx := fe.cs.bestComp
		if idx < 0 {
			return 0, compInfo{}, false
		}
		ci, ok := fe.searchCompoundType(g, &cands[idx], filter, n)
		return idx, ci, ok
	}
	idx := fe.cs.bestSingle
	if idx < 0 || !interIntraAllowed(g.miSize) {
		return 0, compInfo{}, false
	}
	ci, ok := fe.searchInterIntra(g, &cands[idx], filter)
	return idx, ci, ok
}

func (fe *frameEnc[P]) visBlock(g *blockGeom) (x, y, bw, bh, w, h int) {
	x, y = g.miCol*4, g.miRow*4
	bw, bh = blockWidth(g.miSize), blockHeight(g.miSize)
	w = min(bw, fe.visW[0]-x)
	h = min(bh, fe.visH[0]-y)
	return
}

// searchCompoundType chooses the compound type of a compound candidate with
// a luma model RD (translation-only prediction estimate).
func (fe *frameEnc[P]) searchCompoundType(g *blockGeom, cd *interCand, filter int, n *interNbr) (compInfo, bool) {
	const ps = mc.MaxBlock
	x, y, bw, bh, w, h := fe.visBlock(g)
	if w <= 0 || h <= 0 {
		return compInfo{}, false
	}
	blk := fe.candBlk(g, cd, filter)
	rnd := mc.RoundingVars(fe.bitDepth, true)
	for i := 0; i < 2; i++ {
		_, ref, rs, lx, ly := fe.refPlane(cd.refs[i], 0)
		m := cd.m[i]
		sx, sy, stx, sty := mc.ScaleMV(x, y, int(m[0]), int(m[1]), 0, 0, fe.seq.width, fe.seq.height, fe.seq.width, fe.seq.height)
		mc.BlockInterPred(fe.interPreds[i][:], ps, ref, rs, lx, ly, sx, sy, stx, sty, bw, bh, blk.interp[1], blk.interp[0], rnd)
	}
	p0, p1 := fe.interPreds[0][:], fe.interPreds[1][:]
	buf := fe.cs.blend[:]
	mask := fe.cs.mask[:]
	npix := w * h
	eval := func(ci compInfo) int64 {
		blk.cmp = ci
		s := fe.countSink()
		fe.writeCompoundType(&s, &fe.cdf, &blk, n)
		sse := fe.sseClip(0, x, y, w, h, buf, ps)
		return fe.modelRD(sse, npix, fe.acQ[0]) + fe.lambda*int64(s.cost)
	}
	mc.Avg(buf, ps, p0, p1, ps, bw, bh, fe.bitDepth, rnd)
	bestJ := eval(compInfo{})
	best := compInfo{}
	try := func(ci compInfo) {
		if j := eval(ci); j < bestJ {
			bestJ, best = j, ci
		}
	}
	if fe.seq.jntComp {
		d0 := abs(fe.relDist(fe.mvp.refOrderHint[cd.refs[0]], fe.fp.orderHint))
		d1 := abs(fe.relDist(fe.mvp.refOrderHint[cd.refs[1]], fe.fp.orderHint))
		fwd, bck := mc.DistanceWeights(d0, d1)
		mc.DistAvg(buf, ps, p0, p1, ps, bw, bh, fwd, bck, fe.bitDepth, rnd)
		try(compInfo{typ: cmpDistance})
	}
	if !fe.seq.masked {
		return best, best.typ != cmpAverage
	}
	for mt := 0; mt < 2; mt++ {
		mc.DiffWeightMask(mask, ps, p0, p1, ps, bw, bh, mt != 0, fe.bitDepth, rnd)
		mc.MaskBlend(buf, ps, p0, p1, ps, mask, ps, bw, bh, 0, 0, fe.bitDepth, rnd)
		try(compInfo{typ: cmpDiffwtd, maskType: uint8(mt)})
	}
	if spec.Wedge_Bits[g.miSize] > 0 {
		// residual domain wedge estimate: e = 64*R1 + m*(R0-R1)
		src := &fe.src[0]
		ra, rdf := fe.cs.ra[:], fe.cs.rd[:]
		for i := 0; i < h; i++ {
			srow := src.pix[(y+i)*src.stride+x:]
			for j := 0; j < w; j++ {
				sv := int32(srow[j]) << uint(rnd.PostRound)
				r0 := sv - p0[i*ps+j]
				r1 := sv - p1[i*ps+j]
				ra[i*bw+j] = r1
				rdf[i*bw+j] = r0 - r1
			}
		}
		bestE := int64(1<<63 - 1)
		bestIdx, bestSign := 0, 0
		for idx := 0; idx < 16; idx++ {
			e0, e1 := wedgeEnergy(g.miSize, idx, ra, rdf, w, h, bw)
			if e0 < bestE {
				bestE, bestIdx, bestSign = e0, idx, 0
			}
			if e1 < bestE {
				bestE, bestIdx, bestSign = e1, idx, 1
			}
		}
		copyWedge(mask, g.miSize, bestSign, bestIdx)
		mc.MaskBlend(buf, ps, p0, p1, ps, mask, ps, bw, bh, 0, 0, fe.bitDepth, rnd)
		try(compInfo{typ: cmpWedge, wedgeIndex: uint8(bestIdx), wedgeSign: uint8(bestSign)})
	}
	return best, best.typ != cmpAverage
}

// testForceComp, when set (tests only), overrides the compound /
// inter-intra decision of every evaluated inter candidate.
var testForceComp func(blk *blockInfo)

var (
	wedge32Once sync.Once
	wedge32     [spec.BLOCK_SIZES][16][]int32
)

// wedgeMask32 returns the sign-0 wedge mask widened to int32.
func wedgeMask32(bsize, idx int) []int32 {
	wedge32Once.Do(func() {
		for bs := range spec.BLOCK_SIZES {
			if !wedgeOK(bs) {
				continue
			}
			for i := range 16 {
				m := mc.WedgeMask(bs, 0, i)
				t := make([]int32, len(m))
				for k, v := range m {
					t[k] = int32(v)
				}
				wedge32[bs][i] = t
			}
		}
	})
	return wedge32[bsize][idx]
}

// wedgeEnergy returns the residual energies of wedge idx with sign 0 and
// 1 over the visible w x h region (residuals have stride bw).
func wedgeEnergy(bsize, idx int, r1, d []int32, w, h, bw int) (e0, e1 int64) {
	m := wedgeMask32(bsize, idx)
	if w == bw {
		return encdsp.WedgeSSE(r1, d, m, w*h)
	}
	for i := 0; i < h; i++ {
		a, b := encdsp.WedgeSSE(r1[i*bw:], d[i*bw:], m[i*bw:], w)
		e0 += a
		e1 += b
	}
	return
}

// addCompVariants appends, for every compound candidate, a copy carrying
// the compound type chosen by the model search (the average variant stays
// in the list so full RD decides between them).
func (fe *frameEnc[P]) addCompVariants(g *blockGeom, cands []interCand, s0 *snapshot[P], n *interNbr) []interCand {
	if !fe.sp.compPerCand || !fe.compTypesOn() {
		return cands
	}
	s0.restore(fe)
	nc := len(cands)
	for i := 0; i < nc; i++ {
		cd := cands[i]
		if cd.refs[1] <= spec.INTRA_FRAME || !mvValid(cd.m[0]) || !mvValid(cd.m[1]) {
			continue
		}
		if ci, ok := fe.searchCompoundType(g, &cd, fe.fp.interpFilterOr(), n); ok {
			cd.cmp = ci
			cands = append(cands, cd)
		}
	}
	return cands
}
