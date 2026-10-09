package encoder

import "github.com/taigrr/gav1n/internal/spec"

// gmParams holds per-reference global motion (spec GmType / gm_params).
// The zero value is not identity for params; use identityGm.
type gmParams struct {
	typ    [spec.TOTAL_REFS_PER_FRAME]int
	params [spec.TOTAL_REFS_PER_FRAME][6]int
}

// identityGm returns gm params with every ref IDENTITY (spec defaults).
func identityGm() *gmParams {
	g := &gmParams{}
	for r := range g.params {
		g.typ[r] = spec.IDENTITY
		g.params[r] = [6]int{0, 0, 1 << spec.WARPEDMODEL_PREC_BITS, 0, 0, 1 << spec.WARPEDMODEL_PREC_BITS}
	}
	return g
}

// mvPredFrame holds the frame-level inputs of MV prediction (7.9, 7.10).
type mvPredFrame struct {
	grid                    *modeGrid
	miRows, miCols          int
	allowHP, forceIntegerMv bool
	gm                      *gmParams // nil means all IDENTITY
	refFrameSignBias        [spec.TOTAL_REFS_PER_FRAME]int
	useRefFrameMvs          bool
	mf                      *motionField // set by motionFieldEstimation; required if useRefFrameMvs
	orderHint               int
	orderHintBits           int
	enableOrderHint         bool
	refOrderHint            [spec.TOTAL_REFS_PER_FRAME]int // OrderHints[refFrame] of the current frame

	// scratch backs findMvStack, so one mvPredFrame must not be used by
	// concurrent goroutines (copy it per worker).
	scratch mvNeighbours
}

// mvStack is the output of find_mv_stack.
type mvStack struct {
	numMvFound, newMvCount int
	refStackMv             [spec.MAX_REF_MV_STACK_SIZE + 1][2]mv
	weightStack            [spec.MAX_REF_MV_STACK_SIZE + 1]int
	globalMvs              [2]mv
	newMvContext           int
	refMvContext           int
	zeroMvContext          int
	drlCtxStack            [spec.MAX_REF_MV_STACK_SIZE + 1]int
}

// mvCand is a compacted inter neighbour visited by the spatial scans of
// find_mv_stack (only inter blocks are kept; intra/unwritten ones never
// contribute to the stacks or set foundMatch).
type mvCand struct {
	mv     [2]mv
	ref    [2]int8
	mode   uint8
	large  bool  // Min(Block_Width, Block_Height) >= 8 of the candidate
	weight uint8 // 2*len (row/col scans) or 4 (point scans)
	scan   uint8 // scan index, see scan* constants
}

// mvExtraCand is a neighbour visited by the extra search (7.10.2.12).
type mvExtraCand struct {
	mv  [2]mv
	ref [2]int8
}

// Scan indices in spec order.
const (
	scanRow1 = iota
	scanCol1
	scanTopRight
	scanTopLeft
	scanRow3
	scanCol3
	scanRow5
	scanCol5
)

const (
	scanAboveMask = 1<<scanRow1 | 1<<scanTopRight | 1<<scanTopLeft | 1<<scanRow3 | 1<<scanRow5
	scanLeftMask  = 1<<scanCol1 | 1<<scanCol3 | 1<<scanCol5
)

// mvNeighbours caches the reference-independent part of find_mv_stack for
// one block: the spatial scan positions/weights and the extra-search
// neighbours. Fill it with scanNeighbours, then call findMvStackFrom once
// per refFrame pair. It must be rebuilt whenever the grid around the
// block changes.
type mvNeighbours struct {
	miRow, miCol, miSize int
	n, nNearest          int
	cands                [80]mvCand
	extraDone            bool
	tplDone              bool
	tplZeroInside        bool
	nTpl                 int
	tpl                  [72]tplSample
	nExtra               [2]int
	extra                [2][16]mvExtraCand
}

