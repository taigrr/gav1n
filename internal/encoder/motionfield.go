package encoder

import "github.com/taigrr/gav1n/internal/spec"

// savedMotion is what a reference slot keeps for motion field projection
// (spec 7.19 MfRefFrames / MfMvs plus the saved header fields used by 7.9).
// refFrames/mvs are per 4x4 MI unit, row-major with stride miCols.
type savedMotion struct {
	refFrames      []int8
	mvs            []mv
	miRows, miCols int
	orderHints     [spec.TOTAL_REFS_PER_FRAME]int // SavedOrderHints (indexed by ref frame)
	orderHint      int
	frameType      int
}

// mfCell is one projected motion field entry. The spec stores
// getMvProjection(mv, refToDst[dst], refOffset) for every dst; storing
// mv and refOffset and projecting at lookup is bit-exact. off == 0 is a hole.
type mfCell struct {
	mv  mv
	off int32
}

// motionField is MotionFieldMvs for the current frame (stride w8).
type motionField struct {
	w8, h8 int
	cells  []mfCell
	numDm  [spec.TOTAL_REFS_PER_FRAME][spec.MAX_FRAME_DISTANCE + 1]int32
}

// at returns MotionFieldMvs[ref][y8][x8]; false for a hole.
func (m *motionField) at(ref, y8, x8 int) (mv, bool) {
	c := &m.cells[y8*m.w8+x8]
	if c.off == 0 {
		return mv{}, false
	}
	return mfProjectMv(c.mv, int(m.numDm[ref][c.off])), true
}

func mfProjectMv(v mv, numDm int) mv {
	const lim = (1 << 14) - 1
	return mv{int32(min(max(round14(int(v[0])*numDm), -lim), lim)),
		int32(min(max(round14(int(v[1])*numDm), -lim), lim))}
}

// getRelativeDist implements the spec get_relative_dist.
func (f *mvPredFrame) getRelativeDist(a, b int) int {
	if !f.enableOrderHint {
		return 0
	}
	diff := a - b
	m := 1 << (f.orderHintBits - 1)
	return (diff & (m - 1)) - (diff & m)
}

// storeMotion implements motion field motion vector storage (7.19) from
// the final grid of the current frame. f.refOrderHint must hold
// OrderHints[] of the current frame; frameType is the current frame type.
func (f *mvPredFrame) storeMotion(frameType int) *savedMotion {
	g := f.grid
	n := f.miRows * f.miCols
	s := &savedMotion{
		refFrames:  make([]int8, n),
		mvs:        make([]mv, n),
		miRows:     f.miRows,
		miCols:     f.miCols,
		orderHints: f.refOrderHint,
		orderHint:  f.orderHint,
		frameType:  frameType,
	}
	for row := 0; row < f.miRows; row++ {
		for col := 0; col < f.miCols; col++ {
			i := row*f.miCols + col
			m := g.at(row, col)
			s.refFrames[i] = spec.NONE
			for list := 0; list < 2; list++ {
				r := int(m.refFrame[list])
				if r <= spec.INTRA_FRAME {
					continue
				}
				if f.getRelativeDist(f.refOrderHint[r], f.orderHint) < 0 {
					v := m.mv[list]
					if mvAbs(int(v[0])) <= spec.REFMVS_LIMIT && mvAbs(int(v[1])) <= spec.REFMVS_LIMIT {
						s.refFrames[i] = int8(r)
						s.mvs[i] = v
					}
				}
			}
		}
	}
	return s
}

