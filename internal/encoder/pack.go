package encoder

import "github.com/taigrr/gav1n/internal/spec"

// sbWriter walks coded decisions in decoder order and emits (or adapts)
// symbols.
type sbWriter[P interface{ ~uint8 | ~uint16 }] struct {
	fe     *frameEnc[P]
	s      sink
	cdf    *CDFContext
	cc     *coefCtx
	cursor int
	// cdef index coded for the current 64x64 blocks
	cdefCoded [4]bool
	sbRow     int
	sbCol     int
	lrRef     lrRefs
	aq        aqWriter
}

func (w *sbWriter[P]) writeSB(r, c int) {
	w.cdefCoded = [4]bool{}
	w.sbRow, w.sbCol = r, c
	if w.fe.fp.aq != nil {
		w.fe.resetBlockQuant()
	}
	w.writeLR(r, c)
	w.aqStartSB(r, c)
	w.writePartition(r, c, w.fe.sbSize)
}

func (w *sbWriter[P]) writePartition(r, c, bSize int) {
	fe := w.fe
	if r >= fe.miRows || c >= fe.miCols {
		return
	}
	num4x4 := int(spec.Num_4x4_Blocks_Wide[bSize])
	half := num4x4 >> 1
	quarter := half >> 1
	hasRows := r+half < fe.miRows
	hasCols := c+half < fe.miCols
	partition := spec.PARTITION_NONE
	if bSize >= spec.BLOCK_8X8 {
		partition = int(fe.part[spec.Mi_Width_Log2[bSize]][r*fe.miCols+c])
		ctx := fe.grid.partitionCtx(r, c, bSize)
		writePartition(&w.s, w.cdf, bSize, ctx, hasRows, hasCols, partition)
	}
	subSize := int(spec.Partition_Subsize[partition][bSize])
	splitSize := int(spec.Partition_Subsize[spec.PARTITION_SPLIT][bSize])
	switch partition {
	case spec.PARTITION_NONE:
		w.writeBlock(r, c, subSize)
	case spec.PARTITION_HORZ:
		w.writeBlock(r, c, subSize)
		if hasRows {
			w.writeBlock(r+half, c, subSize)
		}
	case spec.PARTITION_VERT:
		w.writeBlock(r, c, subSize)
		if hasCols {
			w.writeBlock(r, c+half, subSize)
		}
	case spec.PARTITION_SPLIT:
		w.writePartition(r, c, subSize)
		w.writePartition(r, c+half, subSize)
		w.writePartition(r+half, c, subSize)
		w.writePartition(r+half, c+half, subSize)
	case spec.PARTITION_HORZ_A:
		w.writeBlock(r, c, splitSize)
		w.writeBlock(r, c+half, splitSize)
		w.writeBlock(r+half, c, subSize)
	case spec.PARTITION_HORZ_B:
		w.writeBlock(r, c, subSize)
		w.writeBlock(r+half, c, splitSize)
		w.writeBlock(r+half, c+half, splitSize)
	case spec.PARTITION_VERT_A:
		w.writeBlock(r, c, splitSize)
		w.writeBlock(r+half, c, splitSize)
		w.writeBlock(r, c+half, subSize)
	case spec.PARTITION_VERT_B:
		w.writeBlock(r, c, subSize)
		w.writeBlock(r, c+half, splitSize)
		w.writeBlock(r+half, c+half, splitSize)
	case spec.PARTITION_HORZ_4:
		for i := 0; i < 4; i++ {
			if i < 3 || r+quarter*3 < fe.miRows {
				w.writeBlock(r+quarter*i, c, subSize)
			}
		}
	default:
		for i := 0; i < 4; i++ {
			if i < 3 || c+quarter*3 < fe.miCols {
				w.writeBlock(r, c+quarter*i, subSize)
			}
		}
	}
}

