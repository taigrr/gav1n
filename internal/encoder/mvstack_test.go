package encoder

import (
	"testing"

	"github.com/taigrr/gav1n/internal/spec"
)

func newTestPredFrame(rows, cols int) *mvPredFrame {
	g := &modeGrid{mi: make([]miInfo, rows*cols), stride: cols, miRows: rows, miCols: cols,
		tileRow1: rows, tileCol1: cols}
	for i := range g.mi {
		g.mi[i].refFrame = [2]int8{refNone, refNone}
	}
	return &mvPredFrame{grid: g, miRows: rows, miCols: cols, allowHP: true, gm: identityGm()}
}

func putTestBlock(f *mvPredFrame, row, col, size, ref0, ref1 int, mv0, mv1 mv, mode int) {
	for r := row; r < row+int(spec.Num_4x4_Blocks_High[size]) && r < f.miRows; r++ {
		for c := col; c < col+int(spec.Num_4x4_Blocks_Wide[size]) && c < f.miCols; c++ {
			mi := f.grid.at(r, c)
			mi.miSize = uint8(size)
			mi.refFrame = [2]int8{int8(ref0), int8(ref1)}
			mi.mv = [2]mv{mv0, mv1}
			mi.isInter = ref0 > 0
			mi.yMode = uint8(mode)
		}
	}
}

// specGetMvProjection is a literal transcription of spec 7.9.3.
func specGetMvProjection(v mv, numerator, denominator int) mv {
	clippedDen := min(spec.MAX_FRAME_DISTANCE, denominator)
	clippedNum := mvClip3(-spec.MAX_FRAME_DISTANCE, spec.MAX_FRAME_DISTANCE, numerator)
	var out mv
	for i := 0; i < 2; i++ {
		scaled := mvRound2Signed(int(v[i])*clippedNum*int(spec.Div_Mult[clippedDen]), 14)
		out[i] = int32(mvClip3(-(1<<14)+1, (1<<14)-1, scaled))
	}
	return out
}

func TestMfProjectMvMatchesSpec(t *testing.T) {
	for num := -40; num <= 40; num++ {
		c := int(mvClip3(-31, 31, num))
		for den := 1; den <= spec.MAX_FRAME_DISTANCE; den++ {
			for _, v := range []int32{0, 1, -1, 7, -7, 333, -333, 4095, -4096, 16383, -16384} {
				m := mv{v, -v / 3}
				if got, want := mfProjectMv(m, c*int(spec.Div_Mult[den])), specGetMvProjection(m, num, den); got != want {
					t.Fatalf("num=%d den=%d mv=%v got %v want %v", num, den, m, got, want)
				}
			}
		}
	}
}

func TestMfProjectPos(t *testing.T) {
	if x, ok := mfProjectPos(3, 64, 1, 10, spec.MAX_OFFSET_WIDTH); !ok || x != 4 {
		t.Fatalf("got %d %v", x, ok)
	}
	if x, ok := mfProjectPos(3, -63, 1, 10, spec.MAX_OFFSET_WIDTH); !ok || x != 3 {
		t.Fatalf("neg trunc %d %v", x, ok)
	}
	if _, ok := mfProjectPos(7, 64, 1, 20, spec.MAX_OFFSET_HEIGHT); ok {
		t.Fatal("expected invalid vertical crossing")
	}
	if x, ok := mfProjectPos(3, 64, -1, 10, spec.MAX_OFFSET_WIDTH); !ok || x != 2 {
		t.Fatalf("sign %d %v", x, ok)
	}
}

func TestLowerMvPrecisionEnc(t *testing.T) {
	m := mv{3, -3}
	lowerMvPrecision(&m, true, false)
	if m != (mv{3, -3}) {
		t.Fatal("hp should be untouched")
	}
	lowerMvPrecision(&m, false, false)
	if m != (mv{2, -2}) {
		t.Fatalf("got %v", m)
	}
	for _, c := range [][2]int32{{4, 0}, {5, 8}, {-5, -8}, {-4, 0}, {12, 8}, {13, 16}, {0, 0}} {
		m := mv{c[0], 0}
		lowerMvPrecision(&m, false, true)
		if m[0] != c[1] {
			t.Errorf("int %d -> %d want %d", c[0], m[0], c[1])
		}
	}
}

