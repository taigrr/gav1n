package decoder

import "github.com/taigrr/gav1n/internal/spec"

func (t *tileState) interFrameModeInfo() {
	b := &t.b
	fh := t.fh
	b.useIntrabc = false
	if b.availL {
		mi := t.fmi.At(b.miRow, b.miCol-1)
		b.leftRefFrame = [2]int{int(mi.RefFrame[0]), int(mi.RefFrame[1])}
	} else {
		b.leftRefFrame = [2]int{spec.INTRA_FRAME, spec.NONE}
	}
	if b.availU {
		mi := t.fmi.At(b.miRow-1, b.miCol)
		b.aboveRefFrame = [2]int{int(mi.RefFrame[0]), int(mi.RefFrame[1])}
	} else {
		b.aboveRefFrame = [2]int{spec.INTRA_FRAME, spec.NONE}
	}
	b.leftIntra = b.leftRefFrame[0] <= spec.INTRA_FRAME
	b.aboveIntra = b.aboveRefFrame[0] <= spec.INTRA_FRAME
	b.leftSingle = b.leftRefFrame[1] <= spec.INTRA_FRAME
	b.aboveSingle = b.aboveRefFrame[1] <= spec.INTRA_FRAME
	b.skip = false
	t.interSegmentID(true)
	t.readSkipMode()
	if b.skipMode {
		b.skip = true
	} else {
		t.readSkip()
	}
	if !fh.SegIDPreSkip {
		t.interSegmentID(false)
	}
	b.lossless = fh.LosslessArray[b.segmentID]
	t.readCdef()
	t.readDeltaQIndex()
	t.readDeltaLF()
	t.readDeltas = false
	t.readIsInter()
	if b.isInter {
		t.interBlockModeInfo()
	} else {
		t.intraBlockModeInfo()
	}
}

func (t *tileState) getSegmentID() int {
	b := &t.b
	fh := t.fh
	xMis := min(fh.MiCols-b.miCol, b.bw4)
	yMis := min(fh.MiRows-b.miRow, b.bh4)
	seg := 7
	prev := t.d.fs.prevSegmentIDs
	for y := 0; y < yMis; y++ {
		row := prev[(b.miRow+y)*fh.MiCols+b.miCol:]
		for x := 0; x < xMis; x++ {
			seg = min(seg, int(row[x]))
		}
	}
	return seg
}

func (t *tileState) interSegmentID(preSkip bool) {
	b := &t.b
	fh := t.fh
	if !fh.SegmentationEnabled {
		b.segmentID = 0
		return
	}
	predicted := t.getSegmentID()
	if !fh.SegmentationUpdateMap {
		b.segmentID = predicted
		return
	}
	if preSkip && !fh.SegIDPreSkip {
		b.segmentID = 0
		return
	}
	setPred := func(v uint8) {
		for i := 0; i < b.bw4; i++ {
			t.aboveSegPred[b.miCol+i] = v
		}
		for i := 0; i < b.bh4; i++ {
			t.leftSegPred[b.miRow+i] = v
		}
	}
	if !preSkip && b.skip {
		setPred(0)
		t.readSegmentID()
		return
	}
	if fh.SegmentationTemporalUpdate {
		ctx := int(t.leftSegPred[b.miRow]) + int(t.aboveSegPred[b.miCol])
		p := t.sym(t.cdf.SegmentIDPredicted[ctx][:])
		if p != 0 {
			b.segmentID = predicted
		} else {
			t.readSegmentID()
		}
		setPred(uint8(p))
	} else {
		t.readSegmentID()
	}
}

