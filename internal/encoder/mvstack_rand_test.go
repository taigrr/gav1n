package encoder

import (
	"math/rand/v2"
	"testing"

	"github.com/taigrr/gav1n/internal/spec"
)

func blockSizeOf(w4, h4 int) int {
	for bs := 0; bs < spec.BLOCK_SIZES; bs++ {
		if int(spec.Num_4x4_Blocks_Wide[bs]) == w4 && int(spec.Num_4x4_Blocks_High[bs]) == h4 {
			return bs
		}
	}
	return -1
}

type randGrid struct {
	f     *mvPredFrame
	rng   *rand.Rand
	mvs   []mv
	pairs [][2]int
}

func (g *randGrid) leaf(r, c, w4, h4 int) {
	f := g.f
	bs := blockSizeOf(w4, h4)
	if bs < 0 {
		panic("bad size")
	}
	rng := g.rng
	kind := rng.IntN(10)
	var ref [2]int8
	var mvs [2]mv
	mode := spec.DC_PRED
	isInter := false
	switch {
	case kind == 0:
		ref = [2]int8{refNone, refNone}
	case kind <= 2:
		ref = [2]int8{spec.INTRA_FRAME, refNone}
	case kind <= 6:
		ref = [2]int8{int8(1 + rng.IntN(7)), refNone}
		isInter = true
		mode = spec.NEARESTMV + rng.IntN(4)
	default:
		p := g.pairs[rng.IntN(len(g.pairs))]
		ref = [2]int8{int8(p[0]), int8(p[1])}
		isInter = true
		mode = spec.NEAREST_NEARESTMV + rng.IntN(8)
	}
	for i := range mvs {
		mvs[i] = g.mvs[rng.IntN(len(g.mvs))]
	}
	for y := r; y < r+h4 && y < f.miRows; y++ {
		for x := c; x < c+w4 && x < f.miCols; x++ {
			mi := f.grid.at(y, x)
			mi.miSize = uint8(bs)
			mi.refFrame = ref
			mi.mv = mvs
			mi.yMode = uint8(mode)
			mi.isInter = isInter
		}
	}
}

func (g *randGrid) node(r, c, n int) {
	if r >= g.f.miRows || c >= g.f.miCols {
		return
	}
	rng := g.rng
	if n > 1 && rng.IntN(3) != 0 {
		h := n / 2
		g.node(r, c, h)
		g.node(r, c+h, h)
		g.node(r+h, c, h)
		g.node(r+h, c+h, h)
		return
	}
	switch {
	case n > 1 && rng.IntN(4) == 0:
		g.leaf(r, c, n, n/2)
		g.leaf(r+n/2, c, n, n/2)
	case n > 1 && rng.IntN(4) == 0:
		g.leaf(r, c, n/2, n)
		g.leaf(r, c+n/2, n/2, n)
	case n >= 4 && n <= 16 && rng.IntN(4) == 0:
		for i := 0; i < 4; i++ {
			g.leaf(r+i*n/4, c, n, n/4)
		}
	default:
		g.leaf(r, c, n, n)
	}
}

var testCompoundPairs = [][2]int{
	{1, 2}, {1, 3}, {1, 4}, {1, 5}, {1, 6}, {1, 7}, {2, 5}, {3, 7}, {4, 7}, {5, 7},
}

func randPredFrame(rng *rand.Rand) *mvPredFrame {
	rows, cols := 4+rng.IntN(60), 4+rng.IntN(60)
	f := newTestPredFrame(rows, cols)
	g := f.grid
	if rng.IntN(3) == 0 {
		g.tileRow0 = rng.IntN(rows/2) &^ 15
		g.tileCol0 = rng.IntN(cols/2) &^ 15
		g.tileRow1 = g.tileRow0 + 1 + rng.IntN(rows-g.tileRow0)
		g.tileCol1 = g.tileCol0 + 1 + rng.IntN(cols-g.tileCol0)
	}
	f.allowHP = rng.IntN(2) == 0
	f.forceIntegerMv = rng.IntN(4) == 0
	for r := 1; r < 8; r++ {
		f.refFrameSignBias[r] = rng.IntN(2)
		f.gm.typ[r] = rng.IntN(4)
		for i := range f.gm.params[r] {
			f.gm.params[r][i] = rng.IntN(1<<17) - 1<<16
		}
		f.gm.params[r][2] += 1 << spec.WARPEDMODEL_PREC_BITS
		f.gm.params[r][5] += 1 << spec.WARPEDMODEL_PREC_BITS
	}
	rg := &randGrid{f: f, rng: rng, pairs: testCompoundPairs}
	for i := 0; i < 2+rng.IntN(8); i++ {
		rg.mvs = append(rg.mvs, mv{int32(rng.IntN(400) - 200), int32(rng.IntN(400) - 200)})
	}
	if rng.IntN(5) == 0 {
		rg.mvs = append(rg.mvs, mv{30000, -30000})
	}
	for r := 0; r < rows; r += 32 {
		for c := 0; c < cols; c += 32 {
			rg.node(r, c, 32)
		}
	}
	if rng.IntN(2) == 0 {
		f.useRefFrameMvs = true
		w8, h8 := cols>>1, rows>>1
		m := &motionField{w8: w8, h8: h8, cells: make([]mfCell, w8*h8)}
		for r := 1; r < 8; r++ {
			num := int32(rng.IntN(63) - 31)
			for off := range m.numDm[r] {
				m.numDm[r][off] = num * int32(spec.Div_Mult[off])
			}
		}
		for i := range m.cells {
			if rng.IntN(3) != 0 {
				m.cells[i] = mfCell{mv: rg.mvs[rng.IntN(len(rg.mvs))], off: int32(rng.IntN(32))}
			}
		}
		f.mf = m
	}
	return f
}