// scanNeighbours collects the spatial scan of 7.10.2.2-7.10.2.4 for the
// block at (miRow, miCol, miSize).
func (f *mvPredFrame) scanNeighbours(miRow, miCol, miSize int, nb *mvNeighbours) {
	nb.miRow, nb.miCol, nb.miSize = miRow, miCol, miSize
	nb.n = 0
	nb.extraDone = false
	nb.tplDone = false
	bw4 := int(spec.Num_4x4_Blocks_Wide[miSize])
	bh4 := int(spec.Num_4x4_Blocks_High[miSize])
	f.nbRow(nb, -1, scanRow1)
	f.nbCol(nb, -1, scanCol1)
	if max(bw4, bh4) <= 16 {
		f.nbPoint(nb, -1, bw4, scanTopRight)
	}
	nb.nNearest = nb.n
	f.nbPoint(nb, -1, -1, scanTopLeft)
	f.nbRow(nb, -3, scanRow3)
	f.nbCol(nb, -3, scanCol3)
	if bh4 > 1 {
		f.nbRow(nb, -5, scanRow5)
	}
	if bw4 > 1 {
		f.nbCol(nb, -5, scanCol5)
	}
}

func (nb *mvNeighbours) push(mi *miInfo, weight int, scan uint8) {
	if !mi.isInter {
		return
	}
	sz := int(mi.miSize)
	nb.cands[nb.n] = mvCand{
		mv:     mi.mv,
		ref:    mi.refFrame,
		mode:   mi.yMode,
		large:  spec.Num_4x4_Blocks_Wide[sz] >= 2 && spec.Num_4x4_Blocks_High[sz] >= 2,
		weight: uint8(weight),
		scan:   scan,
	}
	nb.n++
}

func (f *mvPredFrame) nbRow(nb *mvNeighbours, deltaRow int, scan uint8) {
	g := f.grid
	bw4 := int(spec.Num_4x4_Blocks_Wide[nb.miSize])
	end4 := min(bw4, f.miCols-nb.miCol, 16)
	deltaCol := 0
	far := deltaRow < -1
	if far {
		deltaRow += nb.miRow & 1
		deltaCol = 1 - (nb.miCol & 1)
	}
	r := nb.miRow + deltaRow
	if r < g.tileRow0 || r >= g.tileRow1 {
		return
	}
	minL := 1
	if far {
		minL = 2
	}
	if bw4 >= 16 {
		minL = 4
	}
	row := g.mi[r*g.stride : r*g.stride+g.tileCol1]
	c := nb.miCol + deltaCol
	if c < g.tileCol0 {
		return
	}
	for i := 0; i < end4; {
		if c+i >= g.tileCol1 {
			break
		}
		mi := &row[c+i]
		l := max(min(bw4, int(spec.Num_4x4_Blocks_Wide[mi.miSize])), minL)
		nb.push(mi, l*2, scan)
		i += l
	}
}

func (f *mvPredFrame) nbCol(nb *mvNeighbours, deltaCol int, scan uint8) {
	g := f.grid
	bh4 := int(spec.Num_4x4_Blocks_High[nb.miSize])
	end4 := min(bh4, f.miRows-nb.miRow, 16)
	deltaRow := 0
	far := deltaCol < -1
	if far {
		deltaRow = 1 - (nb.miRow & 1)
		deltaCol += nb.miCol & 1
	}
	c := nb.miCol + deltaCol
	if c < g.tileCol0 || c >= g.tileCol1 {
		return
	}
	minL := 1
	if far {
		minL = 2
	}
	if bh4 >= 16 {
		minL = 4
	}
	r := nb.miRow + deltaRow
	if r < g.tileRow0 {
		return
	}
	for i := 0; i < end4; {
		if r+i >= g.tileRow1 {
			break
		}
		mi := &g.mi[(r+i)*g.stride+c]
		l := max(min(bh4, int(spec.Num_4x4_Blocks_High[mi.miSize])), minL)
		nb.push(mi, l*2, scan)
		i += l
	}
}