func (t *tileState) readIsInter() {
	b := &t.b
	switch {
	case b.skipMode:
		b.isInter = true
	case t.segFeatureActive(spec.SEG_LVL_REF_FRAME):
		b.isInter = t.fh.FeatureData[b.segmentID][spec.SEG_LVL_REF_FRAME] != spec.INTRA_FRAME
	case t.segFeatureActive(spec.SEG_LVL_GLOBALMV):
		b.isInter = true
	default:
		ctx := 0
		switch {
		case b.availU && b.availL:
			if b.leftIntra && b.aboveIntra {
				ctx = 3
			} else if b.leftIntra || b.aboveIntra {
				ctx = 1
			}
		case b.availU:
			if b.aboveIntra {
				ctx = 2
			}
		case b.availL:
			if b.leftIntra {
				ctx = 2
			}
		}
		b.isInter = t.sym(t.cdf.IsInter[ctx][:]) != 0
	}
}

func (t *tileState) intraBlockModeInfo() {
	b := &t.b
	b.refFrame = [2]int{spec.INTRA_FRAME, spec.NONE}
	b.yMode = t.sym(t.cdf.YMode[spec.Size_Group[b.miSize]][:])
	t.intraAngleInfoY()
	if b.hasChroma {
		t.readUVMode()
	}
	b.paletteSizeY, b.paletteSizeUV = 0, 0
	if b.miSize >= spec.BLOCK_8X8 && blockWidth(b.miSize) <= 64 && blockHeight(b.miSize) <= 64 &&
		t.fh.AllowScreenContentTools != 0 {
		t.paletteModeInfo()
	}
	t.filterIntraModeInfo()
}

func hasNearmv(m int) bool {
	return m == spec.NEARMV || m == spec.NEAR_NEARMV || m == spec.NEAR_NEWMV || m == spec.NEW_NEARMV
}

