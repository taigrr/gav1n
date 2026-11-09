package decoder

import (
	"sync"

	"github.com/taigrr/gav1n/internal/spec"
)

// refNone is the spec NONE reference frame value.
const refNone = -1

// mfCell is one projected motion field entry (section 7.9). The spec
// stores getMvProjection(mv, refToDst[dst], refOffset) for every dst at
// once, so storing mv and refOffset and projecting at lookup time is
// bit-exact. off == 0 marks a hole (MotionFieldMvs == -1 << 15).
type mfCell struct {
	mv  Mv
	off int32
}

// motionField holds the motion field of the current frame, row-major with
// stride W8, plus per-reference projection factors.
type motionField struct {
	W8, H8 int
	cells  []mfCell
	// numDm[ref][off] = Clip3(-31, 31, refToDst[ref]) * Div_Mult[off]
	numDm [spec.TOTAL_REFS_PER_FRAME][spec.MAX_FRAME_DISTANCE + 1]int32
}

func (m *motionField) alloc(w8, h8 int) {
	m.W8, m.H8 = w8, h8
	n := w8 * h8
	if cap(m.cells) < n {
		m.cells = make([]mfCell, n)
	} else {
		m.cells = m.cells[:n]
		clear(m.cells)
	}
}

// setRefDist precomputes projection factors for ref given refToDst.
func (m *motionField) setRefDist(ref, refToDst int) {
	num := int32(clip3(-spec.MAX_FRAME_DISTANCE, spec.MAX_FRAME_DISTANCE, refToDst))
	for off := range m.numDm[ref] {
		m.numDm[ref][off] = num * int32(spec.Div_Mult[off])
	}
}

// at returns MotionFieldMvs[ref][y8][x8] and false for a hole.
func (m *motionField) at(ref, y8, x8 int) (Mv, bool) {
	c := &m.cells[y8*m.W8+x8]
	if c.off == 0 {
		return Mv{}, false
	}
	return projectMv(c.mv, int(m.numDm[ref][c.off])), true
}

