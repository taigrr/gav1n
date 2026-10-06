package decoder

import (
	"testing"

	"github.com/taigrr/gav1n/internal/spec"
)

func TestGetMvProjection(t *testing.T) {
	cases := []struct {
		mv       Mv
		num, den int
		want     Mv
	}{
		{Mv{8, -8}, 1, 1, Mv{8, -8}},
		{Mv{8, -8}, 2, 1, Mv{16, -16}},
		{Mv{8, -8}, -1, 2, Mv{-4, 4}},
		// 3 * 1 * 5461 = 16383 -> Round2Signed(.,14) = 1; negative symmetric.
		{Mv{3, -3}, 1, 3, Mv{1, -1}},
		// 1*1*5461 = 5461 < 8192 -> 0
		{Mv{1, -1}, 1, 3, Mv{0, 0}},
		// clipping numerator to 31 and denominator to 31
		{Mv{100, 0}, 100, 100, Mv{int32(round2Signed(100*31*528, 14)), 0}},
		// output clip
		{Mv{16000, -16000}, 31, 1, Mv{(1 << 14) - 1, -(1 << 14) + 1}},
	}
	for i, c := range cases {
		if got := getMvProjection(c.mv, c.num, c.den); got != c.want {
			t.Errorf("case %d: got %v want %v", i, got, c.want)
		}
	}
}

func TestRound2Signed(t *testing.T) {
	for _, c := range [][3]int{{5, 1, 3}, {-5, 1, -3}, {4, 1, 2}, {-4, 1, -2}, {-1, 1, -1}, {1, 1, 1}, {7, 0, 7}} {
		if got := round2Signed(c[0], uint(c[1])); got != c[2] {
			t.Errorf("round2Signed(%d,%d)=%d want %d", c[0], c[1], got, c[2])
		}
	}
}

func TestGetBlockPosition(t *testing.T) {
	// delta of 64 (1/8 pel) = 8 luma px = one 8x8 unit.
	y, x, ok := getBlockPosition(3, 3, 1, Mv{0, 64}, 10, 10)
	if !ok || y != 3 || x != 4 {
		t.Fatalf("got %d,%d,%v", y, x, ok)
	}
	// negative delta truncates toward zero: -63 -> 0
	_, x, ok = getBlockPosition(3, 3, 1, Mv{0, -63}, 10, 10)
	if !ok || x != 3 {
		t.Fatalf("neg trunc: %d %v", x, ok)
	}
	// vertical offset not allowed outside 8-row band (MAX_OFFSET_HEIGHT=0)
	if _, _, ok = getBlockPosition(3, 7, 1, Mv{64, 0}, 20, 20); ok {
		t.Fatal("expected invalid vertical crossing")
	}
	// dstSign flips direction
	_, x, ok = getBlockPosition(3, 3, -1, Mv{0, 64}, 10, 10)
	if !ok || x != 2 {
		t.Fatalf("sign: %d %v", x, ok)
	}
	// out of frame
	if _, _, ok = getBlockPosition(0, 0, 1, Mv{0, -64}, 10, 10); ok {
		t.Fatal("expected invalid <0")
	}
	// horizontal limited to base8-8 .. base8+16
	if _, _, ok = getBlockPosition(8, 0, 1, Mv{0, -64 * 9}, 1, 40); ok {
		t.Fatal("expected invalid far left")
	}
	if _, _, ok = getBlockPosition(8, 0, 1, Mv{0, -64 * 8}, 1, 40); !ok {
		t.Fatal("expected valid at base8-8")
	}
}

func TestLowerMvPrecision(t *testing.T) {
	mv := Mv{3, -3}
	lowerMvPrecision(&mv, true, false)
	if mv != (Mv{3, -3}) {
		t.Fatal("hp should be untouched")
	}
	lowerMvPrecision(&mv, false, false)
	if mv != (Mv{2, -2}) {
		t.Fatalf("got %v", mv)
	}
	for _, c := range [][2]int32{{4, 0}, {5, 8}, {-5, -8}, {-4, 0}, {12, 8}, {13, 16}, {0, 0}} {
		m := Mv{c[0], 0}
		lowerMvPrecision(&m, false, true)
		if m[0] != c[1] {
			t.Errorf("int %d -> %d want %d", c[0], m[0], c[1])
		}
	}
}

func TestSortStable(t *testing.T) {
	var b blockState
	w := []int{5, 7, 5, 7, 9, 1}
	for i, v := range w {
		b.weightStack[i] = v
		b.refStackMv[i][0] = Mv{int32(i), 0}
		b.refStackMv[i][1] = Mv{int32(i), 1}
	}
	sortMvStack(&b, 1, 6, true)
	wantIdx := []int{0, 4, 1, 3, 2, 5}
	for i, id := range wantIdx {
		if b.refStackMv[i][0][0] != int32(id) || b.refStackMv[i][1] != (Mv{int32(id), 1}) {
			t.Fatalf("pos %d: got %v want %d", i, b.refStackMv[i], id)
		}
		if b.weightStack[i] != w[id] {
			t.Fatalf("weight mismatch at %d", i)
		}
	}
	// single prediction must not touch list 1
	var c blockState
	c.weightStack[0], c.weightStack[1] = 1, 2
	c.refStackMv[0][1] = Mv{9, 9}
	sortMvStack(&c, 0, 2, false)
	if c.refStackMv[0][1] != (Mv{9, 9}) {
		t.Fatal("list 1 swapped for single")
	}
}