type testBlock struct {
	miRow, miCol, miSize int
}

func randBlock(rng *rand.Rand, f *mvPredFrame) testBlock {
	for {
		w4 := 1 << rng.IntN(6)
		h4 := w4
		switch rng.IntN(4) {
		case 0:
			if w4 > 1 {
				h4 = w4 / 2
			}
		case 1:
			if w4 > 1 {
				w4 /= 2
			}
		case 2:
			if w4 >= 4 && w4 <= 16 {
				h4 = w4 / 4
			}
		}
		bs := blockSizeOf(w4, h4)
		if bs < 0 {
			continue
		}
		r := rng.IntN(f.miRows) &^ (h4 - 1)
		c := rng.IntN(f.miCols) &^ (w4 - 1)
		return testBlock{r, c, bs}
	}
}

func stacksEqual(a, b *mvStack, compound bool) bool {
	if a.numMvFound != b.numMvFound || a.newMvCount != b.newMvCount ||
		a.newMvContext != b.newMvContext || a.refMvContext != b.refMvContext ||
		a.zeroMvContext != b.zeroMvContext || a.globalMvs[0] != b.globalMvs[0] {
		return false
	}
	if compound && a.globalMvs[1] != b.globalMvs[1] {
		return false
	}
	for i := 0; i < max(a.numMvFound, 2); i++ {
		if a.refStackMv[i][0] != b.refStackMv[i][0] || (compound && a.refStackMv[i][1] != b.refStackMv[i][1]) {
			return false
		}
	}
	for i := 0; i < a.numMvFound; i++ {
		if a.weightStack[i] != b.weightStack[i] || a.drlCtxStack[i] != b.drlCtxStack[i] {
			return false
		}
	}
	return true
}

func allTestRefs() [][2]int {
	refs := [][2]int{}
	for r := 1; r < 8; r++ {
		refs = append(refs, [2]int{r, refNone})
	}
	return append(refs, testCompoundPairs...)
}

func TestFindMvStackMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	refs := allTestRefs()
	var got, want mvStack
	var nb mvNeighbours
	for frame := 0; frame < 300; frame++ {
		f := randPredFrame(rng)
		for i := 0; i < 200; i++ {
			blk := randBlock(rng, f)
			for _, mode := range []int{0, 1} {
				if mode == 1 {
					f.scanNeighbours(blk.miRow, blk.miCol, blk.miSize, &nb)
				}
				for _, rf := range refs {
					// Dirty the output to catch missing resets.
					for k := range got.weightStack {
						got.weightStack[k] = 12345
						got.refStackMv[k] = [2]mv{{77, 77}, {77, 77}}
					}
					got.numMvFound, got.newMvCount = 9, 9
					if mode == 0 {
						f.findMvStack(blk.miRow, blk.miCol, blk.miSize, rf, &got)
					} else {
						f.findMvStackFrom(&nb, rf, &got)
					}
					f.refFindMvStack(blk.miRow, blk.miCol, blk.miSize, rf, &want)
					if !stacksEqual(&got, &want, rf[1] > 0) {
						t.Fatalf("frame %d blk %+v ref %v mode %d:\n got %+v\nwant %+v", frame, blk, rf, mode, got, want)
					}
				}
			}
		}
	}
}

func benchSetup() (*mvPredFrame, []testBlock) {
	rng := rand.New(rand.NewPCG(7, 8))
	var f *mvPredFrame
	for f == nil || !f.useRefFrameMvs || f.miRows < 32 || f.miCols < 32 {
		f = randPredFrame(rng)
	}
	blks := make([]testBlock, 256)
	for i := range blks {
		blks[i] = randBlock(rng, f)
	}
	return f, blks
}

func BenchmarkFindMvStackRef(b *testing.B) {
	f, blks := benchSetup()
	refs := allTestRefs()
	var out mvStack
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		blk := blks[i&255]
		f.refFindMvStack(blk.miRow, blk.miCol, blk.miSize, refs[i%len(refs)], &out)
	}
}

func BenchmarkFindMvStack(b *testing.B) {
	f, blks := benchSetup()
	refs := allTestRefs()
	var out mvStack
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		blk := blks[i&255]
		f.findMvStack(blk.miRow, blk.miCol, blk.miSize, refs[i%len(refs)], &out)
	}
}

// BenchmarkFindMvStackBlock8 measures 8 refs per block sharing one neighbour scan.
func BenchmarkFindMvStackBlock8(b *testing.B) {
	f, blks := benchSetup()
	refs := allTestRefs()[:8]
	var out mvStack
	var nb mvNeighbours
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		blk := blks[i&255]
		f.scanNeighbours(blk.miRow, blk.miCol, blk.miSize, &nb)
		for _, rf := range refs {
			f.findMvStackFrom(&nb, rf, &out)
		}
	}
}
