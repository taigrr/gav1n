package encoder

import (
	"github.com/taigrr/gav1n/internal/dsp/mc"
	"github.com/taigrr/gav1n/internal/spec"
)

// Intra block copy (allow_intrabc / use_intrabc, 5.11.24-26, 7.10.2.?).
//
// Displacement vectors are integer, predicted from the INTRA_FRAME mv
// stack, and must satisfy is_mv_valid. On top of the spec constraint the
// encoder only copies from superblocks the row-parallel search has
// certainly finished (see dvValid), so the output does not depend on the
// thread count.

// ibcHash is the 8x8 luma source hash table of an intrabc frame.
type ibcHash struct {
	w, h   int      // visible luma size
	hw     int      // hashed positions per row (w-7)
	hashes []uint32 // block hash per top-left position (hw * (h-7))
	head   []int32  // bucket -> first position (raster ascending), -1 none
	next   []int32
	mask   uint32
	rows   []uint32 // scratch: 8-pixel row hashes
}

const (
	ibcRowMul = 0x9E3779B1
	ibcColMul = 0x85EBCA77
)

// setupIntrabc prepares the frame for intra block copy.
func (fe *frameEnc[P]) setupIntrabc(fp *frameParams) {
	fe.cfg.allowIntrabc = fp.allowIntrabc
	if !fp.allowIntrabc {
		return
	}
	fe.cfg.cdefEnabled = false
	fe.buildIbcHash()
}

// buildIbcHash hashes every 8x8 luma source block of the frame.
func (fe *frameEnc[P]) buildIbcHash() {
	if fe.ibc == nil {
		fe.ibc = &ibcHash{}
	}
	t := fe.ibc
	w, h := fe.visW[0], fe.visH[0]
	t.w, t.h = w, h
	if w < 8 || h < 8 {
		t.hw = 0
		return
	}
	hw, hh := w-7, h-7
	t.hw = hw
	n := hw * hh
	src := &fe.src[0]
	if cap(t.rows) < hw*h {
		t.rows = make([]uint32, hw*h)
	}
	rows := t.rows[:hw*h]
	for y := 0; y < h; y++ {
		row := src.pix[y*src.stride:]
		out := rows[y*hw : (y+1)*hw]
		for x := range out {
			var v uint32
			for i := 0; i < 8; i++ {
				v = v*ibcRowMul + uint32(row[x+i]) + 1
			}
			out[x] = v
		}
	}
	if cap(t.hashes) < n {
		t.hashes = make([]uint32, n)
		t.next = make([]int32, n)
	}
	t.hashes, t.next = t.hashes[:n], t.next[:n]
	for y := 0; y < hh; y++ {
		for x := 0; x < hw; x++ {
			var v uint32
			for j := 0; j < 8; j++ {
				v = v*ibcColMul + rows[(y+j)*hw+x]
			}
			t.hashes[y*hw+x] = v
		}
	}
	bits := 10
	for 1<<bits < n && bits < 24 {
		bits++
	}
	nb := 1 << bits
	t.mask = uint32(nb - 1)
	if cap(t.head) < nb {
		t.head = make([]int32, nb)
	}
	t.head = t.head[:nb]
	for i := range t.head {
		t.head[i] = -1
	}
	for p := n - 1; p >= 0; p-- {
		y, x := p/hw, p%hw
		if fe.ibcFlat(x, y) {
			t.next[p] = -1
			continue
		}
		b := t.hashes[p] & t.mask
		t.next[p] = t.head[b]
		t.head[b] = int32(p)
	}
}

// ibcFlat reports whether the 8x8 luma source at (x, y) is a single value
// (flat blocks are left to intra prediction).
func (fe *frameEnc[P]) ibcFlat(x, y int) bool {
	src := &fe.src[0]
	v := src.pix[y*src.stride+x]
	for j := 0; j < 8; j++ {
		row := src.pix[(y+j)*src.stride+x : (y+j)*src.stride+x+8]
		for _, p := range row {
			if p != v {
				return false
			}
		}
	}
	return true
}