func (f *mvPredFrame) nbPoint(nb *mvNeighbours, deltaRow, deltaCol int, scan uint8) {
	r, c := nb.miRow+deltaRow, nb.miCol+deltaCol
	if f.grid.inside(r, c) {
		if mi := f.grid.at(r, c); mi.refFrame[0] != refNone {
			nb.push(mi, 4, scan)
		}
	}
}

// scanExtra collects the neighbours of the extra search (7.10.2.12).
func (f *mvPredFrame) scanExtra(nb *mvNeighbours) {
	nb.extraDone = true
	g := f.grid
	w4 := min(16, int(spec.Num_4x4_Blocks_Wide[nb.miSize]), f.miCols-nb.miCol)
	h4 := min(16, int(spec.Num_4x4_Blocks_High[nb.miSize]), f.miRows-nb.miRow)
	num4x4 := min(w4, h4)
	for pass := 0; pass < 2; pass++ {
		n := 0
		for idx := 0; idx < num4x4; {
			r, c := nb.miRow-1, nb.miCol+idx
			if pass == 1 {
				r, c = nb.miRow+idx, nb.miCol-1
			}
			if !g.inside(r, c) {
				break
			}
			mi := g.at(r, c)
			nb.extra[pass][n] = mvExtraCand{mv: mi.mv, ref: mi.refFrame}
			n++
			if pass == 0 {
				idx += int(spec.Num_4x4_Blocks_Wide[mi.miSize])
			} else {
				idx += int(spec.Num_4x4_Blocks_High[mi.miSize])
			}
		}
		nb.nExtra[pass] = n
	}
}

// findMvStack implements 7.10.2. isCompound = refFrame[1] > INTRA_FRAME.
// Only the entries the spec defines are written: refStackMv[0..max(n,2)),
// weightStack/drlCtxStack[0..n); later entries keep stale values.
func (f *mvPredFrame) findMvStack(miRow, miCol, miSize int, refFrame [2]int, out *mvStack) {
	nb := &f.scratch
	f.scanNeighbours(miRow, miCol, miSize, nb)
	f.findMvStackFrom(nb, refFrame, out)
}

// findMvStackFrom is findMvStack using a neighbour scan from scanNeighbours.
func (f *mvPredFrame) findMvStackFrom(nb *mvNeighbours, refFrame [2]int, out *mvStack) {
	b := out
	miRow, miCol, miSize := nb.miRow, nb.miCol, nb.miSize
	isCompound := refFrame[1] > spec.INTRA_FRAME
	b.numMvFound = 0
	b.newMvCount = 0
	b.zeroMvContext = 0
	b.globalMvs[0] = f.setupGlobalMv(refFrame[0], miRow, miCol, miSize)
	if isCompound {
		b.globalMvs[1] = f.setupGlobalMv(refFrame[1], miRow, miCol, miSize)
	} else {
		b.globalMvs[1] = mv{}
	}
	var found uint
	numNearest, numNew := 0, 0
	if isCompound {
		r0, r1 := int8(refFrame[0]), int8(refFrame[1])
		gmBig := [2]bool{f.gmType(refFrame[0]) > spec.TRANSLATION, f.gmType(refFrame[1]) > spec.TRANSLATION}
		for i := 0; i < nb.n; i++ {
			if i == nb.nNearest {
				numNearest, numNew = f.nearestDone(b)
				if f.useRefFrameMvs {
					f.temporalScan(b, nb, refFrame, true)
				}
			}
			c := &nb.cands[i]
			if c.ref[0] != r0 || c.ref[1] != r1 {
				continue
			}
			found |= 1 << c.scan
			f.compoundSearchStack(b, c, gmBig)
		}
	} else {
		r0 := int8(refFrame[0])
		gmBig := f.gmType(refFrame[0]) > spec.TRANSLATION
		for i := 0; i < nb.n; i++ {
			if i == nb.nNearest {
				numNearest, numNew = f.nearestDone(b)
				if f.useRefFrameMvs {
					f.temporalScan(b, nb, refFrame, false)
				}
			}
			c := &nb.cands[i]
			if c.ref[0] == r0 {
				found |= 1 << c.scan
				f.searchStack(b, c, 0, gmBig)
			}
			if c.ref[1] == r0 {
				found |= 1 << c.scan
				f.searchStack(b, c, 1, gmBig)
			}
		}
	}
	if nb.n <= nb.nNearest {
		numNearest, numNew = f.nearestDone(b)
		if f.useRefFrameMvs {
			f.temporalScan(b, nb, refFrame, isCompound)
		}
	}
	closeMatches := b2i(found&(1<<scanRow1|1<<scanTopRight) != 0) + b2i(found&(1<<scanCol1) != 0)
	totalMatches := b2i(found&scanAboveMask != 0) + b2i(found&scanLeftMask != 0)
	sortStack(b, 0, numNearest)
	sortStack(b, numNearest, b.numMvFound)
	if b.numMvFound < 2 {
		if !nb.extraDone {
			f.scanExtra(nb)
		}
		f.extraSearch(b, nb, refFrame, isCompound)
	}
	f.contextAndClamping(b, miRow, miCol, miSize, isCompound, numNew, closeMatches, totalMatches)
}

