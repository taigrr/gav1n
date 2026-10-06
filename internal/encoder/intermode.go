package encoder

import "github.com/taigrr/gav1n/internal/spec"

// interNbr carries the neighbour reference information used by inter
// contexts.
type interNbr struct {
	availU, availL              bool
	aboveRef, leftRef           [2]int
	aboveIntra, leftIntra       bool
	aboveSingle, leftSingle     bool
}

func (g *modeGrid) interNbr(r, c int) interNbr {
	var n interNbr
	n.availU = g.inside(r-1, c)
	n.availL = g.inside(r, c-1)
	n.leftRef = [2]int{spec.INTRA_FRAME, spec.NONE}
	n.aboveRef = [2]int{spec.INTRA_FRAME, spec.NONE}
	if n.availL {
		mi := g.at(r, c-1)
		n.leftRef = [2]int{int(mi.refFrame[0]), int(mi.refFrame[1])}
	}
	if n.availU {
		mi := g.at(r-1, c)
		n.aboveRef = [2]int{int(mi.refFrame[0]), int(mi.refFrame[1])}
	}
	n.leftIntra = n.leftRef[0] <= spec.INTRA_FRAME
	n.aboveIntra = n.aboveRef[0] <= spec.INTRA_FRAME
	n.leftSingle = n.leftRef[1] <= spec.INTRA_FRAME
	n.aboveSingle = n.aboveRef[1] <= spec.INTRA_FRAME
	return n
}

func (n *interNbr) isInterCtx() int {
	switch {
	case n.availU && n.availL:
		if n.leftIntra && n.aboveIntra {
			return 3
		} else if n.leftIntra || n.aboveIntra {
			return 1
		}
	case n.availU:
		if n.aboveIntra {
			return 2
		}
	case n.availL:
		if n.leftIntra {
			return 2
		}
	}
	return 0
}

func (n *interNbr) countRefs(frameType int) int {
	c := 0
	if n.availU {
		if n.aboveRef[0] == frameType {
			c++
		}
		if n.aboveRef[1] == frameType {
			c++
		}
	}
	if n.availL {
		if n.leftRef[0] == frameType {
			c++
		}
		if n.leftRef[1] == frameType {
			c++
		}
	}
	return c
}

func refCountCtx(c0, c1 int) int {
	switch {
	case c0 < c1:
		return 0
	case c0 == c1:
		return 1
	}
	return 2
}

func checkBackward(r int) bool { return r >= spec.BWDREF_FRAME && r <= spec.ALTREF_FRAME }

func (n *interNbr) ctxCompRef() int {
	return refCountCtx(n.countRefs(spec.LAST_FRAME)+n.countRefs(spec.LAST2_FRAME),
		n.countRefs(spec.LAST3_FRAME)+n.countRefs(spec.GOLDEN_FRAME))
}
func (n *interNbr) ctxCompRefP1() int {
	return refCountCtx(n.countRefs(spec.LAST_FRAME), n.countRefs(spec.LAST2_FRAME))
}
func (n *interNbr) ctxCompRefP2() int {
	return refCountCtx(n.countRefs(spec.LAST3_FRAME), n.countRefs(spec.GOLDEN_FRAME))
}
func (n *interNbr) ctxCompBwdref() int {
	return refCountCtx(n.countRefs(spec.BWDREF_FRAME)+n.countRefs(spec.ALTREF2_FRAME), n.countRefs(spec.ALTREF_FRAME))
}
func (n *interNbr) ctxCompBwdrefP1() int {
	return refCountCtx(n.countRefs(spec.BWDREF_FRAME), n.countRefs(spec.ALTREF2_FRAME))
}
func (n *interNbr) ctxSingleRefP1() int {
	fwd := n.countRefs(spec.LAST_FRAME) + n.countRefs(spec.LAST2_FRAME) + n.countRefs(spec.LAST3_FRAME) + n.countRefs(spec.GOLDEN_FRAME)
	bwd := n.countRefs(spec.BWDREF_FRAME) + n.countRefs(spec.ALTREF2_FRAME) + n.countRefs(spec.ALTREF_FRAME)
	return refCountCtx(fwd, bwd)
}
func (n *interNbr) ctxUniCompRefP1() int {
	return refCountCtx(n.countRefs(spec.LAST2_FRAME), n.countRefs(spec.LAST3_FRAME)+n.countRefs(spec.GOLDEN_FRAME))
}

