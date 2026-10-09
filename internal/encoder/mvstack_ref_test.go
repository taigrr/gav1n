package encoder

// Reference (pre-optimization) find_mv_stack kept for equivalence tests.

import "github.com/taigrr/gav1n/internal/spec"

// refMvSearch is the per-call state of find_mv_stack.
type refMvSearch struct {
	f                  *mvPredFrame
	b                  *mvStack
	miRow, miCol, miSz int
	refFrame           [2]int
	isCompound         bool
	foundMatch         bool
	closeMatches       int
	totalMatches       int
	refIdCount         [2]int
	refDiffCount       [2]int
	refIdMvs           [2][2]mv
	refDiffMvs         [2][2]mv
}

func (f *mvPredFrame) refGmType(ref int) int {
	if f.gm == nil || ref <= spec.INTRA_FRAME {
		return spec.IDENTITY
	}
	return f.gm.typ[ref]
}

func (f *mvPredFrame) refWritten(r, c int) bool { return f.grid.at(r, c).refFrame[0] != refNone }

func (f *mvPredFrame) refLowerPrec(m *mv) { refLowerMvPrecision(m, f.allowHP, f.forceIntegerMv) }

// lowerMvPrecision implements 7.10.2.10.
func refLowerMvPrecision(m *mv, allowHP, forceInt bool) {
	if allowHP {
		return
	}
	for i := 0; i < 2; i++ {
		if forceInt {
			aInt := (mvAbs(int(m[i])) + 3) >> 3
			if m[i] > 0 {
				m[i] = int32(aInt << 3)
			} else {
				m[i] = int32(-(aInt << 3))
			}
		} else if m[i]&1 != 0 {
			if m[i] > 0 {
				m[i]--
			} else {
				m[i]++
			}
		}
	}
}

// setupGlobalMv implements 7.10.2.1.
func (f *mvPredFrame) refSetupGlobalMv(ref, miRow, miCol, miSize int) mv {
	var out mv
	typ := f.refGmType(ref)
	if ref > spec.INTRA_FRAME && typ != spec.IDENTITY {
		gm := &f.gm.params[ref]
		if typ == spec.TRANSLATION {
			out[0] = int32(gm[0] >> (spec.WARPEDMODEL_PREC_BITS - 3))
			out[1] = int32(gm[1] >> (spec.WARPEDMODEL_PREC_BITS - 3))
		} else {
			x := miCol*4 + blockWidth(miSize)/2 - 1
			y := miRow*4 + blockHeight(miSize)/2 - 1
			xc := (gm[2]-(1<<spec.WARPEDMODEL_PREC_BITS))*x + gm[3]*y + gm[0]
			yc := gm[4]*x + (gm[5]-(1<<spec.WARPEDMODEL_PREC_BITS))*y + gm[1]
			if f.allowHP {
				out[0] = int32(mvRound2Signed(yc, spec.WARPEDMODEL_PREC_BITS-3))
				out[1] = int32(mvRound2Signed(xc, spec.WARPEDMODEL_PREC_BITS-3))
			} else {
				out[0] = int32(mvRound2Signed(yc, spec.WARPEDMODEL_PREC_BITS-2) * 2)
				out[1] = int32(mvRound2Signed(xc, spec.WARPEDMODEL_PREC_BITS-2) * 2)
			}
		}
	}
	f.refLowerPrec(&out)
	return out
}