func (t *tileState) interBlockModeInfo() {
	b := &t.b
	fh := t.fh
	seq := t.seq
	b.paletteSizeY, b.paletteSizeUV = 0, 0
	t.readRefFrames()
	isCompound := b.refFrame[1] > spec.INTRA_FRAME
	t.findMvStack(isCompound)
	switch {
	case b.skipMode:
		b.yMode = spec.NEAREST_NEARESTMV
	case t.segFeatureActive(spec.SEG_LVL_SKIP) || t.segFeatureActive(spec.SEG_LVL_GLOBALMV):
		b.yMode = spec.GLOBALMV
	case isCompound:
		ctx := int(spec.Compound_Mode_Ctx_Map[b.refMvContext>>1][min(b.newMvContext, spec.COMP_NEWMV_CTXS-1)])
		b.yMode = spec.NEAREST_NEARESTMV + t.sym(t.cdf.CompoundMode[ctx][:])
	default:
		if t.sym(t.cdf.NewMv[b.newMvContext][:]) == 0 {
			b.yMode = spec.NEWMV
		} else if t.sym(t.cdf.ZeroMv[b.zeroMvContext][:]) == 0 {
			b.yMode = spec.GLOBALMV
		} else if t.sym(t.cdf.RefMv[b.refMvContext][:]) == 0 {
			b.yMode = spec.NEARESTMV
		} else {
			b.yMode = spec.NEARMV
		}
	}
	b.refMvIdx = 0
	if b.yMode == spec.NEWMV || b.yMode == spec.NEW_NEWMV {
		for idx := 0; idx < 2; idx++ {
			if b.numMvFound > idx+1 {
				drl := t.sym(t.cdf.DrlMode[b.drlCtxStack[idx]][:])
				if drl == 0 {
					b.refMvIdx = idx
					break
				}
				b.refMvIdx = idx + 1
			}
		}
	} else if hasNearmv(b.yMode) {
		b.refMvIdx = 1
		for idx := 1; idx < 3; idx++ {
			if b.numMvFound > idx+1 {
				drl := t.sym(t.cdf.DrlMode[b.drlCtxStack[idx]][:])
				if drl == 0 {
					b.refMvIdx = idx
					break
				}
				b.refMvIdx = idx + 1
			}
		}
	}
	t.assignMv(isCompound)
	t.readInterintraMode(isCompound)
	t.readMotionMode(isCompound)
	t.readCompoundType(isCompound)
	if fh.InterpolationFilter == spec.SWITCHABLE {
		dirs := 1
		if seq.EnableDualFilter {
			dirs = 2
		}
		for dir := 0; dir < dirs; dir++ {
			if t.needsInterpFilter() {
				ctx := ((dir&1)*2 + b2i(b.refFrame[1] > spec.INTRA_FRAME)) * 4
				leftType, aboveType := 3, 3
				if b.availL {
					mi := t.fmi.At(b.miRow, b.miCol-1)
					if int(mi.RefFrame[0]) == b.refFrame[0] || int(mi.RefFrame[1]) == b.refFrame[0] {
						leftType = int(mi.InterpFilter[dir])
					}
				}
				if b.availU {
					mi := t.fmi.At(b.miRow-1, b.miCol)
					if int(mi.RefFrame[0]) == b.refFrame[0] || int(mi.RefFrame[1]) == b.refFrame[0] {
						aboveType = int(mi.InterpFilter[dir])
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
				b.interpFilter[dir] = t.sym(t.cdf.InterpFilter[ctx][:])
			} else {
				b.interpFilter[dir] = spec.EIGHTTAP
			}
		}
		if !seq.EnableDualFilter {
			b.interpFilter[1] = b.interpFilter[0]
		}
	} else {
		b.interpFilter = [2]int{fh.InterpolationFilter, fh.InterpolationFilter}
	}
}

func (t *tileState) needsInterpFilter() bool {
	b := &t.b
	large := min(blockWidth(b.miSize), blockHeight(b.miSize)) >= 8
	switch {
	case b.skipMode || b.motionMode == spec.LOCALWARP:
		return false
	case large && b.yMode == spec.GLOBALMV:
		return t.fh.GmType[b.refFrame[0]] == spec.TRANSLATION
	case large && b.yMode == spec.GLOBAL_GLOBALMV:
		return t.fh.GmType[b.refFrame[0]] == spec.TRANSLATION || t.fh.GmType[b.refFrame[1]] == spec.TRANSLATION
	}
	return true
}

func (t *tileState) countRefs(frameType int) int {
	b := &t.b
	c := 0
	if b.availU {
		if b.aboveRefFrame[0] == frameType {
			c++
		}
		if b.aboveRefFrame[1] == frameType {
			c++
		}
	}
	if b.availL {
		if b.leftRefFrame[0] == frameType {
			c++
		}
		if b.leftRefFrame[1] == frameType {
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

func (t *tileState) ctxCompRef() int {
	return refCountCtx(t.countRefs(spec.LAST_FRAME)+t.countRefs(spec.LAST2_FRAME),
		t.countRefs(spec.LAST3_FRAME)+t.countRefs(spec.GOLDEN_FRAME))
}
func (t *tileState) ctxCompRefP1() int {
	return refCountCtx(t.countRefs(spec.LAST_FRAME), t.countRefs(spec.LAST2_FRAME))
}
func (t *tileState) ctxCompRefP2() int {
	return refCountCtx(t.countRefs(spec.LAST3_FRAME), t.countRefs(spec.GOLDEN_FRAME))
}
func (t *tileState) ctxCompBwdref() int {
	return refCountCtx(t.countRefs(spec.BWDREF_FRAME)+t.countRefs(spec.ALTREF2_FRAME), t.countRefs(spec.ALTREF_FRAME))
}
func (t *tileState) ctxCompBwdrefP1() int {
	return refCountCtx(t.countRefs(spec.BWDREF_FRAME), t.countRefs(spec.ALTREF2_FRAME))
}
func (t *tileState) ctxSingleRefP1() int {
	fwd := t.countRefs(spec.LAST_FRAME) + t.countRefs(spec.LAST2_FRAME) + t.countRefs(spec.LAST3_FRAME) + t.countRefs(spec.GOLDEN_FRAME)
	bwd := t.countRefs(spec.BWDREF_FRAME) + t.countRefs(spec.ALTREF2_FRAME) + t.countRefs(spec.ALTREF_FRAME)
	return refCountCtx(fwd, bwd)
}
func (t *tileState) ctxUniCompRefP1() int {
	return refCountCtx(t.countRefs(spec.LAST2_FRAME), t.countRefs(spec.LAST3_FRAME)+t.countRefs(spec.GOLDEN_FRAME))
}

func isSamedirRefPair(r0, r1 int) bool { return (r0 >= spec.BWDREF_FRAME) == (r1 >= spec.BWDREF_FRAME) }

func (t *tileState) ctxCompMode() int {
	b := &t.b
	cb := func(r int) int { return b2i(checkBackward(r)) }
	switch {
	case b.availU && b.availL:
		switch {
		case b.aboveSingle && b.leftSingle:
			return cb(b.aboveRefFrame[0]) ^ cb(b.leftRefFrame[0])
		case b.aboveSingle:
			return 2 + b2i(checkBackward(b.aboveRefFrame[0]) || b.aboveIntra)
		case b.leftSingle:
			return 2 + b2i(checkBackward(b.leftRefFrame[0]) || b.leftIntra)
		}
		return 4
	case b.availU:
		if b.aboveSingle {
			return cb(b.aboveRefFrame[0])
		}
		return 3
	case b.availL:
		if b.leftSingle {
			return cb(b.leftRefFrame[0])
		}
		return 3
	}
	return 1
}

func (t *tileState) ctxCompRefType() int {
	b := &t.b
	above0, above1 := b.aboveRefFrame[0], b.aboveRefFrame[1]
	left0, left1 := b.leftRefFrame[0], b.leftRefFrame[1]
	aboveCompInter := b.availU && !b.aboveIntra && !b.aboveSingle
	leftCompInter := b.availL && !b.leftIntra && !b.leftSingle
	aboveUniComp := aboveCompInter && isSamedirRefPair(above0, above1)
	leftUniComp := leftCompInter && isSamedirRefPair(left0, left1)
	switch {
	case b.availU && !b.aboveIntra && b.availL && !b.leftIntra:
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
	case b.availU && b.availL:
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

func (t *tileState) readRefFrames() {
	b := &t.b
	fh := t.fh
	c := t.cdf
	switch {
	case b.skipMode:
		b.refFrame = [2]int{fh.SkipModeFrame[0], fh.SkipModeFrame[1]}
		return
	case t.segFeatureActive(spec.SEG_LVL_REF_FRAME):
		b.refFrame = [2]int{fh.FeatureData[b.segmentID][spec.SEG_LVL_REF_FRAME], spec.NONE}
		return
	case t.segFeatureActive(spec.SEG_LVL_SKIP) || t.segFeatureActive(spec.SEG_LVL_GLOBALMV):
		b.refFrame = [2]int{spec.LAST_FRAME, spec.NONE}
		return
	}
	compMode := spec.SINGLE_REFERENCE
	if fh.ReferenceSelect && min(b.bw4, b.bh4) >= 2 {
		compMode = t.sym(c.CompMode[t.ctxCompMode()][:])
	}
	if compMode == spec.COMPOUND_REFERENCE {
		if t.sym(c.CompRefType[t.ctxCompRefType()][:]) == spec.UNIDIR_COMP_REFERENCE {
			if t.sym(c.UniCompRef[t.ctxSingleRefP1()][0][:]) != 0 {
				b.refFrame = [2]int{spec.BWDREF_FRAME, spec.ALTREF_FRAME}
			} else if t.sym(c.UniCompRef[t.ctxUniCompRefP1()][1][:]) != 0 {
				if t.sym(c.UniCompRef[t.ctxCompRefP2()][2][:]) != 0 {
					b.refFrame = [2]int{spec.LAST_FRAME, spec.GOLDEN_FRAME}
				} else {
					b.refFrame = [2]int{spec.LAST_FRAME, spec.LAST3_FRAME}
				}
			} else {
				b.refFrame = [2]int{spec.LAST_FRAME, spec.LAST2_FRAME}
			}
			return
		}
		if t.sym(c.CompRef[t.ctxCompRef()][0][:]) == 0 {
			if t.sym(c.CompRef[t.ctxCompRefP1()][1][:]) != 0 {
				b.refFrame[0] = spec.LAST2_FRAME
			} else {
				b.refFrame[0] = spec.LAST_FRAME
			}
		} else {
			if t.sym(c.CompRef[t.ctxCompRefP2()][2][:]) != 0 {
				b.refFrame[0] = spec.GOLDEN_FRAME
			} else {
				b.refFrame[0] = spec.LAST3_FRAME
			}
		}
		if t.sym(c.CompBwdRef[t.ctxCompBwdref()][0][:]) == 0 {
			if t.sym(c.CompBwdRef[t.ctxCompBwdrefP1()][1][:]) != 0 {
				b.refFrame[1] = spec.ALTREF2_FRAME
			} else {
				b.refFrame[1] = spec.BWDREF_FRAME
			}
		} else {
			b.refFrame[1] = spec.ALTREF_FRAME
		}
		return
	}
	if t.sym(c.SingleRef[t.ctxSingleRefP1()][0][:]) != 0 {
		if t.sym(c.SingleRef[t.ctxCompBwdref()][1][:]) == 0 {
			if t.sym(c.SingleRef[t.ctxCompBwdrefP1()][5][:]) != 0 {
				b.refFrame[0] = spec.ALTREF2_FRAME
			} else {
				b.refFrame[0] = spec.BWDREF_FRAME
			}
		} else {
			b.refFrame[0] = spec.ALTREF_FRAME
		}
	} else {
		if t.sym(c.SingleRef[t.ctxCompRef()][2][:]) != 0 {
			if t.sym(c.SingleRef[t.ctxCompRefP2()][4][:]) != 0 {
				b.refFrame[0] = spec.GOLDEN_FRAME
			} else {
				b.refFrame[0] = spec.LAST3_FRAME
			}
		} else {
			if t.sym(c.SingleRef[t.ctxCompRefP1()][3][:]) != 0 {
				b.refFrame[0] = spec.LAST2_FRAME
			} else {
				b.refFrame[0] = spec.LAST_FRAME
			}
		}
	}
	b.refFrame[1] = spec.NONE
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

func (t *tileState) assignMv(isCompound bool) {
	b := &t.b
	n := 1 + b2i(isCompound)
	for i := 0; i < n; i++ {
		var compMode int
		if b.useIntrabc {
			compMode = spec.NEWMV
		} else {
			compMode = getMode(b.yMode, i)
		}
		switch {
		case b.useIntrabc:
			b.predMv[0] = b.refStackMv[0][0]
			if b.predMv[0][0] == 0 && b.predMv[0][1] == 0 {
				b.predMv[0] = b.refStackMv[1][0]
			}
			if b.predMv[0][0] == 0 && b.predMv[0][1] == 0 {
				sbSize4 := int(spec.Num_4x4_Blocks_High[t.sbSize()])
				if b.miRow-sbSize4 < t.miRowStart {
					b.predMv[0][0] = 0
					b.predMv[0][1] = int32(-(sbSize4*spec.MI_SIZE + spec.INTRABC_DELAY_PIXELS) * 8)
				} else {
					b.predMv[0][0] = int32(-(sbSize4 * spec.MI_SIZE * 8))
					b.predMv[0][1] = 0
				}
			}
		case compMode == spec.GLOBALMV:
			b.predMv[i] = b.globalMvs[i]
		default:
			pos := b.refMvIdx
			if compMode == spec.NEARESTMV {
				pos = 0
			}
			if compMode == spec.NEWMV && b.numMvFound <= 1 {
				pos = 0
			}
			b.predMv[i] = b.refStackMv[pos][i]
		}
		if compMode == spec.NEWMV {
			t.readMv(i)
		} else {
			b.mv[i] = b.predMv[i]
		}
	}
}

func (t *tileState) readMv(ref int) {
	b := &t.b
	var diff Mv
	ctx := 0
	if b.useIntrabc {
		ctx = spec.MV_INTRABC_CONTEXT
	}
	joint := t.sym(t.cdf.MvJoint[ctx][:])
	if joint == spec.MV_JOINT_HZVNZ || joint == spec.MV_JOINT_HNZVNZ {
		diff[0] = int32(t.readMvComponent(ctx, 0))
	}
	if joint == spec.MV_JOINT_HNZVZ || joint == spec.MV_JOINT_HNZVNZ {
		diff[1] = int32(t.readMvComponent(ctx, 1))
	}
	b.mv[ref][0] = b.predMv[ref][0] + diff[0]
	b.mv[ref][1] = b.predMv[ref][1] + diff[1]
}

func (t *tileState) readMvComponent(ctx, comp int) int {
	c := t.cdf
	fh := t.fh
	sign := t.sym(c.MvSign[ctx][comp][:])
	class := t.sym(c.MvClass[ctx][comp][:])
	var mag int
	if class == spec.MV_CLASS_0 {
		c0 := t.sym(c.MvClass0Bit[ctx][comp][:])
		fr := 3
		if fh.ForceIntegerMv == 0 {
			fr = t.sym(c.MvClass0Fr[ctx][comp][c0][:])
		}
		hp := 1
		if fh.AllowHighPrecisionMv {
			hp = t.sym(c.MvClass0Hp[ctx][comp][:])
		}
		mag = ((c0 << 3) | (fr << 1) | hp) + 1
	} else {
		d := 0
		for i := 0; i < class; i++ {
			d |= t.sym(c.MvBit[ctx][comp][i][:]) << uint(i)
		}
		mag = spec.CLASS0_SIZE << uint(class+2)
		fr := 3
		if fh.ForceIntegerMv == 0 {
			fr = t.sym(c.MvFr[ctx][comp][:])
		}
		hp := 1
		if fh.AllowHighPrecisionMv {
			hp = t.sym(c.MvHp[ctx][comp][:])
		}
		mag += ((d << 3) | (fr << 1) | hp) + 1
	}
	if sign != 0 {
		return -mag
	}
	return mag
}

func (t *tileState) isScaled(refFrame int) bool {
	fh := t.fh
	ref := &t.d.refs[fh.RefFrameIdx[refFrame-spec.LAST_FRAME]]
	xScale := ((ref.upscaledWidth << spec.REF_SCALE_SHIFT) + fh.FrameWidth/2) / fh.FrameWidth
	yScale := ((ref.frameHeight << spec.REF_SCALE_SHIFT) + fh.FrameHeight/2) / fh.FrameHeight
	noScale := 1 << spec.REF_SCALE_SHIFT
	return xScale != noScale || yScale != noScale
}

func (t *tileState) readMotionMode(isCompound bool) {
	b := &t.b
	fh := t.fh
	b.motionMode = spec.SIMPLE
	if b.skipMode || !fh.IsMotionModeSwitchable {
		return
	}
	if min(blockWidth(b.miSize), blockHeight(b.miSize)) < 8 {
		return
	}
	if fh.ForceIntegerMv == 0 && (b.yMode == spec.GLOBALMV || b.yMode == spec.GLOBAL_GLOBALMV) {
		if fh.GmType[b.refFrame[0]] > spec.TRANSLATION {
			return
		}
	}
	if isCompound || b.refFrame[1] == spec.INTRA_FRAME || !t.hasOverlappableCandidates() {
		return
	}
	t.findWarpSamples()
	if fh.ForceIntegerMv != 0 || b.numSamples == 0 || !fh.AllowWarpedMotion || t.isScaled(b.refFrame[0]) {
		if t.sym(t.cdf.UseObmc[b.miSize][:]) != 0 {
			b.motionMode = spec.OBMC
		}
	} else {
		b.motionMode = t.sym(t.cdf.MotionMode[b.miSize][:])
	}
}

func (t *tileState) readInterintraMode(isCompound bool) {
	b := &t.b
	if !b.skipMode && t.seq.EnableInterintraCompound && !isCompound &&
		b.miSize >= spec.BLOCK_8X8 && b.miSize <= spec.BLOCK_32X32 {
		ctx := int(spec.Size_Group[b.miSize]) - 1
		b.interintra = t.sym(t.cdf.InterIntra[ctx][:]) != 0
		if b.interintra {
			b.interintraMode = t.sym(t.cdf.InterIntraMode[ctx][:])
			b.refFrame[1] = spec.INTRA_FRAME
			b.angleDeltaY, b.angleDeltaUV = 0, 0
			b.useFilterIntra = false
			b.wedgeInterintra = t.sym(t.cdf.WedgeInterIntra[b.miSize][:]) != 0
			if b.wedgeInterintra {
				b.wedgeIndex = t.sym(t.cdf.WedgeIndex[b.miSize][:])
				b.wedgeSign = 0
			}
		}
	} else {
		b.interintra = false
	}
}

func (t *tileState) readCompoundType(isCompound bool) {
	b := &t.b
	fh := t.fh
	seq := t.seq
	b.compGroupIdx = 0
	b.compoundIdx = 1
	if b.skipMode {
		b.compoundType = spec.COMPOUND_AVERAGE
		return
	}
	if !isCompound {
		switch {
		case b.interintra && b.wedgeInterintra:
			b.compoundType = spec.COMPOUND_WEDGE
		case b.interintra:
			b.compoundType = spec.COMPOUND_INTRA
		default:
			b.compoundType = spec.COMPOUND_AVERAGE
		}
		return
	}
	n := int(spec.Wedge_Bits[b.miSize])
	if seq.EnableMaskedCompound {
		ctx := 0
		if b.availU {
			if !b.aboveSingle {
				ctx += int(t.fmi.At(b.miRow-1, b.miCol).CompGroupIdx)
			} else if b.aboveRefFrame[0] == spec.ALTREF_FRAME {
				ctx += 3
			}
		}
		if b.availL {
			if !b.leftSingle {
				ctx += int(t.fmi.At(b.miRow, b.miCol-1).CompGroupIdx)
			} else if b.leftRefFrame[0] == spec.ALTREF_FRAME {
				ctx += 3
			}
		}
		b.compGroupIdx = t.sym(t.cdf.CompGroupIdx[min(5, ctx)][:])
	}
	if b.compGroupIdx == 0 {
		if seq.EnableJntComp {
			fwd := abs(t.d.getRelativeDist(fh.OrderHints[b.refFrame[0]], fh.OrderHint))
			bck := abs(t.d.getRelativeDist(fh.OrderHints[b.refFrame[1]], fh.OrderHint))
			ctx := 0
			if fwd == bck {
				ctx = 3
			}
			if b.availU {
				if !b.aboveSingle {
					ctx += int(t.fmi.At(b.miRow-1, b.miCol).CompoundIdx)
				} else if b.aboveRefFrame[0] == spec.ALTREF_FRAME {
					ctx++
				}
			}
			if b.availL {
				if !b.leftSingle {
					ctx += int(t.fmi.At(b.miRow, b.miCol-1).CompoundIdx)
				} else if b.leftRefFrame[0] == spec.ALTREF_FRAME {
					ctx++
				}
			}
			b.compoundIdx = t.sym(t.cdf.CompoundIdx[ctx][:])
			if b.compoundIdx != 0 {
				b.compoundType = spec.COMPOUND_AVERAGE
			} else {
				b.compoundType = spec.COMPOUND_DISTANCE
			}
		} else {
			b.compoundType = spec.COMPOUND_AVERAGE
		}
	} else if n == 0 {
		b.compoundType = spec.COMPOUND_DIFFWTD
	} else {
		b.compoundType = t.sym(t.cdf.CompoundType[b.miSize][:])
	}
	switch b.compoundType {
	case spec.COMPOUND_WEDGE:
		b.wedgeIndex = t.sym(t.cdf.WedgeIndex[b.miSize][:])
		b.wedgeSign = t.lit(1)
	case spec.COMPOUND_DIFFWTD:
		b.maskType = t.lit(1)
	}
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