func (f *mvPredFrame) nearestDone(b *mvStack) (int, int) {
	for idx := 0; idx < b.numMvFound; idx++ {
		b.weightStack[idx] += spec.REF_CAT_LEVEL
	}
	return b.numMvFound, b.newMvCount
}

// tplSample is a non-hole temporal sample position of 7.10.2.5.
type tplSample struct {
	mv   mv
	off  int32
	zero bool // deltaRow == 0 && deltaCol == 0
}

// scanTemporal collects the motion field cells visited by 7.10.2.5.
func (f *mvPredFrame) scanTemporal(nb *mvNeighbours) {
	nb.tplDone = true
	nb.tplZeroInside = false
	nb.nTpl = 0
	bw4 := int(spec.Num_4x4_Blocks_Wide[nb.miSize])
	bh4 := int(spec.Num_4x4_Blocks_High[nb.miSize])
	stepW4, stepH4 := 2, 2
	if bw4 >= 16 {
		stepW4 = 4
	}
	if bh4 >= 16 {
		stepH4 = 4
	}
	for dr := 0; dr < min(bh4, 16); dr += stepH4 {
		for dc := 0; dc < min(bw4, 16); dc += stepW4 {
			f.tplPos(nb, dr, dc)
		}
	}
	if bh4 >= 2 && bh4 < 16 && bw4 >= 2 && bw4 < 16 {
		pos := [3][2]int{{bh4, -2}, {bh4, bw4}, {bh4 - 2, bw4}}
		for _, p := range pos {
			row := (nb.miRow & 15) + p[0]
			col := (nb.miCol & 15) + p[1]
			if row >= 0 && row < 16 && col >= 0 && col < 16 {
				f.tplPos(nb, p[0], p[1])
			}
		}
	}
}

func (f *mvPredFrame) tplPos(nb *mvNeighbours, deltaRow, deltaCol int) {
	r := (nb.miRow + deltaRow) | 1
	c := (nb.miCol + deltaCol) | 1
	if !f.grid.inside(r, c) {
		return
	}
	zero := deltaRow == 0 && deltaCol == 0
	if zero {
		nb.tplZeroInside = true
	}
	x8, y8 := c>>1, r>>1
	mf := f.mf
	if x8 >= mf.w8 || y8 >= mf.h8 {
		return
	}
	cell := &mf.cells[y8*mf.w8+x8]
	if cell.off == 0 {
		return
	}
	nb.tpl[nb.nTpl] = tplSample{mv: cell.mv, off: cell.off, zero: zero}
	nb.nTpl++
}

func farFrom(a, g mv) bool {
	return mvAbs(int(a[0]-g[0])) >= 16 || mvAbs(int(a[1]-g[1])) >= 16
}