// projectMv is getMvProjection with numerator*Div_Mult precomputed.
func projectMv(mv Mv, numDm int) Mv {
	const lim = (1 << 14) - 1
	var out Mv
	for i := 0; i < 2; i++ {
		x := int(mv[i]) * numDm
		var r int
		if x >= 0 {
			r = (x + (1 << 13)) >> 14
		} else {
			r = -((-x + (1 << 13)) >> 14)
		}
		out[i] = int32(min(max(r, -lim), lim))
	}
	return out
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func round2Signed(x int, n uint) int {
	if n == 0 {
		return x
	}
	if x >= 0 {
		return (x + (1 << (n - 1))) >> n
	}
	return -((-x + (1 << (n - 1))) >> n)
}

// mfJob is one projection (7.9.2) of the motion field estimation.
type mfJob struct {
	dstSign    int
	smi        *FrameMI
	task       *frameTask // nil when smi is complete
	refOffsets [spec.TOTAL_REFS_PER_FRAME]int32
	curDm      [spec.MAX_FRAME_DISTANCE + 1]int
	skip       bool // the projection is a no-op (frame distance too large)
}

// mfPlan holds the projections of the current frame. Projections never
// leave their 8-row group (MAX_OFFSET_HEIGHT == 0), so the field can be
// computed group by group ("band" = 64 luma rows), each band applying the
// jobs in spec order; a band only needs the matching rows of each source
// frame's saved motion field.
type mfPlan struct {
	jobs []mfJob
	mu   []sync.Mutex // per band
	done []bool
}

// motionFieldEstimation implements section 7.9.1. With lazy set the bands
// are projected on demand by mfEnsureRows (pipelined parse); otherwise the
// whole field is computed now.
func (d *Decoder) motionFieldEstimation(lazy bool) error {
	fh := &d.fh
	w8, h8 := fh.MiCols>>1, fh.MiRows>>1
	d.mf.alloc(w8, h8)
	for dst := spec.LAST_FRAME; dst <= spec.ALTREF_FRAME; dst++ {
		d.mf.setRefDist(dst, d.getRelativeDist(fh.OrderHint, fh.OrderHints[dst]))
	}
	pl := &d.mfPlan
	pl.jobs = pl.jobs[:0]
	bands := (h8 + 7) >> 3
	pl.done = resize(pl.done, bands)
	clear(pl.done)
	if len(pl.mu) < bands {
		pl.mu = make([]sync.Mutex, bands)
	}

	lastIdx := fh.RefFrameIdx[0]
	curGoldOrderHint := fh.OrderHints[spec.GOLDEN_FRAME]
	lastAltOrderHint := d.refs[lastIdx].savedOrderHints[spec.ALTREF_FRAME]
	if lastAltOrderHint != curGoldOrderHint {
		d.mfAddJob(spec.LAST_FRAME, -1)
	}
	refStamp := spec.MFMV_STACK_SIZE - 2
	if d.getRelativeDist(fh.OrderHints[spec.BWDREF_FRAME], fh.OrderHint) > 0 {
		if d.mfAddJob(spec.BWDREF_FRAME, 1) {
			refStamp--
		}
	}
	if d.getRelativeDist(fh.OrderHints[spec.ALTREF2_FRAME], fh.OrderHint) > 0 {
		if d.mfAddJob(spec.ALTREF2_FRAME, 1) {
			refStamp--
		}
	}
	if d.getRelativeDist(fh.OrderHints[spec.ALTREF_FRAME], fh.OrderHint) > 0 && refStamp >= 0 {
		if d.mfAddJob(spec.ALTREF_FRAME, 1) {
			refStamp--
		}
	}
	if refStamp >= 0 {
		d.mfAddJob(spec.LAST2_FRAME, -1)
	}
	if lazy {
		return nil
	}
	nw := max(1, min(d.innerThreads(), bands/2))
	if nw == 1 {
		return d.mfEnsureRows(0, fh.MiRows)
	}
	var wg sync.WaitGroup
	errs := make([]error, nw)
	for k := range nw {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[k] = d.mfEnsureRows(16*(k*bands/nw), min(fh.MiRows, 16*((k+1)*bands/nw)))
		}()
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// mfAddJob prepares the projection process (7.9.2) for src; it reports what
// the projection process returns (false: source unusable).
func (d *Decoder) mfAddJob(src, dstSign int) bool {
	fh := &d.fh
	srcIdx := fh.RefFrameIdx[src-spec.LAST_FRAME]
	rs := &d.refs[srcIdx]
	w8, h8 := fh.MiCols>>1, fh.MiRows>>1
	if rs.miRows != fh.MiRows || rs.miCols != fh.MiCols ||
		rs.frameType == spec.INTRA_ONLY_FRAME || rs.frameType == spec.KEY_FRAME || rs.mi == nil {
		return false
	}
	smi := rs.mi
	if smi.Stride != w8 || len(smi.MfRefFrames) < h8*w8 {
		return false
	}
	j := mfJob{dstSign: dstSign, smi: smi, task: rs.task}
	refToCur := d.getRelativeDist(fh.OrderHints[src], fh.OrderHint)
	if absInt(refToCur) > spec.MAX_FRAME_DISTANCE {
		j.skip = true
		d.mfPlan.jobs = append(d.mfPlan.jobs, j)
		return true
	}
	// refOffsets[r] is 0 when the saved ref is unusable (posValid false).
	for r := spec.LAST_FRAME; r <= spec.ALTREF_FRAME; r++ {
		o := d.getRelativeDist(fh.OrderHints[src], rs.savedOrderHints[r])
		if o > 0 && o <= spec.MAX_FRAME_DISTANCE {
			j.refOffsets[r] = int32(o)
		}
	}
	num := refToCur * dstSign
	for o := range j.curDm {
		j.curDm[o] = num * int(spec.Div_Mult[o])
	}
	d.mfPlan.jobs = append(d.mfPlan.jobs, j)
	return true
}

// mfEnsureRows makes sure the motion field covering MI rows [r0, r1) is
// computed, projecting missing bands after the matching rows of every
// source are final.
func (d *Decoder) mfEnsureRows(r0, r1 int) error {
	pl := &d.mfPlan
	if !d.fh.UseRefFrameMvs || r0 >= r1 {
		return nil
	}
	h8 := d.mf.H8
	for b := r0 >> 4; b <= (r1-1)>>4 && b < len(pl.done); b++ {
		pl.mu[b].Lock()
		if pl.done[b] {
			pl.mu[b].Unlock()
			continue
		}
		y0, y1 := 8*b, min(h8, 8*b+8)
		for i := range pl.jobs {
			j := &pl.jobs[i]
			if j.task != nil {
				j.task.waitMf(y1)
				if j.task.err != nil {
					pl.mu[b].Unlock()
					return j.task.err
				}
			}
			if !j.skip {
				d.mfProjectRows(j, y0, y1)
			}
		}
		pl.done[b] = true
		pl.mu[b].Unlock()
	}
	return nil
}

func (d *Decoder) mfProjectRows(j *mfJob, y0, y1 int) {
	w8, h8 := d.mf.W8, d.mf.H8
	cells := d.mf.cells
	smi := j.smi
	for y8 := y0; y8 < y1; y8++ {
		refs := smi.MfRefFrames[y8*w8 : (y8+1)*w8]
		mvs := smi.MfMvs[y8*w8 : (y8+1)*w8]
		for x8 := 0; x8 < w8; x8++ {
			srcRef := refs[x8]
			if srcRef <= spec.INTRA_FRAME {
				continue
			}
			refOffset := j.refOffsets[srcRef]
			if refOffset == 0 {
				continue
			}
			mv := mvs[x8]
			projMv := projectMv(mv, j.curDm[refOffset])
			posY8, posX8, ok := getBlockPosition(x8, y8, j.dstSign, projMv, h8, w8)
			if !ok {
				continue
			}
			cells[posY8*w8+posX8] = mfCell{mv: mv, off: refOffset}
		}
	}
}

// getMvProjection implements 7.9.3.
func getMvProjection(mv Mv, numerator, denominator int) Mv {
	clippedDen := min(spec.MAX_FRAME_DISTANCE, denominator)
	clippedNum := clip3(-spec.MAX_FRAME_DISTANCE, spec.MAX_FRAME_DISTANCE, numerator)
	var out Mv
	for i := 0; i < 2; i++ {
		scaled := round2Signed(int(mv[i])*clippedNum*int(spec.Div_Mult[clippedDen]), 14)
		out[i] = int32(clip3(-(1<<14)+1, (1<<14)-1, scaled))
	}
	return out
}

func mfProjectPos(v8, delta, dstSign, max8, maxOff8 int) (int, bool) {
	base8 := (v8 >> 3) << 3
	var offset8 int
	if delta >= 0 {
		offset8 = delta >> (3 + 1 + spec.MI_SIZE_LOG2)
	} else {
		offset8 = -((-delta) >> (3 + 1 + spec.MI_SIZE_LOG2))
	}
	v8 += dstSign * offset8
	if v8 < 0 || v8 >= max8 || v8 < base8-maxOff8 || v8 >= base8+8+maxOff8 {
		return v8, false
	}
	return v8, true
}

// getBlockPosition implements 7.9.4.
func getBlockPosition(x8, y8, dstSign int, projMv Mv, h8, w8 int) (posY8, posX8 int, valid bool) {
	posY8, okY := mfProjectPos(y8, int(projMv[0]), dstSign, h8, spec.MAX_OFFSET_HEIGHT)
	posX8, okX := mfProjectPos(x8, int(projMv[1]), dstSign, w8, spec.MAX_OFFSET_WIDTH)
	return posY8, posX8, okY && okX
}

// mvScratch holds per-call temporaries of find_mv_stack.
type mvScratch struct {
	foundMatch   bool
	closeMatches int
	totalMatches int
	refIdCount   [2]int
	refDiffCount [2]int
	refIdMvs     [2][2]Mv
	refDiffMvs   [2][2]Mv
}

// miWritten reports whether RefFrames[r][c][0] has been written for this
// frame. Unwritten MI units carry RefFrame[0] == NONE (-1).
func (t *tileState) miWritten(r, c int) bool {
	// A block decoded in this frame has its top-left unit in this tile;
	// checking that first avoids reading stale records owned by other tiles.
	f := t.fmi
	k := int(f.Idx[r*f.Stride+c])
	if !t.isInside(k/f.Stride, k%f.Stride) {
		return false
	}
	return f.Written(r, c)
}

// lowerMvPrecision implements 7.10.2.10.
func (t *tileState) lowerMvPrecision(mv *Mv) {
	lowerMvPrecision(mv, t.fh.AllowHighPrecisionMv, t.fh.ForceIntegerMv != 0)
}

func lowerMvPrecision(mv *Mv, allowHP, forceInt bool) {
	if allowHP {
		return
	}
	for i := 0; i < 2; i++ {
		if forceInt {
			a := absInt(int(mv[i]))
			aInt := (a + 3) >> 3
			if mv[i] > 0 {
				mv[i] = int32(aInt << 3)
			} else {
				mv[i] = int32(-(aInt << 3))
			}
		} else if mv[i]&1 != 0 {
			if mv[i] > 0 {
				mv[i]--
			} else {
				mv[i]++
			}
		}
	}
}

// setupGlobalMv implements 7.10.2.1.
func (t *tileState) setupGlobalMv(refList int) Mv {
	b := &t.b
	fh := t.fh
	ref := b.refFrame[refList]
	var mv Mv
	typ := spec.IDENTITY
	if ref != spec.INTRA_FRAME && ref > 0 {
		typ = fh.GmType[ref]
	}
	bw, bh := blockWidth(b.miSize), blockHeight(b.miSize)
	if ref <= spec.INTRA_FRAME || typ == spec.IDENTITY {
		mv = Mv{0, 0}
	} else if typ == spec.TRANSLATION {
		gm := &fh.GmParams[ref]
		mv[0] = int32(gm[0] >> (spec.WARPEDMODEL_PREC_BITS - 3))
		mv[1] = int32(gm[1] >> (spec.WARPEDMODEL_PREC_BITS - 3))
	} else {
		gm := &fh.GmParams[ref]
		x := b.miCol*4 + bw/2 - 1
		y := b.miRow*4 + bh/2 - 1
		xc := (gm[2]-(1<<spec.WARPEDMODEL_PREC_BITS))*x + gm[3]*y + gm[0]
		yc := gm[4]*x + (gm[5]-(1<<spec.WARPEDMODEL_PREC_BITS))*y + gm[1]
		if fh.AllowHighPrecisionMv {
			mv[0] = int32(round2Signed(yc, spec.WARPEDMODEL_PREC_BITS-3))
			mv[1] = int32(round2Signed(xc, spec.WARPEDMODEL_PREC_BITS-3))
		} else {
			mv[0] = int32(round2Signed(yc, spec.WARPEDMODEL_PREC_BITS-2) * 2)
			mv[1] = int32(round2Signed(xc, spec.WARPEDMODEL_PREC_BITS-2) * 2)
		}
	}
	t.lowerMvPrecision(&mv)
	return mv
}

// findMvStack implements 7.10.2.
func (t *tileState) findMvStack(isCompound bool) {
	b := &t.b
	var s mvScratch
	bw4 := int(spec.Num_4x4_Blocks_Wide[b.miSize])
	bh4 := int(spec.Num_4x4_Blocks_High[b.miSize])
	b.numMvFound = 0
	b.newMvCount = 0
	b.globalMvs[0] = t.setupGlobalMv(0)
	if isCompound {
		b.globalMvs[1] = t.setupGlobalMv(1)
	}
	s.foundMatch = false
	t.scanRow(&s, -1, isCompound)
	foundAboveMatch := s.foundMatch
	s.foundMatch = false
	t.scanCol(&s, -1, isCompound)
	foundLeftMatch := s.foundMatch
	s.foundMatch = false
	if max(bw4, bh4) <= 16 {
		t.scanPoint(&s, -1, bw4, isCompound)
	}
	if s.foundMatch {
		foundAboveMatch = true
	}
	s.closeMatches = b2i(foundAboveMatch) + b2i(foundLeftMatch)
	numNearest := b.numMvFound
	numNew := b.newMvCount
	for idx := 0; idx < numNearest; idx++ {
		b.weightStack[idx] += spec.REF_CAT_LEVEL
	}
	b.zeroMvContext = 0
	if t.fh.UseRefFrameMvs {
		t.temporalScan(isCompound)
	}
	t.scanPoint(&s, -1, -1, isCompound)
	if s.foundMatch {
		foundAboveMatch = true
	}
	s.foundMatch = false
	t.scanRow(&s, -3, isCompound)
	if s.foundMatch {
		foundAboveMatch = true
	}
	s.foundMatch = false
	t.scanCol(&s, -3, isCompound)
	if s.foundMatch {
		foundLeftMatch = true
	}
	s.foundMatch = false
	if bh4 > 1 {
		t.scanRow(&s, -5, isCompound)
	}
	if s.foundMatch {
		foundAboveMatch = true
	}
	s.foundMatch = false
	if bw4 > 1 {
		t.scanCol(&s, -5, isCompound)
	}
	if s.foundMatch {
		foundLeftMatch = true
	}
	s.totalMatches = b2i(foundAboveMatch) + b2i(foundLeftMatch)
	sortMvStack(b, 0, numNearest, isCompound)
	sortMvStack(b, numNearest, b.numMvFound, isCompound)
	if b.numMvFound < 2 {
		t.extraSearch(&s, isCompound)
	}
	t.contextAndClamping(&s, isCompound, numNew)
}

func b2i(v bool) int {
	if v {
		return 1
	}
	return 0
}

// scanRow implements 7.10.2.2.
func (t *tileState) scanRow(s *mvScratch, deltaRow int, isCompound bool) {
	b := &t.b
	bw4 := int(spec.Num_4x4_Blocks_Wide[b.miSize])
	end4 := min(bw4, t.fh.MiCols-b.miCol, 16)
	deltaCol := 0
	useStep16 := bw4 >= 16
	if absInt(deltaRow) > 1 {
		deltaRow += b.miRow & 1
		deltaCol = 1 - (b.miCol & 1)
	}
	for i := 0; i < end4; {
		mvRow := b.miRow + deltaRow
		mvCol := b.miCol + deltaCol + i
		if !t.isInside(mvRow, mvCol) {
			break
		}
		l := min(bw4, int(spec.Num_4x4_Blocks_Wide[t.fmi.At(mvRow, mvCol).MiSize]))
		if absInt(deltaRow) > 1 {
			l = max(2, l)
		}
		if useStep16 {
			l = max(4, l)
		}
		t.addRefMvCandidate(s, mvRow, mvCol, isCompound, l*2)
		i += l
	}
}

// scanCol implements 7.10.2.3.
func (t *tileState) scanCol(s *mvScratch, deltaCol int, isCompound bool) {
	b := &t.b
	bh4 := int(spec.Num_4x4_Blocks_High[b.miSize])
	end4 := min(bh4, t.fh.MiRows-b.miRow, 16)
	deltaRow := 0
	useStep16 := bh4 >= 16
	if absInt(deltaCol) > 1 {
		deltaRow = 1 - (b.miRow & 1)
		deltaCol += b.miCol & 1
	}
	for i := 0; i < end4; {
		mvRow := b.miRow + deltaRow + i
		mvCol := b.miCol + deltaCol
		if !t.isInside(mvRow, mvCol) {
			break
		}
		l := min(bh4, int(spec.Num_4x4_Blocks_High[t.fmi.At(mvRow, mvCol).MiSize]))
		if absInt(deltaCol) > 1 {
			l = max(2, l)
		}
		if useStep16 {
			l = max(4, l)
		}
		t.addRefMvCandidate(s, mvRow, mvCol, isCompound, l*2)
		i += l
	}
}

// scanPoint implements 7.10.2.4.
func (t *tileState) scanPoint(s *mvScratch, deltaRow, deltaCol int, isCompound bool) {
	mvRow := t.b.miRow + deltaRow
	mvCol := t.b.miCol + deltaCol
	if t.isInside(mvRow, mvCol) && t.miWritten(mvRow, mvCol) {
		t.addRefMvCandidate(s, mvRow, mvCol, isCompound, 4)
	}
}

// temporalScan implements 7.10.2.5.
func (t *tileState) temporalScan(isCompound bool) {
	b := &t.b
	bw4 := int(spec.Num_4x4_Blocks_Wide[b.miSize])
	bh4 := int(spec.Num_4x4_Blocks_High[b.miSize])
	stepW4 := 2
	if bw4 >= 16 {
		stepW4 = 4
	}
	stepH4 := 2
	if bh4 >= 16 {
		stepH4 = 4
	}
	for dr := 0; dr < min(bh4, 16); dr += stepH4 {
		for dc := 0; dc < min(bw4, 16); dc += stepW4 {
			t.addTplRefMv(dr, dc, isCompound)
		}
	}
	allowExtension := bh4 >= int(spec.Num_4x4_Blocks_High[spec.BLOCK_8X8]) &&
		bh4 < int(spec.Num_4x4_Blocks_High[spec.BLOCK_64X64]) &&
		bw4 >= int(spec.Num_4x4_Blocks_Wide[spec.BLOCK_8X8]) &&
		bw4 < int(spec.Num_4x4_Blocks_Wide[spec.BLOCK_64X64])
	if allowExtension {
		pos := [3][2]int{{bh4, -2}, {bh4, bw4}, {bh4 - 2, bw4}}
		for i := 0; i < 3; i++ {
			dr, dc := pos[i][0], pos[i][1]
			row := (b.miRow & 15) + dr
			col := (b.miCol & 15) + dc
			if row >= 0 && row < 16 && col >= 0 && col < 16 {
				t.addTplRefMv(dr, dc, isCompound)
			}
		}
	}
}

// addTplRefMv implements the temporal sample process (7.10.2.6).
func (t *tileState) addTplRefMv(deltaRow, deltaCol int, isCompound bool) {
	b := &t.b
	mvRow := (b.miRow + deltaRow) | 1
	mvCol := (b.miCol + deltaCol) | 1
	if !t.isInside(mvRow, mvCol) {
		return
	}
	x8, y8 := mvCol>>1, mvRow>>1
	mf := &t.d.mf
	if x8 >= mf.W8 || y8 >= mf.H8 {
		// Only reachable for odd MiRows/MiCols at the bottom/right edge,
		// where the spec array would be out of range; treat as a hole.
		if deltaRow == 0 && deltaCol == 0 {
			b.zeroMvContext = 1
		}
		return
	}
	if deltaRow == 0 && deltaCol == 0 {
		b.zeroMvContext = 1
	}
	if !isCompound {
		candMv, ok := mf.at(b.refFrame[0], y8, x8)
		if !ok {
			return
		}
		t.lowerMvPrecision(&candMv)
		if deltaRow == 0 && deltaCol == 0 {
			if absInt(int(candMv[0]-b.globalMvs[0][0])) >= 16 ||
				absInt(int(candMv[1]-b.globalMvs[0][1])) >= 16 {
				b.zeroMvContext = 1
			} else {
				b.zeroMvContext = 0
			}
		}
		idx := 0
		for ; idx < b.numMvFound; idx++ {
			if candMv == b.refStackMv[idx][0] {
				break
			}
		}
		if idx < b.numMvFound {
			b.weightStack[idx] += 2
		} else if b.numMvFound < spec.MAX_REF_MV_STACK_SIZE {
			b.refStackMv[b.numMvFound][0] = candMv
			b.weightStack[b.numMvFound] = 2
			b.numMvFound++
		}
		return
	}
	candMv0, ok := mf.at(b.refFrame[0], y8, x8)
	if !ok {
		return
	}
	candMv1, _ := mf.at(b.refFrame[1], y8, x8)
	t.lowerMvPrecision(&candMv0)
	t.lowerMvPrecision(&candMv1)
	if deltaRow == 0 && deltaCol == 0 {
		if absInt(int(candMv0[0]-b.globalMvs[0][0])) >= 16 ||
			absInt(int(candMv0[1]-b.globalMvs[0][1])) >= 16 ||
			absInt(int(candMv1[0]-b.globalMvs[1][0])) >= 16 ||
			absInt(int(candMv1[1]-b.globalMvs[1][1])) >= 16 {
			b.zeroMvContext = 1
		} else {
			b.zeroMvContext = 0
		}
	}
	idx := 0
	for ; idx < b.numMvFound; idx++ {
		if candMv0 == b.refStackMv[idx][0] && candMv1 == b.refStackMv[idx][1] {
			break
		}
	}
	if idx < b.numMvFound {
		b.weightStack[idx] += 2
	} else if b.numMvFound < spec.MAX_REF_MV_STACK_SIZE {
		b.refStackMv[b.numMvFound][0] = candMv0
		b.refStackMv[b.numMvFound][1] = candMv1
		b.weightStack[b.numMvFound] = 2
		b.numMvFound++
	}
}

// addRefMvCandidate implements 7.10.2.7.
func (t *tileState) addRefMvCandidate(s *mvScratch, mvRow, mvCol int, isCompound bool, weight int) {
	mi := t.fmi.At(mvRow, mvCol)
	if !mi.IsInter {
		return
	}
	b := &t.b
	if !isCompound {
		for candList := 0; candList < 2; candList++ {
			if int(mi.RefFrame[candList]) == b.refFrame[0] {
				t.searchStack(s, mi, candList, weight)
			}
		}
		return
	}
	if int(mi.RefFrame[0]) == b.refFrame[0] && int(mi.RefFrame[1]) == b.refFrame[1] {
		t.compoundSearchStack(s, mi, weight)
	}
}

func hasNewmv(mode int) bool {
	return mode == spec.NEWMV || mode == spec.NEW_NEWMV || mode == spec.NEAR_NEWMV ||
		mode == spec.NEW_NEARMV || mode == spec.NEAREST_NEWMV || mode == spec.NEW_NEARESTMV
}

// searchStack implements 7.10.2.8.
func (t *tileState) searchStack(s *mvScratch, mi *MIInfo, candList, weight int) {
	b := &t.b
	candMode := int(mi.YMode)
	candSize := int(mi.MiSize)
	large := min(blockWidth(candSize), blockHeight(candSize)) >= 8
	var candMv Mv
	if (candMode == spec.GLOBALMV || candMode == spec.GLOBAL_GLOBALMV) &&
		t.fh.GmType[b.refFrame[0]] > spec.TRANSLATION && large {
		candMv = b.globalMvs[0]
	} else {
		candMv = mi.Mv[candList]
	}
	t.lowerMvPrecision(&candMv)
	if hasNewmv(candMode) {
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
func (t *tileState) compoundSearchStack(s *mvScratch, mi *MIInfo, weight int) {
	b := &t.b
	candMvs := mi.Mv
	candMode := int(mi.YMode)
	if candMode == spec.GLOBAL_GLOBALMV {
		for refList := 0; refList < 2; refList++ {
			if t.fh.GmType[b.refFrame[refList]] > spec.TRANSLATION {
				candMvs[refList] = b.globalMvs[refList]
			}
		}
	}
	t.lowerMvPrecision(&candMvs[0])
	t.lowerMvPrecision(&candMvs[1])
	s.foundMatch = true
	found := false
	for idx := 0; idx < b.numMvFound; idx++ {
		if b.refStackMv[idx][0] == candMvs[0] && b.refStackMv[idx][1] == candMvs[1] {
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
	if hasNewmv(candMode) {
		b.newMvCount++
	}
}

// sortMvStack implements the stable bubble sort of 7.10.2.11.
func sortMvStack(b *blockState, start, end int, isCompound bool) {
	for end > start {
		newEnd := start
		for idx := start + 1; idx < end; idx++ {
			if b.weightStack[idx-1] < b.weightStack[idx] {
				b.weightStack[idx-1], b.weightStack[idx] = b.weightStack[idx], b.weightStack[idx-1]
				b.refStackMv[idx-1][0], b.refStackMv[idx][0] = b.refStackMv[idx][0], b.refStackMv[idx-1][0]
				if isCompound {
					b.refStackMv[idx-1][1], b.refStackMv[idx][1] = b.refStackMv[idx][1], b.refStackMv[idx-1][1]
				}
				newEnd = idx
			}
		}
		end = newEnd
	}
}

// extraSearch implements 7.10.2.12.
func (t *tileState) extraSearch(s *mvScratch, isCompound bool) {
	b := &t.b
	s.refIdCount = [2]int{}
	s.refDiffCount = [2]int{}
	w4 := min(16, int(spec.Num_4x4_Blocks_Wide[b.miSize]), t.fh.MiCols-b.miCol)
	h4 := min(16, int(spec.Num_4x4_Blocks_High[b.miSize]), t.fh.MiRows-b.miRow)
	num4x4 := min(w4, h4)
	for pass := 0; pass < 2; pass++ {
		idx := 0
		for idx < num4x4 && b.numMvFound < 2 {
			var mvRow, mvCol int
			if pass == 0 {
				mvRow, mvCol = b.miRow-1, b.miCol+idx
			} else {
				mvRow, mvCol = b.miRow+idx, b.miCol-1
			}
			if !t.isInside(mvRow, mvCol) {
				break
			}
			t.addExtraMvCandidate(s, mvRow, mvCol, isCompound)
			sz := t.fmi.At(mvRow, mvCol).MiSize
			if pass == 0 {
				idx += int(spec.Num_4x4_Blocks_Wide[sz])
			} else {
				idx += int(spec.Num_4x4_Blocks_High[sz])
			}
		}
	}
	if isCompound {
		var combined [2][2]Mv
		for list := 0; list < 2; list++ {
			compCount := 0
			for idx := 0; idx < s.refIdCount[list]; idx++ {
				combined[compCount][list] = s.refIdMvs[list][idx]
				compCount++
			}
			for idx := 0; idx < s.refDiffCount[list] && compCount < 2; idx++ {
				combined[compCount][list] = s.refDiffMvs[list][idx]
				compCount++
			}
			for compCount < 2 {
				combined[compCount][list] = b.globalMvs[list]
				compCount++
			}
		}
		if b.numMvFound == 1 {
			if combined[0][0] == b.refStackMv[0][0] && combined[0][1] == b.refStackMv[0][1] {
				b.refStackMv[b.numMvFound] = combined[1]
			} else {
				b.refStackMv[b.numMvFound] = combined[0]
			}
			b.weightStack[b.numMvFound] = 2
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
func (t *tileState) addExtraMvCandidate(s *mvScratch, mvRow, mvCol int, isCompound bool) {
	b := &t.b
	mi := t.fmi.At(mvRow, mvCol)
	bias := &t.fh.RefFrameSignBias
	if isCompound {
		for candList := 0; candList < 2; candList++ {
			candRef := int(mi.RefFrame[candList])
			if candRef <= spec.INTRA_FRAME {
				continue
			}
			for list := 0; list < 2; list++ {
				candMv := mi.Mv[candList]
				if candRef == b.refFrame[list] && s.refIdCount[list] < 2 {
					s.refIdMvs[list][s.refIdCount[list]] = candMv
					s.refIdCount[list]++
				} else if s.refDiffCount[list] < 2 {
					if bias[candRef] != bias[b.refFrame[list]] {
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
		candRef := int(mi.RefFrame[candList])
		if candRef <= spec.INTRA_FRAME {
			continue
		}
		candMv := mi.Mv[candList]
		if bias[candRef] != bias[b.refFrame[0]] {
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

// clampMvRow / clampMvCol implement the spec clamp_mv_row/col functions.
func (t *tileState) clampMvRow(mvec, border int) int {
	b := &t.b
	bh4 := int(spec.Num_4x4_Blocks_High[b.miSize])
	toTop := -((b.miRow * 4) * 8)
	toBottom := ((t.fh.MiRows - bh4 - b.miRow) * 4) * 8
	return clip3(toTop-border, toBottom+border, mvec)
}

func (t *tileState) clampMvCol(mvec, border int) int {
	b := &t.b
	bw4 := int(spec.Num_4x4_Blocks_Wide[b.miSize])
	toLeft := -((b.miCol * 4) * 8)
	toRight := ((t.fh.MiCols - bw4 - b.miCol) * 4) * 8
	return clip3(toLeft-border, toRight+border, mvec)
}

// contextAndClamping implements 7.10.2.14.
func (t *tileState) contextAndClamping(s *mvScratch, isCompound bool, numNew int) {
	b := &t.b
	bw, bh := blockWidth(b.miSize), blockHeight(b.miSize)
	numLists := 1
	if isCompound {
		numLists = 2
	}
	for idx := 0; idx < b.numMvFound; idx++ {
		z := 0
		if idx+1 < b.numMvFound {
			w0, w1 := b.weightStack[idx], b.weightStack[idx+1]
			if w0 >= spec.REF_CAT_LEVEL {
				if w1 < spec.REF_CAT_LEVEL {
					z = 1
				}
			} else {
				z = 2
			}
		}
		b.drlCtxStack[idx] = z
	}
	for list := 0; list < numLists; list++ {
		for idx := 0; idx < b.numMvFound; idx++ {
			mv := &b.refStackMv[idx][list]
			mv[0] = int32(t.clampMvRow(int(mv[0]), spec.MV_BORDER+bh*8))
			mv[1] = int32(t.clampMvCol(int(mv[1]), spec.MV_BORDER+bw*8))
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

// hasOverlappableCandidates implements 7.10.3.
func (t *tileState) hasOverlappableCandidates() bool {
	b := &t.b
	if b.availU {
		w4 := int(spec.Num_4x4_Blocks_Wide[b.miSize])
		for x4 := b.miCol; x4 < min(t.fh.MiCols, b.miCol+w4); x4 += 2 {
			if t.fmi.At(b.miRow-1, x4|1).RefFrame[0] > spec.INTRA_FRAME {
				return true
			}
		}
	}
	if b.availL {
		h4 := int(spec.Num_4x4_Blocks_High[b.miSize])
		for y4 := b.miRow; y4 < min(t.fh.MiRows, b.miRow+h4); y4 += 2 {
			if t.fmi.At(y4|1, b.miCol-1).RefFrame[0] > spec.INTRA_FRAME {
				return true
			}
		}
	}
	return false
}

// findWarpSamples implements 7.10.4.
func (t *tileState) findWarpSamples() {
	b := &t.b
	b.numSamples = 0
	b.numSamplesScanned = 0
	w4 := int(spec.Num_4x4_Blocks_Wide[b.miSize])
	h4 := int(spec.Num_4x4_Blocks_High[b.miSize])
	doTopLeft, doTopRight := true, true
	if b.availU {
		srcW := int(spec.Num_4x4_Blocks_Wide[t.fmi.At(b.miRow-1, b.miCol).MiSize])
		if w4 <= srcW {
			colOffset := -(b.miCol & (srcW - 1))
			if colOffset < 0 {
				doTopLeft = false
			}
			if colOffset+srcW > w4 {
				doTopRight = false
			}
			t.addSample(-1, 0)
		} else {
			for i, step := 0, 0; i < min(w4, t.fh.MiCols-b.miCol); i += step {
				srcW = int(spec.Num_4x4_Blocks_Wide[t.fmi.At(b.miRow-1, b.miCol+i).MiSize])
				step = min(w4, srcW)
				t.addSample(-1, i)
			}
		}
	}
	if b.availL {
		srcH := int(spec.Num_4x4_Blocks_High[t.fmi.At(b.miRow, b.miCol-1).MiSize])
		if h4 <= srcH {
			rowOffset := -(b.miRow & (srcH - 1))
			if rowOffset < 0 {
				doTopLeft = false
			}
			t.addSample(0, -1)
		} else {
			for i, step := 0, 0; i < min(h4, t.fh.MiRows-b.miRow); i += step {
				srcH = int(spec.Num_4x4_Blocks_High[t.fmi.At(b.miRow+i, b.miCol-1).MiSize])
				step = min(h4, srcH)
				t.addSample(i, -1)
			}
		}
	}
	if doTopLeft {
		t.addSample(-1, -1)
	}
	if doTopRight && max(w4, h4) <= 16 {
		t.addSample(-1, w4)
	}
	if b.numSamples == 0 && b.numSamplesScanned > 0 {
		b.numSamples = 1
	}
}

// addSample implements 7.10.4.2.
func (t *tileState) addSample(deltaRow, deltaCol int) {
	b := &t.b
	if b.numSamplesScanned >= spec.LEAST_SQUARES_SAMPLES_MAX {
		return
	}
	mvRow := b.miRow + deltaRow
	mvCol := b.miCol + deltaCol
	if !t.isInside(mvRow, mvCol) || !t.miWritten(mvRow, mvCol) {
		return
	}
	mi := t.fmi.At(mvRow, mvCol)
	if int(mi.RefFrame[0]) != b.refFrame[0] || mi.RefFrame[1] != refNone {
		return
	}
	candSz := int(mi.MiSize)
	candW4 := int(spec.Num_4x4_Blocks_Wide[candSz])
	candH4 := int(spec.Num_4x4_Blocks_High[candSz])
	candRow := mvRow &^ (candH4 - 1)
	candCol := mvCol &^ (candW4 - 1)
	midY := candRow*4 + candH4*2 - 1
	midX := candCol*4 + candW4*2 - 1
	threshold := clip3(16, 112, max(blockWidth(b.miSize), blockHeight(b.miSize)))
	cmv := t.fmi.At(candRow, candCol).Mv[0]
	mvDiffRow := absInt(int(cmv[0]) - int(b.mv[0][0]))
	mvDiffCol := absInt(int(cmv[1]) - int(b.mv[0][1]))
	valid := mvDiffRow+mvDiffCol <= threshold
	b.numSamplesScanned++
	if !valid && b.numSamplesScanned > 1 {
		return
	}
	b.candList[b.numSamples] = [4]int{midY * 8, midX * 8, midY*8 + int(cmv[0]), midX*8 + int(cmv[1])}
	if valid {
		b.numSamples++
	}
}