func isSamedirRefPair(r0, r1 int) bool { return (r0 >= spec.BWDREF_FRAME) == (r1 >= spec.BWDREF_FRAME) }

func (n *interNbr) ctxCompMode() int {
	cb := func(r int) int { return b2i(checkBackward(r)) }
	switch {
	case n.availU && n.availL:
		switch {
		case n.aboveSingle && n.leftSingle:
			return cb(n.aboveRef[0]) ^ cb(n.leftRef[0])
		case n.aboveSingle:
			return 2 + b2i(checkBackward(n.aboveRef[0]) || n.aboveIntra)
		case n.leftSingle:
			return 2 + b2i(checkBackward(n.leftRef[0]) || n.leftIntra)
		}
		return 4
	case n.availU:
		if n.aboveSingle {
			return cb(n.aboveRef[0])
		}
		return 3
	case n.availL:
		if n.leftSingle {
			return cb(n.leftRef[0])
		}
		return 3
	}
	return 1
}

func (n *interNbr) ctxCompRefType() int {
	above0, above1 := n.aboveRef[0], n.aboveRef[1]
	left0, left1 := n.leftRef[0], n.leftRef[1]
	aboveCompInter := n.availU && !n.aboveIntra && !n.aboveSingle
	leftCompInter := n.availL && !n.leftIntra && !n.leftSingle
	aboveUniComp := aboveCompInter && isSamedirRefPair(above0, above1)
	leftUniComp := leftCompInter && isSamedirRefPair(left0, left1)
	switch {
	case n.availU && !n.aboveIntra && n.availL && !n.leftIntra:
		samedir := b2i(isSamedirRefPair(above0, left0))
		switch {
		case !aboveCompInter && !leftCompInter:
			return 1 + 2*samedir
		case !aboveCompInter:
			if !leftUniComp {
				return 1
			}
			return 3 + samedir
		case !leftCompInter:
			if !aboveUniComp {
				return 1
			}
			return 3 + samedir
		default:
			switch {
			case !aboveUniComp && !leftUniComp:
				return 0
			case !aboveUniComp || !leftUniComp:
				return 2
			}
			return 3 + b2i((above0 == spec.BWDREF_FRAME) == (left0 == spec.BWDREF_FRAME))
		}
	case n.availU && n.availL:
		switch {
		case aboveCompInter:
			return 1 + 2*b2i(aboveUniComp)
		case leftCompInter:
			return 1 + 2*b2i(leftUniComp)
		}
		return 2
	case aboveCompInter:
		return 4 * b2i(aboveUniComp)
	case leftCompInter:
		return 4 * b2i(leftUniComp)
	}
	return 2
}