func TestMvStackSortStable(t *testing.T) {
	var b mvStack
	w := []int{5, 7, 5, 7, 9, 1}
	for i, v := range w {
		b.weightStack[i] = v
		b.refStackMv[i] = [2]mv{{int32(i), 0}, {int32(i), 1}}
	}
	s := &mvSearch{b: &b, isCompound: true}
	s.sort(1, 6)
	for i, id := range []int{0, 4, 1, 3, 2, 5} {
		if b.refStackMv[i][0][0] != int32(id) || b.refStackMv[i][1] != (mv{int32(id), 1}) || b.weightStack[i] != w[id] {
			t.Fatalf("pos %d: got %v want %d", i, b.refStackMv[i], id)
		}
	}
	var c mvStack
	c.weightStack[0], c.weightStack[1] = 1, 2
	c.refStackMv[0][1] = mv{9, 9}
	(&mvSearch{b: &c}).sort(0, 2)
	if c.refStackMv[0][1] != (mv{9, 9}) {
		t.Fatal("list 1 swapped for single")
	}
}

func TestFindMvStackSingleEnc(t *testing.T) {
	f := newTestPredFrame(16, 16)
	putTestBlock(f, 2, 4, spec.BLOCK_8X8, spec.LAST_FRAME, refNone, mv{8, 8}, mv{}, spec.NEWMV)
	putTestBlock(f, 4, 2, spec.BLOCK_8X8, spec.LAST_FRAME, refNone, mv{16, 0}, mv{}, spec.NEARESTMV)
	putTestBlock(f, 2, 6, spec.BLOCK_8X8, spec.GOLDEN_FRAME, refNone, mv{40, 40}, mv{}, spec.NEARESTMV)
	var b mvStack
	f.findMvStack(4, 4, spec.BLOCK_8X8, [2]int{spec.LAST_FRAME, refNone}, &b)
	if b.numMvFound != 2 || b.refStackMv[0][0] != (mv{8, 8}) || b.refStackMv[1][0] != (mv{16, 0}) {
		t.Fatalf("n=%d stack %v", b.numMvFound, b.refStackMv[:2])
	}
	if b.weightStack[0] != spec.REF_CAT_LEVEL+4 || b.weightStack[1] != spec.REF_CAT_LEVEL+4 {
		t.Fatalf("weights %v", b.weightStack[:2])
	}
	if b.newMvContext != 4 || b.refMvContext != 5 || b.drlCtxStack[0] != 0 || b.drlCtxStack[1] != 0 {
		t.Fatalf("ctx new=%d ref=%d drl=%v", b.newMvContext, b.refMvContext, b.drlCtxStack[:2])
	}
}

func TestFindMvStackExtraSearchSignBiasEnc(t *testing.T) {
	f := newTestPredFrame(16, 16)
	f.refFrameSignBias[spec.ALTREF_FRAME] = 1
	putTestBlock(f, 2, 4, spec.BLOCK_8X8, spec.ALTREF_FRAME, refNone, mv{8, -4}, mv{}, spec.NEARESTMV)
	var b mvStack
	f.findMvStack(4, 4, spec.BLOCK_8X8, [2]int{spec.LAST_FRAME, refNone}, &b)
	if b.numMvFound != 1 || b.refStackMv[0][0] != (mv{-8, 4}) || b.weightStack[0] != 2 || b.refStackMv[1][0] != (mv{}) {
		t.Fatalf("got n=%d %v w=%d", b.numMvFound, b.refStackMv[:2], b.weightStack[0])
	}
	if b.newMvContext != 0 || b.refMvContext != 0 {
		t.Fatalf("ctx %d %d", b.newMvContext, b.refMvContext)
	}
}

func TestFindMvStackCompoundExtraEnc(t *testing.T) {
	f := newTestPredFrame(16, 16)
	putTestBlock(f, 2, 4, spec.BLOCK_8X8, spec.LAST_FRAME, refNone, mv{8, 8}, mv{}, spec.NEARESTMV)
	var b mvStack
	f.findMvStack(4, 4, spec.BLOCK_8X8, [2]int{spec.LAST_FRAME, spec.ALTREF_FRAME}, &b)
	if b.numMvFound != 2 || b.refStackMv[0] != [2]mv{{8, 8}, {8, 8}} || b.refStackMv[1] != [2]mv{} {
		t.Fatalf("n=%d stack %v", b.numMvFound, b.refStackMv[:2])
	}
}