func (w *sbWriter[P]) writeBlock(r, c, bsize int) {
	fe := w.fe
	blk := &fe.blocks[w.cursor]
	w.cursor++
	if blk.miRow != r || blk.miCol != c || blk.miSize != bsize {
		panic("encoder: block order mismatch")
	}
	var g blockGeom
	fe.setupGeom(&g, r, c, bsize)
	fb := 0
	if fe.seq.use128 {
		fb = ((r>>4)&1)*2 + (c>>4)&1
	}
	cdefPending := !w.cdefCoded[fb]
	cdefIdx := 0
	if fe.cdefIdx != nil {
		cdefIdx = int(fe.cdefIdx[(r>>4)*fe.cdefStride+(c>>4)])
	}
	if !blk.skip && cdefPending && fe.cfg.cdefEnabled && !fe.fp.codedLossless {
		w.cdefCoded[fb] = true
	}
	b := *blk
	b.cdefIdx = cdefIdx
	w.aqBeginBlock(blk)
	if fe.fp.frameIsIntra && fe.fp.aq != nil {
		w.writeIntraFrameModeInfoAQ(&b, &g, cdefPending)
	} else if fe.fp.frameIsIntra {
		writeIntraFrameModeInfo(&w.s, w.cdf, &fe.grid, &fe.cfg, &b, g.hasChroma, cdefPending)
	} else {
		w.writeInterFrameModeInfo(&b, &g, cdefPending)
	}
	if blk.skip {
		w.resetBlockContext(&g)
		return
	}
	bc := fe.blockCtxFor(&g, blk.isInter, blk.yMode, &intraMode{mode: blk.yMode, useFilterIntra: blk.useFilterIntra, filterIntraMode: blk.filterIntraMode})
	for i := blk.txbStart; i < blk.txbEnd; i++ {
		tb := &fe.txbs[i]
		subX, subY := fe.planeSub(tb.plane)
		var lv []int32
		if tb.eob > 0 {
			lv = fe.coefs[tb.coefOff : tb.coefOff+tb.coefLen]
		}
		writeCoeffs(&w.s, w.cdf, w.cc, &bc, fe.miCols>>uint(subX), fe.miRows>>uint(subY),
			tb.plane, tb.x4, tb.y4, tb.txSz, tb.txType, tb.eob, lv, &fe.quantScr)
	}
}

func (w *sbWriter[P]) resetBlockContext(g *blockGeom) {
	fe := w.fe
	planes := 1
	if g.hasChroma {
		planes = 3
	}
	for plane := 0; plane < planes; plane++ {
		subX, subY := fe.planeSub(plane)
		for i := g.miCol >> uint(subX); i < (g.miCol+g.bw4)>>uint(subX); i++ {
			w.cc.aboveLevel[plane][i] = 0
			w.cc.aboveDc[plane][i] = 0
		}
		for i := g.miRow >> uint(subY); i < (g.miRow+g.bh4)>>uint(subY); i++ {
			w.cc.leftLevel[plane][i] = 0
			w.cc.leftDc[plane][i] = 0
		}
	}
}

func (w *sbWriter[P]) writeInterFrameModeInfo(blk *blockInfo, g *blockGeom, cdefPending bool) {
	fe := w.fe
	c := w.cdf
	s := &w.s
	r, col := blk.miRow, blk.miCol
	n := fe.grid.interNbr(r, col)
	w.interSegID(blk, true)
	if fe.fp.skipModePres && blockWidth(blk.miSize) >= 8 && blockHeight(blk.miSize) >= 8 {
		s.symbol(b2i(blk.skipMode), c.SkipMode[fe.grid.skipModeCtx(r, col)][:])
	}
	if !blk.skipMode && w.skipCoded(blk) {
		s.symbol(b2i(blk.skip), c.Skip[fe.grid.skipCtx(r, col)][:])
	}
	w.interSegID(blk, false)
	if cdefPending && !blk.skip && fe.cfg.cdefEnabled && !fe.fp.codedLossless {
		s.literal(blk.cdefIdx, fe.cfg.cdefBits)
	}
	w.writeDeltas(blk)
	if blk.skipMode {
		return
	}
	inferInter, inferRefs, inferMode := w.segInferred(blk)
	if !inferInter {
		s.symbol(b2i(blk.isInter), c.IsInter[n.isInterCtx()][:])
	}
	if !blk.isInter {
		s.symbol(blk.yMode, c.YMode[spec.Size_Group[blk.miSize]][:])
		writeIntraModesTail(s, c, &fe.grid, &fe.cfg, blk, g.hasChroma)
		writeTxSizeIntra(s, c, &fe.grid, &fe.cfg, blk)
		return
	}
	if !inferRefs {
		writeRefFrames(s, c, &n, fe.fp.referenceSel, g.bw4, g.bh4, blk.refFrame)
	}
	st := blk.stack
	compound := blk.refFrame[1] > spec.INTRA_FRAME
	if !inferMode {
		writeInterMode(s, c, st, blk.yMode, blk.refMvIdx, compound)
	}
	for i := 0; i < 1+b2i(compound) && !inferMode; i++ {
		if getMode(blk.yMode, i) == spec.NEWMV {
			p := predMvFor(st, blk.yMode, blk.refMvIdx, i)
			writeMv(s, c, mv{blk.mv[i][0] - p[0], blk.mv[i][1] - p[1]}, fe.fp.highPrecMv, fe.fp.forceIntMv, 0)
		}
	}
	fe.writeInterIntra(s, c, blk)
	writeMotionMode(s, c, blk)
	fe.writeCompoundType(s, c, blk, &n)
	fe.writeInterpFilter(s, c, blk)
	if fe.cfg.txModeSelect && blk.miSize > spec.BLOCK_4X4 && !blk.skip && !fe.lossless {
		writeVarTx(s, c, &fe.grid, blk)
	}
}