func newTestTile(rows, cols int) *tileState {
	fh := &FrameHeader{MiRows: rows, MiCols: cols, AllowHighPrecisionMv: true}
	fmi := &FrameMI{}
	fmi.alloc(rows, cols)
	for i := range fmi.Blocks {
		fmi.Blocks[i].RefFrame = [2]int8{refNone, refNone}
		fmi.Idx[i] = int32(i)
	}
	return &tileState{d: &Decoder{}, fh: fh, fmi: fmi, miRowEnd: rows, miColEnd: cols}
}

func putBlock(t *tileState, row, col, size int, ref0, ref1 int, mv0, mv1 Mv, mode int) {
	k := row*t.fmi.Stride + col
	t.fmi.Blocks[k] = MIInfo{MiSize: uint8(size), RefFrame: [2]int8{int8(ref0), int8(ref1)},
		Gen: t.fmi.Gen, Mv: [2]Mv{mv0, mv1}, IsInter: ref0 > 0, YMode: uint8(mode),
		BlockRow: int32(row), BlockCol: int32(col)}
	for r := row; r < row+int(spec.Num_4x4_Blocks_High[size]) && r < t.fmi.Rows; r++ {
		for c := col; c < col+int(spec.Num_4x4_Blocks_Wide[size]) && c < t.fmi.Cols; c++ {
			t.fmi.Idx[r*t.fmi.Stride+c] = int32(k)
		}
	}
}

func TestClamp(t *testing.T) {
	ts := newTestTile(16, 16)
	ts.b.miRow, ts.b.miCol, ts.b.miSize = 0, 0, spec.BLOCK_8X8
	if v := ts.clampMvRow(-10000, spec.MV_BORDER+8*8); v != -(spec.MV_BORDER + 64) {
		t.Fatalf("top clamp %d", v)
	}
	// bottom edge: (16-2-0)*4*8 = 448
	if v := ts.clampMvRow(10000, 0); v != 448 {
		t.Fatalf("bottom clamp %d", v)
	}
	ts.b.miCol = 14
	if v := ts.clampMvCol(10, 0); v != 0 {
		t.Fatalf("right clamp %d", v)
	}
	if v := ts.clampMvCol(-10000, 0); v != -14*32 {
		t.Fatalf("left clamp %d", v)
	}
}

func TestFindMvStackSingle(t *testing.T) {
	ts := newTestTile(16, 16)
	// above neighbor: 8x8 at (2,4) LAST mv (8,8) NEWMV
	putBlock(ts, 2, 4, spec.BLOCK_8X8, spec.LAST_FRAME, refNone, Mv{8, 8}, Mv{}, spec.NEWMV)
	// left neighbor: 8x8 at (4,2) LAST mv (16,0)
	putBlock(ts, 4, 2, spec.BLOCK_8X8, spec.LAST_FRAME, refNone, Mv{16, 0}, Mv{}, spec.NEARESTMV)
	// above-right: GOLDEN, should be ignored
	putBlock(ts, 2, 6, spec.BLOCK_8X8, spec.GOLDEN_FRAME, refNone, Mv{40, 40}, Mv{}, spec.NEARESTMV)
	ts.b.miRow, ts.b.miCol, ts.b.miSize = 4, 4, spec.BLOCK_8X8
	ts.b.refFrame = [2]int{spec.LAST_FRAME, refNone}
	ts.findMvStack(false)
	b := &ts.b
	if b.numMvFound != 2 {
		t.Fatalf("numMvFound=%d", b.numMvFound)
	}
	if b.refStackMv[0][0] != (Mv{8, 8}) || b.refStackMv[1][0] != (Mv{16, 0}) {
		t.Fatalf("stack %v %v", b.refStackMv[0][0], b.refStackMv[1][0])
	}
	if b.weightStack[0] != spec.REF_CAT_LEVEL+4 || b.weightStack[1] != spec.REF_CAT_LEVEL+4 {
		t.Fatalf("weights %v", b.weightStack[:2])
	}
	if b.newMvContext != 4 || b.refMvContext != 5 {
		t.Fatalf("ctx new=%d ref=%d", b.newMvContext, b.refMvContext)
	}
	if b.drlCtxStack[0] != 0 || b.drlCtxStack[1] != 0 {
		t.Fatalf("drl %v", b.drlCtxStack[:2])
	}
}