// writeRefFrames codes read_ref_frames for a non skip-mode block.
func writeRefFrames(s *sink, c *CDFContext, n *interNbr, refSelect bool, bw4, bh4 int, ref [2]int) {
	compound := ref[1] > spec.INTRA_FRAME
	if refSelect && min(bw4, bh4) >= 2 {
		s.symbol(b2i(compound), c.CompMode[n.ctxCompMode()][:])
	}
	if compound {
		uni := isSamedirRefPair(ref[0], ref[1])
		s.symbol(b2i(!uni), c.CompRefType[n.ctxCompRefType()][:])
		if uni {
			if ref[0] == spec.BWDREF_FRAME {
				s.symbol(1, c.UniCompRef[n.ctxSingleRefP1()][0][:])
				return
			}
			s.symbol(0, c.UniCompRef[n.ctxSingleRefP1()][0][:])
			if ref[1] == spec.LAST2_FRAME {
				s.symbol(0, c.UniCompRef[n.ctxUniCompRefP1()][1][:])
				return
			}
			s.symbol(1, c.UniCompRef[n.ctxUniCompRefP1()][1][:])
			s.symbol(b2i(ref[1] == spec.GOLDEN_FRAME), c.UniCompRef[n.ctxCompRefP2()][2][:])
			return
		}
		switch ref[0] {
		case spec.LAST_FRAME, spec.LAST2_FRAME:
			s.symbol(0, c.CompRef[n.ctxCompRef()][0][:])
			s.symbol(b2i(ref[0] == spec.LAST2_FRAME), c.CompRef[n.ctxCompRefP1()][1][:])
		default:
			s.symbol(1, c.CompRef[n.ctxCompRef()][0][:])
			s.symbol(b2i(ref[0] == spec.GOLDEN_FRAME), c.CompRef[n.ctxCompRefP2()][2][:])
		}
		if ref[1] == spec.ALTREF_FRAME {
			s.symbol(1, c.CompBwdRef[n.ctxCompBwdref()][0][:])
		} else {
			s.symbol(0, c.CompBwdRef[n.ctxCompBwdref()][0][:])
			s.symbol(b2i(ref[1] == spec.ALTREF2_FRAME), c.CompBwdRef[n.ctxCompBwdrefP1()][1][:])
		}
		return
	}
	r := ref[0]
	if r >= spec.BWDREF_FRAME {
		s.symbol(1, c.SingleRef[n.ctxSingleRefP1()][0][:])
		if r == spec.ALTREF_FRAME {
			s.symbol(1, c.SingleRef[n.ctxCompBwdref()][1][:])
			return
		}
		s.symbol(0, c.SingleRef[n.ctxCompBwdref()][1][:])
		s.symbol(b2i(r == spec.ALTREF2_FRAME), c.SingleRef[n.ctxCompBwdrefP1()][5][:])
		return
	}
	s.symbol(0, c.SingleRef[n.ctxSingleRefP1()][0][:])
	if r == spec.LAST3_FRAME || r == spec.GOLDEN_FRAME {
		s.symbol(1, c.SingleRef[n.ctxCompRef()][2][:])
		s.symbol(b2i(r == spec.GOLDEN_FRAME), c.SingleRef[n.ctxCompRefP2()][4][:])
		return
	}
	s.symbol(0, c.SingleRef[n.ctxCompRef()][2][:])
	s.symbol(b2i(r == spec.LAST2_FRAME), c.SingleRef[n.ctxCompRefP1()][3][:])
}

func hasNearmv(m int) bool {
	return m == spec.NEARMV || m == spec.NEAR_NEARMV || m == spec.NEAR_NEWMV || m == spec.NEW_NEARMV
}

// writeInterMode codes the inter mode and drl index.
func writeInterMode(s *sink, c *CDFContext, st *mvStack, mode, refMvIdx int, compound bool) {
	if compound {
		ctx := int(spec.Compound_Mode_Ctx_Map[st.refMvContext>>1][min(st.newMvContext, spec.COMP_NEWMV_CTXS-1)])
		s.symbol(mode-spec.NEAREST_NEARESTMV, c.CompoundMode[ctx][:])
	} else {
		s.symbol(b2i(mode != spec.NEWMV), c.NewMv[st.newMvContext][:])
		if mode != spec.NEWMV {
			s.symbol(b2i(mode != spec.GLOBALMV), c.ZeroMv[st.zeroMvContext][:])
			if mode != spec.GLOBALMV {
				s.symbol(b2i(mode != spec.NEARESTMV), c.RefMv[st.refMvContext][:])
			}
		}
	}
	if mode == spec.NEWMV || mode == spec.NEW_NEWMV {
		for idx := 0; idx < 2; idx++ {
			if st.numMvFound > idx+1 {
				s.symbol(b2i(refMvIdx != idx), c.DrlMode[st.drlCtxStack[idx]][:])
				if refMvIdx == idx {
					return
				}
			}
		}
	} else if hasNearmv(mode) {
		for idx := 1; idx < 3; idx++ {
			if st.numMvFound > idx+1 {
				s.symbol(b2i(refMvIdx != idx), c.DrlMode[st.drlCtxStack[idx]][:])
				if refMvIdx == idx {
					return
				}
			}
		}
	}
}

func getMode(yMode, refList int) int {
	if refList == 0 {
		switch {
		case yMode < spec.NEAREST_NEARESTMV:
			return yMode
		case yMode == spec.NEW_NEWMV || yMode == spec.NEW_NEARESTMV || yMode == spec.NEW_NEARMV:
			return spec.NEWMV
		case yMode == spec.NEAREST_NEARESTMV || yMode == spec.NEAREST_NEWMV:
			return spec.NEARESTMV
		case yMode == spec.NEAR_NEARMV || yMode == spec.NEAR_NEWMV:
			return spec.NEARMV
		}
		return spec.GLOBALMV
	}
	switch {
	case yMode == spec.NEW_NEWMV || yMode == spec.NEAREST_NEWMV || yMode == spec.NEAR_NEWMV:
		return spec.NEWMV
	case yMode == spec.NEAREST_NEARESTMV || yMode == spec.NEW_NEARESTMV:
		return spec.NEARESTMV
	case yMode == spec.NEAR_NEARMV || yMode == spec.NEW_NEARMV:
		return spec.NEARMV
	}
	return spec.GLOBALMV
}