// dvValid is the spec is_mv_valid for an intrabc block plus the encoder's
// determinism limit: the source (including the extra chroma sample read by
// the bilinear filter at half-sample chroma positions) must lie in
// superblocks the row-parallel search has finished: SB rows above up to
// column C + (rows above), and SBs left of the current one in its row.
func (fe *frameEnc[P]) dvValid(r, c, bsize int, dv mv, hasChroma bool) bool {
	if abs(int(dv[0])) >= 1<<14 || abs(int(dv[1])) >= 1<<14 {
		return false
	}
	if dv[0]&7 != 0 || dv[1]&7 != 0 {
		return false
	}
	g := &fe.grid
	bw, bh := blockWidth(bsize), blockHeight(bsize)
	dr, dc := int(dv[0]>>3), int(dv[1]>>3)
	top := r*spec.MI_SIZE + dr
	left := c*spec.MI_SIZE + dc
	bottom := top + bh
	right := left + bw
	if hasChroma {
		if bw < 8 && fe.subX != 0 {
			left -= 4
		}
		if bh < 8 && fe.subY != 0 {
			top -= 4
		}
	}
	if top < g.tileRow0*spec.MI_SIZE || left < g.tileCol0*spec.MI_SIZE ||
		bottom > g.tileRow1*spec.MI_SIZE || right > g.tileCol1*spec.MI_SIZE {
		return false
	}
	sbH := fe.sbSize4 * spec.MI_SIZE
	activeSbRow := (r * spec.MI_SIZE) / sbH
	activeSb64Col := (c * spec.MI_SIZE) >> 6
	srcSbRow := (bottom - 1) / sbH
	srcSb64Col := (right - 1) >> 6
	totalSb64PerRow := ((g.tileCol1 - g.tileCol0 - 1) >> 4) + 1
	activeSb64 := activeSbRow*totalSb64PerRow + activeSb64Col
	srcSb64 := srcSbRow*totalSb64PerRow + srcSb64Col
	if srcSb64 >= activeSb64-spec.INTRABC_DELAY_SB64 {
		return false
	}
	gradient := 1 + spec.INTRABC_DELAY_SB64 + b2i(fe.seq.use128)
	wfOffset := gradient * (activeSbRow - srcSbRow)
	if srcSbRow > activeSbRow || srcSb64Col >= activeSb64Col-spec.INTRABC_DELAY_SB64+wfOffset {
		return false
	}
	// encoder limit
	ex, ey := right, bottom
	if fe.numPlanes > 1 {
		if fe.subX != 0 && dc&1 != 0 {
			ex += 2
		}
		if fe.subY != 0 && dr&1 != 0 {
			ey += 2
		}
	}
	if ex > g.tileCol1*spec.MI_SIZE || ey > g.tileRow1*spec.MI_SIZE {
		return false
	}
	sr, sc := (ey-1)/sbH, (ex-1)/sbH
	cr, cc := r/fe.sbSize4, c/fe.sbSize4
	switch {
	case sr > cr:
		return false
	case sr == cr:
		return sc < cc
	}
	return sc <= cc+(cr-sr)
}

// dvPredictor returns PredMv[0] of an intrabc block (assign_mv).
func (fe *frameEnc[P]) dvPredictor(r int, st *mvStack) mv {
	p := st.refStackMv[0][0]
	if p == (mv{}) {
		p = st.refStackMv[1][0]
	}
	if p == (mv{}) {
		sb4 := fe.sbSize4
		if r-sb4 < fe.grid.tileRow0 {
			p = mv{0, int32(-(sb4*spec.MI_SIZE + spec.INTRABC_DELAY_PIXELS) * 8)}
		} else {
			p = mv{int32(-(sb4 * spec.MI_SIZE * 8)), 0}
		}
	}
	return p
}