func TestFindMvStackExtraSearchSignBias(t *testing.T) {
	ts := newTestTile(16, 16)
	ts.fh.RefFrameSignBias[spec.ALTREF_FRAME] = 1
	putBlock(ts, 2, 4, spec.BLOCK_8X8, spec.ALTREF_FRAME, refNone, Mv{8, -4}, Mv{}, spec.NEARESTMV)
	ts.b.miRow, ts.b.miCol, ts.b.miSize = 4, 4, spec.BLOCK_8X8
	ts.b.refFrame = [2]int{spec.LAST_FRAME, refNone}
	ts.findMvStack(false)
	b := &ts.b
	if b.numMvFound != 1 || b.refStackMv[0][0] != (Mv{-8, 4}) || b.weightStack[0] != 2 {
		t.Fatalf("got n=%d %v w=%d", b.numMvFound, b.refStackMv[0][0], b.weightStack[0])
	}
	if b.refStackMv[1][0] != (Mv{}) {
		t.Fatalf("global fill %v", b.refStackMv[1][0])
	}
	if b.newMvContext != 0 || b.refMvContext != 0 {
		t.Fatalf("ctx %d %d", b.newMvContext, b.refMvContext)
	}
}

func TestFindMvStackCompoundExtra(t *testing.T) {
	ts := newTestTile(16, 16)
	putBlock(ts, 2, 4, spec.BLOCK_8X8, spec.LAST_FRAME, refNone, Mv{8, 8}, Mv{}, spec.NEARESTMV)
	ts.b.miRow, ts.b.miCol, ts.b.miSize = 4, 4, spec.BLOCK_8X8
	ts.b.refFrame = [2]int{spec.LAST_FRAME, spec.ALTREF_FRAME}
	ts.findMvStack(true)
	b := &ts.b
	if b.numMvFound != 2 {
		t.Fatalf("n=%d", b.numMvFound)
	}
	// list0: id match (8,8), then global; list1: diff (8,8) then global.
	if b.refStackMv[0] != [2]Mv{{8, 8}, {8, 8}} || b.refStackMv[1] != [2]Mv{{}, {}} {
		t.Fatalf("stack %v %v", b.refStackMv[0], b.refStackMv[1])
	}
}

func TestTemporalSample(t *testing.T) {
	ts := newTestTile(16, 16)
	ts.fh.UseRefFrameMvs = true
	ts.fh.AllowHighPrecisionMv = false
	ts.d.mf.alloc(8, 8)
	ts.d.mf.setRefDist(spec.LAST_FRAME, 1)
	ts.d.mf.cells[2*8+2] = mfCell{mv: Mv{33, 7}, off: 1}
	ts.b.miRow, ts.b.miCol, ts.b.miSize = 4, 4, spec.BLOCK_8X8
	ts.b.refFrame = [2]int{spec.LAST_FRAME, refNone}
	ts.findMvStack(false)
	b := &ts.b
	if b.numMvFound != 1 || b.refStackMv[0][0] != (Mv{32, 6}) || b.zeroMvContext != 1 {
		t.Fatalf("n=%d mv=%v zctx=%d", b.numMvFound, b.refStackMv[0][0], b.zeroMvContext)
	}
}

func TestOverlappableAndWarp(t *testing.T) {
	ts := newTestTile(16, 16)
	putBlock(ts, 2, 4, spec.BLOCK_8X8, spec.LAST_FRAME, refNone, Mv{8, 8}, Mv{}, spec.NEARESTMV)
	putBlock(ts, 4, 2, spec.BLOCK_8X8, spec.LAST_FRAME, refNone, Mv{200, 0}, Mv{}, spec.NEARESTMV)
	ts.b.miRow, ts.b.miCol, ts.b.miSize = 4, 4, spec.BLOCK_8X8
	ts.b.refFrame = [2]int{spec.LAST_FRAME, refNone}
	ts.b.availU, ts.b.availL = true, true
	if !ts.hasOverlappableCandidates() {
		t.Fatal("expected overlappable")
	}
	ts.b.mv[0] = Mv{8, 8}
	ts.findWarpSamples()
	b := &ts.b
	if b.numSamples != 1 || b.numSamplesScanned != 2 {
		t.Fatalf("samples=%d scanned=%d", b.numSamples, b.numSamplesScanned)
	}
	// above candidate at rows 2..3, cols 4..5: midY=11, midX=19
	if b.candList[0] != [4]int{88, 152, 96, 160} {
		t.Fatalf("cand %v", b.candList[0])
	}
	ts2 := newTestTile(16, 16)
	ts2.b.miRow, ts2.b.miCol, ts2.b.miSize = 4, 4, spec.BLOCK_8X8
	ts2.b.availU, ts2.b.availL = true, true
	if ts2.hasOverlappableCandidates() {
		t.Fatal("expected none")
	}
}

func TestProjectMvMatchesSpec(t *testing.T) {
	var m motionField
	for num := -40; num <= 40; num++ {
		m.setRefDist(1, num)
		for den := 1; den <= spec.MAX_FRAME_DISTANCE; den++ {
			for _, v := range []int32{0, 1, -1, 7, -7, 333, -333, 4095, -4096, 16383, -16384} {
				mv := Mv{v, -v / 3}
				if got, want := projectMv(mv, int(m.numDm[1][den])), getMvProjection(mv, num, den); got != want {
					t.Fatalf("num=%d den=%d mv=%v got %v want %v", num, den, mv, got, want)
				}
			}
		}
	}
}