// predMvFor returns PredMv[refList] (assign_mv, non intrabc).
func predMvFor(st *mvStack, yMode, refMvIdx, refList int) mv {
	m := getMode(yMode, refList)
	if m == spec.GLOBALMV {
		return st.globalMvs[refList]
	}
	pos := refMvIdx
	if m == spec.NEARESTMV {
		pos = 0
	}
	if m == spec.NEWMV && st.numMvFound <= 1 {
		pos = 0
	}
	return st.refStackMv[pos][refList]
}

// mvJoint returns the joint type of a diff.
func mvJoint(d mv) int {
	switch {
	case d[0] == 0 && d[1] == 0:
		return spec.MV_JOINT_ZERO
	case d[0] == 0:
		return spec.MV_JOINT_HNZVZ
	case d[1] == 0:
		return spec.MV_JOINT_HZVNZ
	}
	return spec.MV_JOINT_HNZVNZ
}

// writeMv codes diff (read_mv, ctx 0).
func writeMv(s *sink, c *CDFContext, d mv, allowHP, forceInt bool, ctx int) {
	j := mvJoint(d)
	s.symbol(j, c.MvJoint[ctx][:])
	if j == spec.MV_JOINT_HZVNZ || j == spec.MV_JOINT_HNZVNZ {
		writeMvComponent(s, c, int(d[0]), 0, allowHP, forceInt, ctx)
	}
	if j == spec.MV_JOINT_HNZVZ || j == spec.MV_JOINT_HNZVNZ {
		writeMvComponent(s, c, int(d[1]), 1, allowHP, forceInt, ctx)
	}
}

// mvComponentParts splits a nonzero component into class/offset fields.
func mvComponentParts(v int) (sign, class, c0, bitsv, fr, hp int) {
	if v < 0 {
		sign = 1
		v = -v
	}
	z := v - 1 // ((offset << 3) | (fr << 1) | hp) relative to class base
	if z < spec.CLASS0_SIZE<<3 {
		class = 0
		c0 = z >> 3
		fr = (z >> 1) & 3
		hp = z & 1
		return
	}
	// find class: base = CLASS0_SIZE << (class + 2)
	class = 1
	for (spec.CLASS0_SIZE << uint(class+3)) <= z {
		class++
	}
	off := z - (spec.CLASS0_SIZE << uint(class+2))
	bitsv = off >> 3
	fr = (off >> 1) & 3
	hp = off & 1
	return
}

func writeMvComponent(s *sink, c *CDFContext, v, comp int, allowHP, forceInt bool, ctx int) {
	sign, class, c0, d, fr, hp := mvComponentParts(v)
	s.symbol(sign, c.MvSign[ctx][comp][:])
	s.symbol(class, c.MvClass[ctx][comp][:])
	if class == spec.MV_CLASS_0 {
		s.symbol(c0, c.MvClass0Bit[ctx][comp][:])
		if !forceInt {
			s.symbol(fr, c.MvClass0Fr[ctx][comp][c0][:])
		}
		if allowHP {
			s.symbol(hp, c.MvClass0Hp[ctx][comp][:])
		}
		return
	}
	for i := 0; i < class; i++ {
		s.symbol((d>>uint(i))&1, c.MvBit[ctx][comp][i][:])
	}
	if !forceInt {
		s.symbol(fr, c.MvFr[ctx][comp][:])
	}
	if allowHP {
		s.symbol(hp, c.MvHp[ctx][comp][:])
	}
}

// interpFilterCtx mirrors the switchable interp filter context.
func (g *modeGrid) interpFilterCtx(r, c, dir int, ref [2]int) int {
	ctx := ((dir&1)*2 + b2i(ref[1] > spec.INTRA_FRAME)) * 4
	leftType, aboveType := 3, 3
	if g.inside(r, c-1) {
		mi := g.at(r, c-1)
		if int(mi.refFrame[0]) == ref[0] || int(mi.refFrame[1]) == ref[0] {
			leftType = int(mi.interp[dir])
		}
	}
	if g.inside(r-1, c) {
		mi := g.at(r-1, c)
		if int(mi.refFrame[0]) == ref[0] || int(mi.refFrame[1]) == ref[0] {
			aboveType = int(mi.interp[dir])
		}
	}
	switch {
	case leftType == aboveType:
		ctx += leftType
	case leftType == 3:
		ctx += aboveType
	case aboveType == 3:
		ctx += leftType
	default:
		ctx += 3
	}
	return ctx
}

