package encoder

import (
	"fmt"
	"math/bits"

	"github.com/taigrr/gav1n/internal/spec"
)

// codeSpatialSeg codes read_segment_id for the block at (r, c). When skip
// is set nothing is coded and the segment must equal the prediction.
func (fe *frameEnc[P]) codeSpatialSeg(s *sink, cdf *CDFContext, r, c, seg int, skip bool) {
	pred, ctx := fe.spatialSegPred(r, c)
	if skip {
		if seg != pred {
			panic("encoder: skipped block segment differs from prediction")
		}
		return
	}
	a := fe.fp.aq
	s.symbol(negInterleave(seg, pred, a.lastActive+1), cdf.SegmentID[ctx][:])
}

// codeInterSeg codes inter_segment_id after the preSkip gate; skipPath is
// set for the post-skip call of a skipped block. commit updates the
// temporal prediction contexts.
func (fe *frameEnc[P]) codeInterSeg(s *sink, cdf *CDFContext, r, c, bsize int, skipPath, commit bool) {
	a := fe.fp.aq
	if !a.segEnabled || !a.updateMap {
		return
	}
	seg := int(fe.grid.at(r, c).segID)
	setPred := func(v uint8) {
		if !commit {
			return
		}
		h := min(int(spec.Num_4x4_Blocks_High[bsize]), fe.miRows-r)
		w := min(int(spec.Num_4x4_Blocks_Wide[bsize]), fe.miCols-c)
		for y := 0; y < h; y++ {
			row := a.predFlag[(r+y)*fe.miCols+c:]
			for x := 0; x < w; x++ {
				row[x] = v
			}
		}
	}
	if skipPath {
		setPred(0)
		fe.codeSpatialSeg(s, cdf, r, c, seg, true)
		return
	}
	if a.temporal {
		ctx := 0
		if fe.grid.inside(r, c-1) {
			ctx += int(a.predFlag[r*fe.miCols+c-1])
		}
		if fe.grid.inside(r-1, c) {
			ctx += int(a.predFlag[(r-1)*fe.miCols+c])
		}
		p := seg == fe.prevSegMin(r, c, bsize)
		s.symbol(b2i(p), cdf.SegmentIDPredicted[ctx][:])
		if !p {
			fe.codeSpatialSeg(s, cdf, r, c, seg, false)
		}
		setPred(uint8(b2i(p)))
		return
	}
	fe.codeSpatialSeg(s, cdf, r, c, seg, false)
}

// aqStartSB resets the per-superblock delta state.
func (w *sbWriter[P]) aqStartSB(r, c int) {
	fe := w.fe
	a := fe.fp.aq
	if a == nil || !a.dqPresent {
		return
	}
	w.aq.readDeltas = true
	if w.aq.init {
		return
	}
	w.aq.init = true
	w.aq.curQ, w.aq.curLF = fe.fp.baseQIdx, [4]int{}
	g := &fe.grid
	pr, pc := -1, -1
	switch {
	case c > g.tileCol0:
		pr, pc = r, c-fe.sbSize4
	case r > g.tileRow0:
		pr, pc = r-fe.sbSize4, g.tileCol0+((g.tileCol1-1-g.tileCol0)/fe.sbSize4)*fe.sbSize4
	}
	if pr >= 0 {
		i := a.sbIdx(pr, pc)
		w.aq.curQ = a.sbQ[i]
		if a.dlfPresent {
			w.aq.curLF = a.sbLF[i]
		}
	}
}

func writeDeltaSym(s *sink, cdf []uint16, v, small int) {
	av := abs(v)
	s.symbol(min(av, small), cdf)
	if av >= small {
		n := bits.Len(uint(av-1)) - 1
		s.literal(n-1, 3)
		s.literal(av-1-(1<<uint(n)), n)
	}
	if av != 0 {
		s.literal(b2i(v < 0), 1)
	}
}

// writeDeltas codes delta_qindex and delta_lf for the block.
func (w *sbWriter[P]) writeDeltas(blk *blockInfo) {
	fe := w.fe
	a := fe.fp.aq
	if a == nil || !a.dqPresent {
		return
	}
	defer func() { w.aq.readDeltas = false }()
	if (blk.miSize == fe.sbSize && blk.skip) || !w.aq.readDeltas {
		return
	}
	i := a.sbIdx(blk.miRow, blk.miCol)
	writeDeltaSym(&w.s, w.cdf.DeltaQ[:], (a.sbQ[i]-w.aq.curQ)>>uint(a.dqRes), spec.DELTA_Q_SMALL)
	w.aq.curQ = a.sbQ[i]
	if !a.dlfPresent {
		return
	}
	count := 1
	if a.dlfMulti {
		count = spec.FRAME_LF_COUNT
		if fe.numPlanes == 1 {
			count -= 2
		}
	}
	for k := 0; k < count; k++ {
		cdf := w.cdf.DeltaLF[:]
		if a.dlfMulti {
			cdf = w.cdf.DeltaLFMulti[k][:]
		}
		writeDeltaSym(&w.s, cdf, (a.sbLF[i][k]-w.aq.curLF[k])>>uint(a.dlfRes), spec.DELTA_LF_SMALL)
		w.aq.curLF[k] = a.sbLF[i][k]
	}
}