// temporalScan implements 7.10.2.5 / 7.10.2.6 over the cached samples.
func (f *mvPredFrame) temporalScan(b *mvStack, nb *mvNeighbours, refFrame [2]int, isCompound bool) {
	if !nb.tplDone {
		f.scanTemporal(nb)
	}
	if nb.tplZeroInside {
		b.zeroMvContext = 1
	}
	mf := f.mf
	dm0 := &mf.numDm[refFrame[0]]
	if !isCompound {
		for k := 0; k < nb.nTpl; k++ {
			t := &nb.tpl[k]
			cand0 := mfProjectMv(t.mv, int(dm0[t.off]))
			f.lowerPrec(&cand0)
			if t.zero {
				b.zeroMvContext = b2i(farFrom(cand0, b.globalMvs[0]))
			}
			n := b.numMvFound
			idx := 0
			for ; idx < n; idx++ {
				if cand0 == b.refStackMv[idx][0] {
					b.weightStack[idx] += 2
					break
				}
			}
			if idx == n && n < spec.MAX_REF_MV_STACK_SIZE {
				b.refStackMv[n][0] = cand0
				b.weightStack[n] = 2
				b.numMvFound++
			}
		}
		return
	}
	dm1 := &mf.numDm[refFrame[1]]
	for k := 0; k < nb.nTpl; k++ {
		t := &nb.tpl[k]
		cands := [2]mv{mfProjectMv(t.mv, int(dm0[t.off])), mfProjectMv(t.mv, int(dm1[t.off]))}
		f.lowerPrec(&cands[0])
		f.lowerPrec(&cands[1])
		if t.zero {
			b.zeroMvContext = b2i(farFrom(cands[0], b.globalMvs[0]) || farFrom(cands[1], b.globalMvs[1]))
		}
		n := b.numMvFound
		idx := 0
		for ; idx < n; idx++ {
			if cands == b.refStackMv[idx] {
				b.weightStack[idx] += 2
				break
			}
		}
		if idx == n && n < spec.MAX_REF_MV_STACK_SIZE {
			b.refStackMv[n] = cands
			b.weightStack[n] = 2
			b.numMvFound++
		}
	}
}

func hasNewmv(mode int) bool {
	return mode == spec.NEWMV || mode == spec.NEW_NEWMV || mode == spec.NEAR_NEWMV ||
		mode == spec.NEW_NEARMV || mode == spec.NEAREST_NEWMV || mode == spec.NEW_NEARESTMV
}

// searchStack implements 7.10.2.8.
func (f *mvPredFrame) searchStack(b *mvStack, c *mvCand, candList int, gmBig bool) {
	candMode := int(c.mode)
	var candMv mv
	if gmBig && c.large && (candMode == spec.GLOBALMV || candMode == spec.GLOBAL_GLOBALMV) {
		candMv = b.globalMvs[0]
	} else {
		candMv = c.mv[candList]
	}
	f.lowerPrec(&candMv)
	if hasNewmv(candMode) {
		b.newMvCount++
	}
	n := b.numMvFound
	for idx := 0; idx < n; idx++ {
		if b.refStackMv[idx][0] == candMv {
			b.weightStack[idx] += int(c.weight)
			return
		}
	}
	if n < spec.MAX_REF_MV_STACK_SIZE {
		b.refStackMv[n][0] = candMv
		b.weightStack[n] = int(c.weight)
		b.numMvFound++
	}
}