// interTxCtx mirrors read_var_tx_size's txfm_split context.
func (g *modeGrid) aboveTxWidth(row, col, blkRow int, availU bool) int {
	if row == blkRow {
		if !availU {
			return 64
		}
		mi := g.at(row-1, col)
		if mi.skip && mi.isInter {
			return blockWidth(int(mi.miSize))
		}
	}
	return int(spec.Tx_Width[g.at(row-1, col).txSize])
}

func (g *modeGrid) leftTxHeight(row, col, blkCol int, availL bool) int {
	if col == blkCol {
		if !availL {
			return 64
		}
		mi := g.at(row, col-1)
		if mi.skip && mi.isInter {
			return blockHeight(int(mi.miSize))
		}
	}
	return int(spec.Tx_Height[g.at(row, col-1).txSize])
}

// writeVarTx codes the uniform tx split of an inter block (read_block_tx_size
// for TX_MODE_SELECT, inter, !skip).
func writeVarTx(s *sink, c *CDFContext, g *modeGrid, blk *blockInfo) {
	maxTxSz := int(spec.Max_Tx_Size_Rect[blk.miSize])
	txW4 := int(spec.Tx_Width[maxTxSz]) / spec.MI_SIZE
	txH4 := int(spec.Tx_Height[maxTxSz]) / spec.MI_SIZE
	bw4 := int(spec.Num_4x4_Blocks_Wide[blk.miSize])
	bh4 := int(spec.Num_4x4_Blocks_High[blk.miSize])
	availU := g.inside(blk.miRow-1, blk.miCol)
	availL := g.inside(blk.miRow, blk.miCol-1)
	var rec func(row, col, txSz, depth int)
	rec = func(row, col, txSz, depth int) {
		if row >= g.miRows || col >= g.miCols {
			return
		}
		if txSz != spec.TX_4X4 && depth != spec.MAX_VARTX_DEPTH {
			above := b2i(g.aboveTxWidth(row, col, blk.miRow, availU) < int(spec.Tx_Width[txSz]))
			left := b2i(g.leftTxHeight(row, col, blk.miCol, availL) < int(spec.Tx_Height[txSz]))
			size := min(64, max(blockWidth(blk.miSize), blockHeight(blk.miSize)))
			maxSq := findTxSize(size, size)
			ctx := (spec.TX_SIZES-1-maxSq)*6 + above + left
			if int(spec.Tx_Size_Sqr_Up[txSz]) != maxSq {
				ctx += 3
			}
			split := depth < blk.txSplit
			s.symbol(b2i(split), c.TxfmSplit[ctx][:])
			if !split {
				return
			}
		} else {
			return
		}
		sub := int(spec.Split_Tx_Size[txSz])
		stepW := int(spec.Tx_Width[sub]) / spec.MI_SIZE
		stepH := int(spec.Tx_Height[sub]) / spec.MI_SIZE
		w4 := int(spec.Tx_Width[txSz]) / spec.MI_SIZE
		h4 := int(spec.Tx_Height[txSz]) / spec.MI_SIZE
		for i := 0; i < h4; i += stepH {
			for j := 0; j < w4; j += stepW {
				rec(row+i, col+j, sub, depth+1)
			}
		}
	}
	for row := blk.miRow; row < blk.miRow+bh4; row += txH4 {
		for col := blk.miCol; col < blk.miCol+bw4; col += txW4 {
			rec(row, col, maxTxSz, 0)
		}
	}
}

func findTxSize(w, h int) int {
	tx := 0
	for ; tx < spec.TX_SIZES_ALL; tx++ {
		if int(spec.Tx_Width[tx]) == w && int(spec.Tx_Height[tx]) == h {
			break
		}
	}
	return tx
}

// varTxLeaf returns the leaf transform size of a uniform split.
func varTxLeaf(miSize, split int) int {
	t := int(spec.Max_Tx_Size_Rect[miSize])
	for i := 0; i < split && t != spec.TX_4X4; i++ {
		t = int(spec.Split_Tx_Size[t])
	}
	return t
}