// findMvStack implements 7.10.2. isCompound = refFrame[1] > INTRA_FRAME.
func (f *mvPredFrame) refFindMvStack(miRow, miCol, miSize int, refFrame [2]int, out *mvStack) {
	*out = mvStack{}
	s := &refMvSearch{f: f, b: out, miRow: miRow, miCol: miCol, miSz: miSize, refFrame: refFrame,
		isCompound: refFrame[1] > spec.INTRA_FRAME}
	b := out
	bw4 := int(spec.Num_4x4_Blocks_Wide[miSize])
	bh4 := int(spec.Num_4x4_Blocks_High[miSize])
	b.globalMvs[0] = f.refSetupGlobalMv(refFrame[0], miRow, miCol, miSize)
	if s.isCompound {
		b.globalMvs[1] = f.refSetupGlobalMv(refFrame[1], miRow, miCol, miSize)
	}
	s.scanRow(-1)
	foundAbove := s.foundMatch
	s.foundMatch = false
	s.scanCol(-1)
	foundLeft := s.foundMatch
	s.foundMatch = false
	if max(bw4, bh4) <= 16 {
		s.scanPoint(-1, bw4)
	}
	if s.foundMatch {
		foundAbove = true
	}
	s.closeMatches = b2i(foundAbove) + b2i(foundLeft)
	numNearest := b.numMvFound
	numNew := b.newMvCount
	for idx := 0; idx < numNearest; idx++ {
		b.weightStack[idx] += spec.REF_CAT_LEVEL
	}
	b.zeroMvContext = 0
	if f.useRefFrameMvs {
		s.temporalScan()
	}
	s.scanPoint(-1, -1)
	if s.foundMatch {
		foundAbove = true
	}
	s.foundMatch = false
	s.scanRow(-3)
	if s.foundMatch {
		foundAbove = true
	}
	s.foundMatch = false
	s.scanCol(-3)
	if s.foundMatch {
		foundLeft = true
	}
	s.foundMatch = false
	if bh4 > 1 {
		s.scanRow(-5)
	}
	if s.foundMatch {
		foundAbove = true
	}
	s.foundMatch = false
	if bw4 > 1 {
		s.scanCol(-5)
	}
	if s.foundMatch {
		foundLeft = true
	}
	s.totalMatches = b2i(foundAbove) + b2i(foundLeft)
	s.sort(0, numNearest)
	s.sort(numNearest, b.numMvFound)
	if b.numMvFound < 2 {
		s.extraSearch()
	}
	s.contextAndClamping(numNew)
}

// scanRow implements 7.10.2.2.
func (s *refMvSearch) scanRow(deltaRow int) {
	bw4 := int(spec.Num_4x4_Blocks_Wide[s.miSz])
	end4 := min(bw4, s.f.miCols-s.miCol, 16)
	deltaCol := 0
	useStep16 := bw4 >= 16
	if mvAbs(deltaRow) > 1 {
		deltaRow += s.miRow & 1
		deltaCol = 1 - (s.miCol & 1)
	}
	for i := 0; i < end4; {
		r, c := s.miRow+deltaRow, s.miCol+deltaCol+i
		if !s.f.grid.inside(r, c) {
			break
		}
		l := min(bw4, int(spec.Num_4x4_Blocks_Wide[s.f.grid.at(r, c).miSize]))
		if mvAbs(deltaRow) > 1 {
			l = max(2, l)
		}
		if useStep16 {
			l = max(4, l)
		}
		s.addRefMvCandidate(r, c, l*2)
		i += l
	}
}

// scanCol implements 7.10.2.3.
func (s *refMvSearch) scanCol(deltaCol int) {
	bh4 := int(spec.Num_4x4_Blocks_High[s.miSz])
	end4 := min(bh4, s.f.miRows-s.miRow, 16)
	deltaRow := 0
	useStep16 := bh4 >= 16
	if mvAbs(deltaCol) > 1 {
		deltaRow = 1 - (s.miRow & 1)
		deltaCol += s.miCol & 1
	}
	for i := 0; i < end4; {
		r, c := s.miRow+deltaRow+i, s.miCol+deltaCol
		if !s.f.grid.inside(r, c) {
			break
		}
		l := min(bh4, int(spec.Num_4x4_Blocks_High[s.f.grid.at(r, c).miSize]))
		if mvAbs(deltaCol) > 1 {
			l = max(2, l)
		}
		if useStep16 {
			l = max(4, l)
		}
		s.addRefMvCandidate(r, c, l*2)
		i += l
	}
}

// scanPoint implements 7.10.2.4.
func (s *refMvSearch) scanPoint(deltaRow, deltaCol int) {
	r, c := s.miRow+deltaRow, s.miCol+deltaCol
	if s.f.grid.inside(r, c) && s.f.refWritten(r, c) {
		s.addRefMvCandidate(r, c, 4)
	}
}