// dvRate is the rate of coding dv against pred.
func (fe *frameEnc[P]) dvRate(dv, pred mv) int {
	s := fe.countSink()
	writeMv(&s, &fe.cdf, mv{dv[0] - pred[0], dv[1] - pred[1]}, false, true, spec.MV_INTRABC_CONTEXT)
	return s.cost
}

// intrabcPredict builds the intrabc prediction of the block into rec
// (7.11.3 with the current frame as reference, bilinear filter).
func (fe *frameEnc[P]) intrabcPredict(g *blockGeom, dv mv, planes int) {
	rnd := mc.RoundingVars(fe.bitDepth, false)
	w0, h0 := fe.miCols*spec.MI_SIZE, fe.miRows*spec.MI_SIZE
	for p := 0; p < planes; p++ {
		subX, subY := fe.planeSub(p)
		planeSz := int(spec.Subsampled_Size[g.miSize][subX][subY])
		w := 4 * int(spec.Num_4x4_Blocks_Wide[planeSz])
		h := 4 * int(spec.Num_4x4_Blocks_High[planeSz])
		x := (g.miCol >> uint(subX)) * spec.MI_SIZE
		y := (g.miRow >> uint(subY)) * spec.MI_SIZE
		lastX := ((w0 + subX) >> uint(subX)) - 1
		lastY := ((h0 + subY) >> uint(subY)) - 1
		pb := &fe.rec[p]
		sx, sy, stepX, stepY := mc.ScaleMV(x, y, int(dv[0]), int(dv[1]), subX, subY, w0, h0, w0, h0)
		mc.PredictSingle(pb.pix[y*pb.stride+x:], pb.stride, pb.pix, pb.stride, lastX, lastY, sx, sy, stepX, stepY, w, h,
			spec.BILINEAR, spec.BILINEAR, fe.bitDepth, rnd)
	}
}

// storeIntrabcMI writes an intrabc block's mode info into the grid.
func (fe *frameEnc[P]) storeIntrabcMI(blk *blockInfo, txSize int) {
	bw4 := int(spec.Num_4x4_Blocks_Wide[blk.miSize])
	bh4 := int(spec.Num_4x4_Blocks_High[blk.miSize])
	rows := min(bh4, fe.miRows-blk.miRow)
	cols := min(bw4, fe.miCols-blk.miCol)
	for y := 0; y < rows; y++ {
		row := fe.grid.mi[(blk.miRow+y)*fe.grid.stride+blk.miCol:]
		for x := 0; x < cols; x++ {
			mi := &row[x]
			*mi = miInfo{
				mv:       [2]mv{blk.mv[0]},
				refFrame: [2]int8{spec.INTRA_FRAME, spec.NONE},
				miSize:   uint8(blk.miSize),
				yMode:    spec.DC_PRED,
				uvMode:   spec.DC_PRED,
				txSize:   uint8(txSize),
				interp:   [2]uint8{spec.BILINEAR, spec.BILINEAR},
				skip:     blk.skip,
				isInter:  true,
				segID:    mi.segID,
			}
		}
	}
}

// writeIntrabcInfo codes use_intrabc and, for intrabc blocks, the DV and
// the transform split. It reports whether the block uses intrabc (the
// intra mode syntax follows otherwise).
func writeIntrabcInfo(s *sink, c *CDFContext, g *modeGrid, f *frameCfg, blk *blockInfo, lossless bool) bool {
	if !f.allowIntrabc {
		return false
	}
	s.symbol(b2i(blk.useIntrabc), c.Intrabc[:])
	if !blk.useIntrabc {
		return false
	}
	writeMv(s, c, mv{blk.mv[0][0] - blk.dvPred[0], blk.mv[0][1] - blk.dvPred[1]}, false, true, spec.MV_INTRABC_CONTEXT)
	if f.txModeSelect && blk.miSize > spec.BLOCK_4X4 && !blk.skip && !lossless {
		writeVarTx(s, c, g, blk)
	}
	return true
}