func TestFindMvStackClamp(t *testing.T) {
	f := newTestPredFrame(16, 16)
	putTestBlock(f, 0, 12, spec.BLOCK_8X8, spec.LAST_FRAME, refNone, mv{10000, 10000}, mv{}, spec.NEWMV)
	var b mvStack
	f.findMvStack(2, 14, spec.BLOCK_8X8, [2]int{spec.LAST_FRAME, refNone}, &b)
	// bottom: (16-2-2)*32 + border; right: (16-2-14)*32 + border.
	border := spec.MV_BORDER + 64
	if b.refStackMv[0][0] != (mv{int32(12*32 + border), int32(border)}) {
		t.Fatalf("clamp %v", b.refStackMv[0][0])
	}
}

func TestTemporalSampleEnc(t *testing.T) {
	f := newTestPredFrame(16, 16)
	f.useRefFrameMvs = true
	f.allowHP = false
	f.mf = &motionField{w8: 8, h8: 8, cells: make([]mfCell, 64)}
	for off := range f.mf.numDm[spec.LAST_FRAME] {
		f.mf.numDm[spec.LAST_FRAME][off] = int32(spec.Div_Mult[off])
	}
	f.mf.cells[2*8+2] = mfCell{mv: mv{33, 7}, off: 1}
	var b mvStack
	f.findMvStack(4, 4, spec.BLOCK_8X8, [2]int{spec.LAST_FRAME, refNone}, &b)
	if b.numMvFound != 1 || b.refStackMv[0][0] != (mv{32, 6}) || b.zeroMvContext != 1 {
		t.Fatalf("n=%d mv=%v zctx=%d", b.numMvFound, b.refStackMv[0][0], b.zeroMvContext)
	}
}

func TestOverlappableAndWarpEnc(t *testing.T) {
	f := newTestPredFrame(16, 16)
	putTestBlock(f, 2, 4, spec.BLOCK_8X8, spec.LAST_FRAME, refNone, mv{8, 8}, mv{}, spec.NEARESTMV)
	putTestBlock(f, 4, 2, spec.BLOCK_8X8, spec.LAST_FRAME, refNone, mv{200, 0}, mv{}, spec.NEARESTMV)
	if !f.hasOverlappableCandidates(4, 4, spec.BLOCK_8X8) {
		t.Fatal("expected overlappable")
	}
	var ws warpSamples
	f.findWarpSamples(4, 4, spec.BLOCK_8X8, spec.LAST_FRAME, mv{8, 8}, &ws)
	if ws.numSamples != 1 || ws.numSamplesScanned != 2 || ws.cands[0] != [4]int{88, 152, 96, 160} {
		t.Fatalf("samples=%d scanned=%d cand=%v", ws.numSamples, ws.numSamplesScanned, ws.cands[0])
	}
	if newTestPredFrame(16, 16).hasOverlappableCandidates(4, 4, spec.BLOCK_8X8) {
		t.Fatal("expected none")
	}
}

func TestMotionFieldRoundTrip(t *testing.T) {
	// Previous frame (order 2) refs LAST at order 1 with mv (64,64): stored.
	prev := newTestPredFrame(16, 16)
	prev.enableOrderHint, prev.orderHintBits = true, 7
	prev.orderHint = 2
	for r := range prev.refOrderHint {
		prev.refOrderHint[r] = 1
	}
	putTestBlock(prev, 0, 0, spec.BLOCK_64X64, spec.LAST_FRAME, refNone, mv{0, 64}, mv{}, spec.NEWMV)
	sm := prev.storeMotion(spec.INTER_FRAME)
	if sm.refFrames[17] != spec.LAST_FRAME || sm.mvs[17] != (mv{0, 64}) {
		t.Fatalf("store %d %v", sm.refFrames[17], sm.mvs[17])
	}
	// Current frame order 3, LAST = prev (order 2).
	cur := newTestPredFrame(16, 16)
	cur.enableOrderHint, cur.orderHintBits = true, 7
	cur.orderHint = 3
	for r := range cur.refOrderHint {
		cur.refOrderHint[r] = 2
	}
	var refs [spec.REFS_PER_FRAME]*savedMotion
	refs[0] = sm
	mf := cur.motionFieldEstimation(refs)
	// LAST projection: refToCur=-1 (dstSign -1 -> num 1), refOffset=1: proj=(0,64)
	// so position x8-1; lookup for LAST (refToDst=1) gives (0,64).
	got, ok := mf.at(spec.LAST_FRAME, 0, 0)
	if !ok || got != (mv{0, 64}) {
		t.Fatalf("mf %v %v", got, ok)
	}
	if _, ok := mf.at(spec.LAST_FRAME, 0, 7); ok {
		t.Fatal("expected hole at x8=7")
	}
}