// temporalScan implements 7.10.2.5.
func (s *refMvSearch) temporalScan() {
	bw4 := int(spec.Num_4x4_Blocks_Wide[s.miSz])
	bh4 := int(spec.Num_4x4_Blocks_High[s.miSz])
	stepW4, stepH4 := 2, 2
	if bw4 >= 16 {
		stepW4 = 4
	}
	if bh4 >= 16 {
		stepH4 = 4
	}
	for dr := 0; dr < min(bh4, 16); dr += stepH4 {
		for dc := 0; dc < min(bw4, 16); dc += stepW4 {
			s.addTplRefMv(dr, dc)
		}
	}
	if bh4 >= 2 && bh4 < 16 && bw4 >= 2 && bw4 < 16 {
		pos := [3][2]int{{bh4, -2}, {bh4, bw4}, {bh4 - 2, bw4}}
		for _, p := range pos {
			row := (s.miRow & 15) + p[0]
			col := (s.miCol & 15) + p[1]
			if row >= 0 && row < 16 && col >= 0 && col < 16 {
				s.addTplRefMv(p[0], p[1])
			}
		}
	}
}

func refFarFrom(a, g mv) bool {
	return mvAbs(int(a[0]-g[0])) >= 16 || mvAbs(int(a[1]-g[1])) >= 16
}

// addTplRefMv implements 7.10.2.6.
func (s *refMvSearch) addTplRefMv(deltaRow, deltaCol int) {
	b := s.b
	r := (s.miRow + deltaRow) | 1
	c := (s.miCol + deltaCol) | 1
	if !s.f.grid.inside(r, c) {
		return
	}
	x8, y8 := c>>1, r>>1
	mf := s.f.mf
	zero := deltaRow == 0 && deltaCol == 0
	if zero {
		b.zeroMvContext = 1
	}
	if x8 >= mf.w8 || y8 >= mf.h8 {
		return
	}
	cand0, ok := mf.at(s.refFrame[0], y8, x8)
	if !ok {
		return
	}
	s.f.refLowerPrec(&cand0)
	if !s.isCompound {
		if zero {
			b.zeroMvContext = b2i(refFarFrom(cand0, b.globalMvs[0]))
		}
		idx := 0
		for ; idx < b.numMvFound; idx++ {
			if cand0 == b.refStackMv[idx][0] {
				break
			}
		}
		if idx < b.numMvFound {
			b.weightStack[idx] += 2
		} else if b.numMvFound < spec.MAX_REF_MV_STACK_SIZE {
			b.refStackMv[b.numMvFound][0] = cand0
			b.weightStack[b.numMvFound] = 2
			b.numMvFound++
		}
		return
	}
	cand1, _ := mf.at(s.refFrame[1], y8, x8)
	s.f.refLowerPrec(&cand1)
	if zero {
		b.zeroMvContext = b2i(refFarFrom(cand0, b.globalMvs[0]) || refFarFrom(cand1, b.globalMvs[1]))
	}
	idx := 0
	for ; idx < b.numMvFound; idx++ {
		if cand0 == b.refStackMv[idx][0] && cand1 == b.refStackMv[idx][1] {
			break
		}
	}
	if idx < b.numMvFound {
		b.weightStack[idx] += 2
	} else if b.numMvFound < spec.MAX_REF_MV_STACK_SIZE {
		b.refStackMv[b.numMvFound] = [2]mv{cand0, cand1}
		b.weightStack[b.numMvFound] = 2
		b.numMvFound++
	}
}

// addRefMvCandidate implements 7.10.2.7.
func (s *refMvSearch) addRefMvCandidate(r, c, weight int) {
	mi := s.f.grid.at(r, c)
	if !mi.isInter {
		return
	}
	if !s.isCompound {
		for candList := 0; candList < 2; candList++ {
			if int(mi.refFrame[candList]) == s.refFrame[0] {
				s.searchStack(mi, candList, weight)
			}
		}
		return
	}
	if int(mi.refFrame[0]) == s.refFrame[0] && int(mi.refFrame[1]) == s.refFrame[1] {
		s.compoundSearchStack(mi, weight)
	}
}

func refHasNewmv(mode int) bool {
	return mode == spec.NEWMV || mode == spec.NEW_NEWMV || mode == spec.NEAR_NEWMV ||
		mode == spec.NEW_NEARMV || mode == spec.NEAREST_NEWMV || mode == spec.NEW_NEARESTMV
}