// motionFieldEstimation implements 7.9 and sets f.mf. refs[i] is the saved
// motion of reference frame LAST_FRAME+i (nil if unavailable, e.g. never
// stored). Uses f.miRows/miCols, f.orderHint, f.refOrderHint.
func (f *mvPredFrame) motionFieldEstimation(refs [spec.REFS_PER_FRAME]*savedMotion) *motionField {
	w8, h8 := f.miCols>>1, f.miRows>>1
	m := &motionField{w8: w8, h8: h8, cells: make([]mfCell, w8*h8)}
	for dst := spec.LAST_FRAME; dst <= spec.ALTREF_FRAME; dst++ {
		num := int32(mvClip3(-spec.MAX_FRAME_DISTANCE, spec.MAX_FRAME_DISTANCE,
			f.getRelativeDist(f.orderHint, f.refOrderHint[dst])))
		for off := range m.numDm[dst] {
			m.numDm[dst][off] = num * int32(spec.Div_Mult[off])
		}
	}
	f.mf = m
	if last := refs[0]; last == nil || last.orderHints[spec.ALTREF_FRAME] != f.refOrderHint[spec.GOLDEN_FRAME] {
		f.mfProject(refs, spec.LAST_FRAME, -1)
	}
	refStamp := spec.MFMV_STACK_SIZE - 2
	if f.getRelativeDist(f.refOrderHint[spec.BWDREF_FRAME], f.orderHint) > 0 {
		if f.mfProject(refs, spec.BWDREF_FRAME, 1) {
			refStamp--
		}
	}
	if f.getRelativeDist(f.refOrderHint[spec.ALTREF2_FRAME], f.orderHint) > 0 {
		if f.mfProject(refs, spec.ALTREF2_FRAME, 1) {
			refStamp--
		}
	}
	if f.getRelativeDist(f.refOrderHint[spec.ALTREF_FRAME], f.orderHint) > 0 && refStamp >= 0 {
		if f.mfProject(refs, spec.ALTREF_FRAME, 1) {
			refStamp--
		}
	}
	if refStamp >= 0 {
		f.mfProject(refs, spec.LAST2_FRAME, -1)
	}
	return m
}

// mfProject implements 7.9.2.
func (f *mvPredFrame) mfProject(refs [spec.REFS_PER_FRAME]*savedMotion, src, dstSign int) bool {
	rs := refs[src-spec.LAST_FRAME]
	if rs == nil || rs.miRows != f.miRows || rs.miCols != f.miCols ||
		rs.frameType == spec.INTRA_ONLY_FRAME || rs.frameType == spec.KEY_FRAME {
		return false
	}
	w8, h8 := f.miCols>>1, f.miRows>>1
	refToCur := f.getRelativeDist(f.refOrderHint[src], f.orderHint)
	if mvAbs(refToCur) > spec.MAX_FRAME_DISTANCE {
		return true
	}
	var refOffsets [spec.TOTAL_REFS_PER_FRAME]int32
	for r := spec.LAST_FRAME; r <= spec.ALTREF_FRAME; r++ {
		o := f.getRelativeDist(f.refOrderHint[src], rs.orderHints[r])
		if o > 0 && o <= spec.MAX_FRAME_DISTANCE {
			refOffsets[r] = int32(o)
		}
	}
	num := refToCur * dstSign
	stride := rs.miCols
	cells := f.mf.cells
	for y8 := 0; y8 < h8; y8++ {
		row := (2*y8 + 1) * stride
		for x8 := 0; x8 < w8; x8++ {
			i := row + 2*x8 + 1
			srcRef := rs.refFrames[i]
			if srcRef <= spec.INTRA_FRAME {
				continue
			}
			off := refOffsets[srcRef]
			if off == 0 {
				continue
			}
			v := rs.mvs[i]
			proj := mfProjectMv(v, num*int(spec.Div_Mult[off]))
			posY8, okY := mfProjectPos(y8, int(proj[0]), dstSign, h8, spec.MAX_OFFSET_HEIGHT)
			posX8, okX := mfProjectPos(x8, int(proj[1]), dstSign, w8, spec.MAX_OFFSET_WIDTH)
			if okY && okX {
				cells[posY8*w8+posX8] = mfCell{mv: v, off: off}
			}
		}
	}
	return true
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

// round14 is Round2Signed(x, 14).
func round14(x int) int {
	s := x >> 63
	r := (((x ^ s) - s) + (1 << 13)) >> 14
	return (r ^ s) - s
}

func mvAbs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func mvClip3(lo, hi, v int) int { return min(max(v, lo), hi) }

func mvRound2Signed(x int, n uint) int {
	if n == 0 {
		return x
	}
	if x >= 0 {
		return (x + (1 << (n - 1))) >> n
	}
	return -((-x + (1 << (n - 1))) >> n)
}