// compoundSearchStack implements 7.10.2.9.
func (f *mvPredFrame) compoundSearchStack(b *mvStack, c *mvCand, gmBig [2]bool) {
	candMvs := c.mv
	candMode := int(c.mode)
	if candMode == spec.GLOBAL_GLOBALMV {
		for l := 0; l < 2; l++ {
			if gmBig[l] {
				candMvs[l] = b.globalMvs[l]
			}
		}
	}
	f.lowerPrec(&candMvs[0])
	f.lowerPrec(&candMvs[1])
	if hasNewmv(candMode) {
		b.newMvCount++
	}
	n := b.numMvFound
	for idx := 0; idx < n; idx++ {
		if b.refStackMv[idx] == candMvs {
			b.weightStack[idx] += int(c.weight)
			return
		}
	}
	if n < spec.MAX_REF_MV_STACK_SIZE {
		b.refStackMv[n] = candMvs
		b.weightStack[n] = int(c.weight)
		b.numMvFound++
	}
}

// sortStack is a stable descending insertion sort, equivalent to the
// bubble sort of 7.10.2.11.
func sortStack(b *mvStack, start, end int) {
	for i := start + 1; i < end; i++ {
		w := b.weightStack[i]
		if b.weightStack[i-1] >= w {
			continue
		}
		m := b.refStackMv[i]
		j := i
		for j > start && b.weightStack[j-1] < w {
			b.weightStack[j] = b.weightStack[j-1]
			b.refStackMv[j] = b.refStackMv[j-1]
			j--
		}
		b.weightStack[j] = w
		b.refStackMv[j] = m
	}
}