// searchStack implements 7.10.2.8.
func (s *refMvSearch) searchStack(mi *miInfo, candList, weight int) {
	b := s.b
	candMode := int(mi.yMode)
	candSize := int(mi.miSize)
	large := min(blockWidth(candSize), blockHeight(candSize)) >= 8
	var candMv mv
	if (candMode == spec.GLOBALMV || candMode == spec.GLOBAL_GLOBALMV) &&
		s.f.refGmType(s.refFrame[0]) > spec.TRANSLATION && large {
		candMv = b.globalMvs[0]
	} else {
		candMv = mi.mv[candList]
	}
	s.f.refLowerPrec(&candMv)
	if refHasNewmv(candMode) {
		b.newMvCount++
	}
	s.foundMatch = true
	for idx := 0; idx < b.numMvFound; idx++ {
		if b.refStackMv[idx][0] == candMv {
			b.weightStack[idx] += weight
			return
		}
	}
	if b.numMvFound < spec.MAX_REF_MV_STACK_SIZE {
		b.refStackMv[b.numMvFound][0] = candMv
		b.weightStack[b.numMvFound] = weight
		b.numMvFound++
	}
}

// compoundSearchStack implements 7.10.2.9.
func (s *refMvSearch) compoundSearchStack(mi *miInfo, weight int) {
	b := s.b
	candMvs := mi.mv
	candMode := int(mi.yMode)
	if candMode == spec.GLOBAL_GLOBALMV {
		for l := 0; l < 2; l++ {
			if s.f.refGmType(s.refFrame[l]) > spec.TRANSLATION {
				candMvs[l] = b.globalMvs[l]
			}
		}
	}
	s.f.refLowerPrec(&candMvs[0])
	s.f.refLowerPrec(&candMvs[1])
	s.foundMatch = true
	found := false
	for idx := 0; idx < b.numMvFound; idx++ {
		if b.refStackMv[idx] == candMvs {
			b.weightStack[idx] += weight
			found = true
			break
		}
	}
	if !found && b.numMvFound < spec.MAX_REF_MV_STACK_SIZE {
		b.refStackMv[b.numMvFound] = candMvs
		b.weightStack[b.numMvFound] = weight
		b.numMvFound++
	}
	if refHasNewmv(candMode) {
		b.newMvCount++
	}
}

// sort implements the stable bubble sort of 7.10.2.11.
func (s *refMvSearch) sort(start, end int) {
	b := s.b
	for end > start {
		newEnd := start
		for idx := start + 1; idx < end; idx++ {
			if b.weightStack[idx-1] < b.weightStack[idx] {
				b.weightStack[idx-1], b.weightStack[idx] = b.weightStack[idx], b.weightStack[idx-1]
				b.refStackMv[idx-1][0], b.refStackMv[idx][0] = b.refStackMv[idx][0], b.refStackMv[idx-1][0]
				if s.isCompound {
					b.refStackMv[idx-1][1], b.refStackMv[idx][1] = b.refStackMv[idx][1], b.refStackMv[idx-1][1]
				}
				newEnd = idx
			}
		}
		end = newEnd
	}
}

// extraSearch implements 7.10.2.12.
func (s *refMvSearch) extraSearch() {
	b := s.b
	g := s.f.grid
	s.refIdCount = [2]int{}
	s.refDiffCount = [2]int{}
	w4 := min(16, int(spec.Num_4x4_Blocks_Wide[s.miSz]), s.f.miCols-s.miCol)
	h4 := min(16, int(spec.Num_4x4_Blocks_High[s.miSz]), s.f.miRows-s.miRow)
	num4x4 := min(w4, h4)
	for pass := 0; pass < 2; pass++ {
		idx := 0
		for idx < num4x4 && b.numMvFound < 2 {
			r, c := s.miRow-1, s.miCol+idx
			if pass == 1 {
				r, c = s.miRow+idx, s.miCol-1
			}
			if !g.inside(r, c) {
				break
			}
			s.addExtraMvCandidate(r, c)
			sz := g.at(r, c).miSize
			if pass == 0 {
				idx += int(spec.Num_4x4_Blocks_Wide[sz])
			} else {
				idx += int(spec.Num_4x4_Blocks_High[sz])
			}
		}
	}
	if s.isCompound {
		var combined [2][2]mv
		for list := 0; list < 2; list++ {
			n := 0
			for idx := 0; idx < s.refIdCount[list]; idx++ {
				combined[n][list] = s.refIdMvs[list][idx]
				n++
			}
			for idx := 0; idx < s.refDiffCount[list] && n < 2; idx++ {
				combined[n][list] = s.refDiffMvs[list][idx]
				n++
			}
			for ; n < 2; n++ {
				combined[n][list] = b.globalMvs[list]
			}
		}
		if b.numMvFound == 1 {
			if combined[0] == b.refStackMv[0] {
				b.refStackMv[1] = combined[1]
			} else {
				b.refStackMv[1] = combined[0]
			}
			b.weightStack[1] = 2
			b.numMvFound++
		} else {
			for idx := 0; idx < 2; idx++ {
				b.refStackMv[b.numMvFound] = combined[idx]
				b.weightStack[b.numMvFound] = 2
				b.numMvFound++
			}
		}
		return
	}
	for idx := b.numMvFound; idx < 2; idx++ {
		b.refStackMv[idx][0] = b.globalMvs[0]
	}
}