// aqBeginBlock sets the per-block quantizer state used while writing.
func (w *sbWriter[P]) aqBeginBlock(blk *blockInfo) {
	fe := w.fe
	if fe.fp.aq == nil {
		return
	}
	fe.applyQuant(int(fe.grid.at(blk.miRow, blk.miCol).segID), fe.fp.baseQIdx)
}

// skipCoded reports whether the skip flag is coded for the block.
func (w *sbWriter[P]) skipCoded(blk *blockInfo) bool {
	a := w.fe.fp.aq
	seg := int(w.fe.grid.at(blk.miRow, blk.miCol).segID)
	return !(a != nil && a.preSkip && a.active(seg, spec.SEG_LVL_SKIP))
}

// writeIntraFrameModeInfoAQ is intra_frame_mode_info with segmentation and
// delta syntax.
func (w *sbWriter[P]) writeIntraFrameModeInfoAQ(blk *blockInfo, g *blockGeom, cdefPending bool) {
	fe := w.fe
	a := fe.fp.aq
	s, c := &w.s, w.cdf
	r, col := blk.miRow, blk.miCol
	seg := int(fe.grid.at(r, col).segID)
	if a.segEnabled && a.preSkip {
		fe.codeSpatialSeg(s, c, r, col, seg, false)
	}
	if w.skipCoded(blk) {
		s.symbol(b2i(blk.skip), c.Skip[fe.grid.skipCtx(r, col)][:])
	}
	if a.segEnabled && !a.preSkip {
		fe.codeSpatialSeg(s, c, r, col, seg, blk.skip)
	}
	if cdefPending && !blk.skip && fe.cfg.cdefEnabled && !fe.fp.codedLossless {
		s.literal(blk.cdefIdx, fe.cfg.cdefBits)
	}
	w.writeDeltas(blk)
	if writeIntrabcInfo(s, c, &fe.grid, &fe.cfg, blk, fe.lossless) {
		return
	}
	actx, lctx := fe.grid.yModeCtx(r, col)
	s.symbol(blk.yMode, c.IntraFrameYMode[actx][lctx][:])
	writeIntraModesTail(s, c, &fe.grid, &fe.cfg, blk, g.hasChroma)
	writeTxSizeIntra(s, c, &fe.grid, &fe.cfg, blk)
}

// interSegID codes inter_segment_id(preSkip) when segmentation is on.
func (w *sbWriter[P]) interSegID(blk *blockInfo, preSkip bool) {
	a := w.fe.fp.aq
	if a == nil || !a.segEnabled || !a.updateMap || preSkip != a.preSkip {
		return
	}
	w.fe.codeInterSeg(&w.s, w.cdf, blk.miRow, blk.miCol, blk.miSize, !preSkip && blk.skip, true)
}

// segInferred returns inferred is_inter / refs / mode flags for the block.
func (w *sbWriter[P]) segInferred(blk *blockInfo) (isInter, refs, mode bool) {
	a := w.fe.fp.aq
	if a == nil || !a.segEnabled {
		return false, false, false
	}
	seg := int(w.fe.grid.at(blk.miRow, blk.miCol).segID)
	ref := a.active(seg, spec.SEG_LVL_REF_FRAME)
	gmv := a.active(seg, spec.SEG_LVL_SKIP) || a.active(seg, spec.SEG_LVL_GLOBALMV)
	if (a.active(seg, spec.SEG_LVL_SKIP) && !blk.skip) || (gmv && blk.isInter && (blk.yMode != spec.GLOBALMV || (!ref && blk.refFrame != [2]int{spec.LAST_FRAME, spec.NONE}))) {
		panic(fmt.Sprintf("encoder: segment %d features violated: skip %v mode %d refs %v inter %v", seg, blk.skip, blk.yMode, blk.refFrame, blk.isInter))
	}
	return ref || a.active(seg, spec.SEG_LVL_GLOBALMV), ref || gmv, gmv
}

// saveAQRef stores the segmentation state with the reference.
func (fe *frameEnc[P]) saveAQRef(dst *refPic[P]) {
	a := fe.fp.aq
	if a == nil || !a.segEnabled {
		dst.aq = nil
		return
	}
	ref := &aqRef{enabled: true, feat: a.feat, data: a.data}
	if !a.updateMap {
		ref.segMap = append([]uint8(nil), a.prev...)
	} else {
		ref.segMap = make([]uint8, fe.miRows*fe.miCols)
		for i := range ref.segMap {
			ref.segMap[i] = fe.grid.mi[i].segID
		}
	}
	if ref.segMap != nil && len(ref.segMap) == 0 {
		ref.segMap = nil
	}
	dst.aq = ref
}