// extraSearch implements 7.10.2.12 and 7.10.2.13.
func (f *mvPredFrame) extraSearch(b *mvStack, nb *mvNeighbours, refFrame [2]int, isCompound bool) {
	bias := &f.refFrameSignBias
	if isCompound {
		var refIdCount, refDiffCount [2]int
		var refIdMvs, refDiffMvs [2][2]mv
		for pass := 0; pass < 2; pass++ {
			for k := 0; k < nb.nExtra[pass]; k++ {
				e := &nb.extra[pass][k]
				for candList := 0; candList < 2; candList++ {
					candRef := int(e.ref[candList])
					if candRef <= spec.INTRA_FRAME {
						continue
					}
					for list := 0; list < 2; list++ {
						candMv := e.mv[candList]
						if candRef == refFrame[list] && refIdCount[list] < 2 {
							refIdMvs[list][refIdCount[list]] = candMv
							refIdCount[list]++
						} else if refDiffCount[list] < 2 {
							if bias[candRef] != bias[refFrame[list]] {
								candMv[0] *= -1
								candMv[1] *= -1
							}
							refDiffMvs[list][refDiffCount[list]] = candMv
							refDiffCount[list]++
						}
					}
				}
			}
		}
		var combined [2][2]mv
		for list := 0; list < 2; list++ {
			n := 0
			for idx := 0; idx < refIdCount[list]; idx++ {
				combined[n][list] = refIdMvs[list][idx]
				n++
			}
			for idx := 0; idx < refDiffCount[list] && n < 2; idx++ {
				combined[n][list] = refDiffMvs[list][idx]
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
			b.numMvFound = 2
		} else {
			b.refStackMv[0], b.refStackMv[1] = combined[0], combined[1]
			b.weightStack[0], b.weightStack[1] = 2, 2
			b.numMvFound = 2
		}
		return
	}
	r0 := refFrame[0]
	for pass := 0; pass < 2; pass++ {
		for k := 0; k < nb.nExtra[pass] && b.numMvFound < 2; k++ {
			e := &nb.extra[pass][k]
			for candList := 0; candList < 2; candList++ {
				candRef := int(e.ref[candList])
				if candRef <= spec.INTRA_FRAME {
					continue
				}
				candMv := e.mv[candList]
				if bias[candRef] != bias[r0] {
					candMv[0] *= -1
					candMv[1] *= -1
				}
				n := b.numMvFound
				idx := 0
				for ; idx < n; idx++ {
					if candMv == b.refStackMv[idx][0] {
						break
					}
				}
				if idx == n {
					b.refStackMv[n][0] = candMv
					b.weightStack[n] = 2
					b.numMvFound++
				}
			}
		}
	}
	for idx := b.numMvFound; idx < 2; idx++ {
		b.refStackMv[idx][0] = b.globalMvs[0]
	}
}

// contextAndClamping implements 7.10.2.14.
func (f *mvPredFrame) contextAndClamping(b *mvStack, miRow, miCol, miSize int, isCompound bool, numNew, closeMatches, totalMatches int) {
	bw4 := int(spec.Num_4x4_Blocks_Wide[miSize])
	bh4 := int(spec.Num_4x4_Blocks_High[miSize])
	n := b.numMvFound
	for idx := 0; idx < n; idx++ {
		z := 0
		if idx+1 < n {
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
	borderR := spec.MV_BORDER + bh4*32
	borderC := spec.MV_BORDER + bw4*32
	loR := int32(-(miRow * 32) - borderR)
	hiR := int32((f.miRows-bh4-miRow)*32 + borderR)
	loC := int32(-(miCol * 32) - borderC)
	hiC := int32((f.miCols-bw4-miCol)*32 + borderC)
	numLists := 1 + b2i(isCompound)
	for idx := 0; idx < n; idx++ {
		for list := 0; list < numLists; list++ {
			m := &b.refStackMv[idx][list]
			m[0] = min(max(m[0], loR), hiR)
			m[1] = min(max(m[1], loC), hiC)
		}
	}
	switch closeMatches {
	case 0:
		b.newMvContext = min(totalMatches, 1)
		b.refMvContext = totalMatches
	case 1:
		b.newMvContext = 3 - min(numNew, 1)
		b.refMvContext = 2 + totalMatches
	default:
		b.newMvContext = 5 - min(numNew, 1)
		b.refMvContext = 5
	}
}

// hasOverlappableCandidates implements 7.10.3.
func (f *mvPredFrame) hasOverlappableCandidates(miRow, miCol, miSize int) bool {
	g := f.grid
	if g.inside(miRow-1, miCol) {
		w4 := int(spec.Num_4x4_Blocks_Wide[miSize])
		for x4 := miCol; x4 < min(f.miCols, miCol+w4); x4 += 2 {
			if g.at(miRow-1, x4|1).refFrame[0] > spec.INTRA_FRAME {
				return true
			}
		}
	}
	if g.inside(miRow, miCol-1) {
		h4 := int(spec.Num_4x4_Blocks_High[miSize])
		for y4 := miRow; y4 < min(f.miRows, miRow+h4); y4 += 2 {
			if g.at(y4|1, miCol-1).refFrame[0] > spec.INTRA_FRAME {
				return true
			}
		}
	}
	return false
}

// warpSamples is the output of find_warp_samples (CandList).
type warpSamples struct {
	cands             [spec.LEAST_SQUARES_SAMPLES_MAX][4]int
	numSamples        int
	numSamplesScanned int
}

// findWarpSamples implements 7.10.4 for a single-reference block whose
// Mv[0] is blockMv.
func (f *mvPredFrame) findWarpSamples(miRow, miCol, miSize, refFrame int, blockMv mv, out *warpSamples) {
	*out = warpSamples{}
	g := f.grid
	w4 := int(spec.Num_4x4_Blocks_Wide[miSize])
	h4 := int(spec.Num_4x4_Blocks_High[miSize])
	add := func(dr, dc int) { f.addSample(miRow, miCol, miSize, refFrame, blockMv, dr, dc, out) }
	doTopLeft, doTopRight := true, true
	if g.inside(miRow-1, miCol) {
		srcW := int(spec.Num_4x4_Blocks_Wide[g.at(miRow-1, miCol).miSize])
		if w4 <= srcW {
			colOffset := -(miCol & (srcW - 1))
			if colOffset < 0 {
				doTopLeft = false
			}
			if colOffset+srcW > w4 {
				doTopRight = false
			}
			add(-1, 0)
		} else {
			for i, step := 0, 0; i < min(w4, f.miCols-miCol); i += step {
				srcW = int(spec.Num_4x4_Blocks_Wide[g.at(miRow-1, miCol+i).miSize])
				step = min(w4, srcW)
				add(-1, i)
			}
		}
	}
	if g.inside(miRow, miCol-1) {
		srcH := int(spec.Num_4x4_Blocks_High[g.at(miRow, miCol-1).miSize])
		if h4 <= srcH {
			if -(miRow & (srcH - 1)) < 0 {
				doTopLeft = false
			}
			add(0, -1)
		} else {
			for i, step := 0, 0; i < min(h4, f.miRows-miRow); i += step {
				srcH = int(spec.Num_4x4_Blocks_High[g.at(miRow+i, miCol-1).miSize])
				step = min(h4, srcH)
				add(i, -1)
			}
		}
	}
	if doTopLeft {
		add(-1, -1)
	}
	if doTopRight && max(w4, h4) <= 16 {
		add(-1, w4)
	}
	if out.numSamples == 0 && out.numSamplesScanned > 0 {
		out.numSamples = 1
	}
}

// addSample implements 7.10.4.2.
func (f *mvPredFrame) addSample(miRow, miCol, miSize, refFrame int, blockMv mv, deltaRow, deltaCol int, out *warpSamples) {
	if out.numSamplesScanned >= spec.LEAST_SQUARES_SAMPLES_MAX {
		return
	}
	g := f.grid
	r, c := miRow+deltaRow, miCol+deltaCol
	if !g.inside(r, c) || !f.written(r, c) {
		return
	}
	mi := g.at(r, c)
	if int(mi.refFrame[0]) != refFrame || mi.refFrame[1] != refNone {
		return
	}
	candSz := int(mi.miSize)
	candW4 := int(spec.Num_4x4_Blocks_Wide[candSz])
	candH4 := int(spec.Num_4x4_Blocks_High[candSz])
	candRow := r &^ (candH4 - 1)
	candCol := c &^ (candW4 - 1)
	midY := candRow*4 + candH4*2 - 1
	midX := candCol*4 + candW4*2 - 1
	threshold := mvClip3(16, 112, max(blockWidth(miSize), blockHeight(miSize)))
	cmv := g.at(candRow, candCol).mv[0]
	valid := mvAbs(int(cmv[0])-int(blockMv[0]))+mvAbs(int(cmv[1])-int(blockMv[1])) <= threshold
	out.numSamplesScanned++
	if !valid && out.numSamplesScanned > 1 {
		return
	}
	out.cands[out.numSamples] = [4]int{midY * 8, midX * 8, midY*8 + int(cmv[0]), midX*8 + int(cmv[1])}
	if valid {
		out.numSamples++
	}
}
func (f *mvPredFrame) gmType(ref int) int {
	if f.gm == nil || ref <= spec.INTRA_FRAME {
		return spec.IDENTITY
	}
	return f.gm.typ[ref]
}

func (f *mvPredFrame) written(r, c int) bool { return f.grid.at(r, c).refFrame[0] != refNone }

func (f *mvPredFrame) lowerPrec(m *mv) {
	if !f.allowHP {
		lowerMvPrecision(m, false, f.forceIntegerMv)
	}
}

// lowerMvPrecision implements 7.10.2.10.
func lowerMvPrecision(m *mv, allowHP, forceInt bool) {
	if allowHP {
		return
	}
	if forceInt {
		m[0], m[1] = mvToInt(m[0]), mvToInt(m[1])
		return
	}
	m[0] -= ((m[0] >> 31) | 1) * (m[0] & 1)
	m[1] -= ((m[1] >> 31) | 1) * (m[1] & 1)
}

func mvToInt(v int32) int32 {
	s := v >> 31
	a := ((((v ^ s) - s) + 3) >> 3) << 3
	if v > 0 {
		return a
	}
	return -a
}

// setupGlobalMv implements 7.10.2.1.
func (f *mvPredFrame) setupGlobalMv(ref, miRow, miCol, miSize int) mv {
	var out mv
	typ := f.gmType(ref)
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
	f.lowerPrec(&out)
	return out
}