// addExtraMvCandidate implements 7.10.2.13.
func (s *refMvSearch) addExtraMvCandidate(r, c int) {
	b := s.b
	mi := s.f.grid.at(r, c)
	bias := &s.f.refFrameSignBias
	if s.isCompound {
		for candList := 0; candList < 2; candList++ {
			candRef := int(mi.refFrame[candList])
			if candRef <= spec.INTRA_FRAME {
				continue
			}
			for list := 0; list < 2; list++ {
				candMv := mi.mv[candList]
				if candRef == s.refFrame[list] && s.refIdCount[list] < 2 {
					s.refIdMvs[list][s.refIdCount[list]] = candMv
					s.refIdCount[list]++
				} else if s.refDiffCount[list] < 2 {
					if bias[candRef] != bias[s.refFrame[list]] {
						candMv[0] *= -1
						candMv[1] *= -1
					}
					s.refDiffMvs[list][s.refDiffCount[list]] = candMv
					s.refDiffCount[list]++
				}
			}
		}
		return
	}
	for candList := 0; candList < 2; candList++ {
		candRef := int(mi.refFrame[candList])
		if candRef <= spec.INTRA_FRAME {
			continue
		}
		candMv := mi.mv[candList]
		if bias[candRef] != bias[s.refFrame[0]] {
			candMv[0] *= -1
			candMv[1] *= -1
		}
		idx := 0
		for ; idx < b.numMvFound; idx++ {
			if candMv == b.refStackMv[idx][0] {
				break
			}
		}
		if idx == b.numMvFound {
			b.refStackMv[idx][0] = candMv
			b.weightStack[idx] = 2
			b.numMvFound++
		}
	}
}

// contextAndClamping implements 7.10.2.14.
func (s *refMvSearch) contextAndClamping(numNew int) {
	b := s.b
	bw, bh := blockWidth(s.miSz), blockHeight(s.miSz)
	bw4, bh4 := bw/4, bh/4
	for idx := 0; idx < b.numMvFound; idx++ {
		z := 0
		if idx+1 < b.numMvFound {
			if b.weightStack[idx] >= spec.REF_CAT_LEVEL {
				if b.weightStack[idx+1] < spec.REF_CAT_LEVEL {
					z = 1
				}
			} else {
				z = 2
			}
		}
		b.drlCtxStack[idx] = z
	}
	numLists := 1 + b2i(s.isCompound)
	toTop := -(s.miRow * 32)
	toBottom := (s.f.miRows - bh4 - s.miRow) * 32
	toLeft := -(s.miCol * 32)
	toRight := (s.f.miCols - bw4 - s.miCol) * 32
	borderR := spec.MV_BORDER + bh*8
	borderC := spec.MV_BORDER + bw*8
	for list := 0; list < numLists; list++ {
		for idx := 0; idx < b.numMvFound; idx++ {
			m := &b.refStackMv[idx][list]
			m[0] = int32(mvClip3(toTop-borderR, toBottom+borderR, int(m[0])))
			m[1] = int32(mvClip3(toLeft-borderC, toRight+borderC, int(m[1])))
		}
	}
	switch s.closeMatches {
	case 0:
		b.newMvContext = min(s.totalMatches, 1)
		b.refMvContext = s.totalMatches
	case 1:
		b.newMvContext = 3 - min(numNew, 1)
		b.refMvContext = 2 + s.totalMatches
	default:
		b.newMvContext = 5 - min(numNew, 1)
		b.refMvContext = 5
	}
}
